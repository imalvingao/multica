package collabv1

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// Deps holds the shared-foundation dependencies mounted by Mount. Only
// Directory is mandatory; stores default to in-memory implementations.
type Deps struct {
	Directory   Directory
	Policies    PolicyStore
	Idempotency IdempotencyStore
	Audit       AuditSink
	// TenantModeOn reports whether the tenant-aware collaboration domain is
	// available. Nil enables it; production passes the tenant mode check so
	// legacy mode closes the new domain.
	TenantModeOn func() bool
	Now          func() time.Time
}

// ResourceLoader loads the target resource of an object/action route. It
// returns 404 NOT_FOUND when the resource does not exist.
type ResourceLoader func(ctx context.Context, r *http.Request, id string) (*ResourceMeta, *Error)

// BodyFactory returns a pointer to a new zero request struct for strict JSON
// decoding. If the struct implements ScopedRequest its scope drives
// authorization for body-scoped routes.
type BodyFactory func() any

// RouteSpec binds a contract endpoint to its loader and body prototype.
type RouteSpec struct {
	Endpoint
	Loader    ResourceLoader
	BodyProto BodyFactory
}

// Router mounts the collaboration v1 subrouter with the unified identity
// middleware and registers routes whose guards enforce the contract.
type Router struct {
	r     chi.Router
	deps  Deps
	authz *Authorizer
}

// Mount attaches /api/collab/v1 to r. The caller must already have run the
// platform authentication middleware (middleware.Auth) so that
// middleware.PrincipalFromContext is populated. Mount applies the unified
// identity resolution used by both human and Agent requests.
func Mount(r chi.Router, deps Deps) *Router {
	if deps.Directory == nil {
		panic("collabv1: Directory is required")
	}
	if deps.Policies == nil {
		deps.Policies = NewMemoryPolicyStore()
	}
	if deps.Idempotency == nil {
		deps.Idempotency = NewMemoryIdempotencyStore()
	}
	if deps.Audit == nil {
		deps.Audit = NopAuditSink{}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	tenantModeOn := func() bool { return true }
	if deps.TenantModeOn != nil {
		tenantModeOn = deps.TenantModeOn
	}
	rt := &Router{
		deps: deps,
		authz: &Authorizer{
			Directory:    deps.Directory,
			Policies:     deps.Policies,
			Audit:        deps.Audit,
			TenantModeOn: tenantModeOn(),
			Now:          deps.Now,
		},
	}
	r.Route(APIPrefix, func(sub chi.Router) {
		sub.Use(rt.requireIdentity)
		rt.r = sub
	})
	return rt
}

// Authorizer exposes the mounted ScopePort for handlers that need secondary
// checks (for example list filtering or attachment hooks).
func (rt *Router) Authorizer() *Authorizer { return rt.authz }

// Handle registers one contract route behind the unified guard.
func (rt *Router) Handle(spec RouteSpec, h http.HandlerFunc) {
	if rt.r == nil {
		panic("collabv1: router is not mounted")
	}
	catalog, ok := LookupEndpoint(spec.Method, spec.Path)
	if !ok {
		panic("collabv1: endpoint not in contract catalog: " + spec.Method + " " + spec.Path)
	}
	if spec.Endpoint != catalog {
		panic("collabv1: route metadata does not match contract catalog: " + spec.Method + " " + spec.Path)
	}
	if spec.ScopeFrom == ScopeFromResource && spec.Loader == nil {
		panic("collabv1: resource loader is required: " + spec.Method + " " + spec.Path)
	}
	if spec.ScopeFrom == ScopeFromBody && spec.BodyProto == nil {
		panic("collabv1: body prototype is required: " + spec.Method + " " + spec.Path)
	}
	handler := rt.guard(spec)(h)
	rt.r.Method(strings.ToUpper(spec.Method), spec.Path, handler)
}

// Register is Handle with explicit arguments.
func (rt *Router) Register(e Endpoint, loader ResourceLoader, body BodyFactory, h http.HandlerFunc) {
	rt.Handle(RouteSpec{Endpoint: e, Loader: loader, BodyProto: body}, h)
}

// RegisterEndpoint registers an endpoint by its catalog method and path. It is
// a convenience for slices that mount catalog rows directly.
func (rt *Router) RegisterEndpoint(method, path string, loader ResourceLoader, body BodyFactory, h http.HandlerFunc) {
	e, ok := LookupEndpoint(method, path)
	if !ok {
		panic("collabv1: endpoint not in contract catalog: " + method + " " + path)
	}
	rt.Handle(RouteSpec{Endpoint: e, Loader: loader, BodyProto: body}, h)
}

// requireIdentity is the unified authentication step for human and Agent
// requests. It takes the server-verified principal from middleware.Auth and
// resolves the collaboration identity (task binding, effective user, epoch and
// agent lifecycle are re-verified by the Directory).
func (rt *Router) requireIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := middleware.PrincipalFromContext(r.Context())
		if !ok || p.UserID == "" {
			WriteError(w, r, ErrUnauthenticated("authentication required"))
			return
		}
		hint := strings.TrimSpace(r.Header.Get(HeaderTenantID))
		id, err := rt.deps.Directory.ResolveIdentity(r.Context(), p, hint)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(withIdentity(r.Context(), id)))
	})
}

func (rt *Router) guard(spec RouteSpec) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := IdentityFromContext(r.Context())
			if !ok {
				WriteError(w, r, ErrUnauthenticated("authentication required"))
				return
			}
			ctx := withTrace(r.Context(), TraceID(r))
			ctx = withRoute(ctx, r.Method, r.URL.Path)
			r = r.WithContext(ctx)

			// Buffer the body so authorization runs before any payload
			// handling, idempotency can fingerprint it, and the handler can
			// decode it strictly after the guard passes.
			var rawBody []byte
			needsBody := spec.Write || spec.ScopeFrom == ScopeFromBody || spec.BodyProto != nil
			if needsBody {
				limited := io.LimitReader(r.Body, MaxBodyBytes+1)
				data, readErr := io.ReadAll(limited)
				if readErr != nil {
					WriteError(w, r, ErrInvalidField("", "request body could not be read"))
					return
				}
				if len(data) > MaxBodyBytes {
					WriteError(w, r, ErrInvalidField("", "request body too large"))
					return
				}
				rawBody = data
				ctx = withBody(ctx, rawBody)
				r = r.WithContext(ctx)
				r.Body = io.NopCloser(bytes.NewReader(rawBody))
			}

			var bodyValue any
			if spec.BodyProto != nil {
				if len(bytes.TrimSpace(rawBody)) == 0 {
					WriteError(w, r, ErrInvalidField("", "request body is required"))
					return
				}
				bodyValue = spec.BodyProto()
				if err := DecodeStrict(rawBody, bodyValue); err != nil {
					WriteError(w, r, err)
					return
				}
			} else if len(bytes.TrimSpace(rawBody)) > 0 && !json.Valid(rawBody) {
				WriteError(w, r, ErrInvalidField("", "request body must be valid JSON"))
				return
			}

			scope, res, requested, err := rt.resolveTarget(r, spec, bodyValue, id)
			if err != nil {
				if spec.ScopeFrom == ScopeFromResource && err.Code == CodeNotFound {
					resID := chi.URLParam(r, spec.EffectiveIDParam())
					rt.authz.AuditLoaderMiss(r.Context(), id, spec.Permission, resID)
				}
				WriteError(w, r, err)
				return
			}

			perm := spec.Permission
			if perm == PermAcceptanceDecide && res != nil && (res.Subtype == AcceptanceKindUserFinal || res.Kind == AcceptanceKindUserFinal) {
				// User final acceptance is recorded through a separate key and
				// is never derived from internal acceptance decisions.
				perm = PermAcceptanceUserConfirm
			}

			if res != nil {
				authScope := scope
				if requested != nil {
					authScope = *requested
				}
				_, err = rt.authz.AuthorizeObject(r.Context(), id, perm, authScope, res)
			} else {
				_, err = rt.authz.AuthorizeScope(r.Context(), id, perm, scope)
			}
			if err != nil {
				WriteError(w, r, err)
				return
			}

			// Authorization precedes idempotency replay and version checks.
			ctx = withScope(r.Context(), scope)
			if res != nil {
				ctx = withResource(ctx, res)
			}
			r = r.WithContext(ctx)

			if !spec.Write {
				next.ServeHTTP(w, r)
				return
			}

			key := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
			if key == "" {
				WriteError(w, r, ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key is required for write requests"))
				return
			}
			if len(key) > 255 {
				WriteError(w, r, ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key is too long"))
				return
			}
			namespace := id.DelegationKey(scope.TenantID)
			fingerprint := requestFingerprint(id, r.Method, r.URL.Path, rawBody)
			replay, idemErr := rt.deps.Idempotency.Begin(ctx, namespace, key, fingerprint)
			if idemErr != nil {
				WriteError(w, r, idemErr)
				return
			}
			if replay != nil {
				ct := replay.ContentType
				if ct == "" {
					ct = "application/json"
				}
				w.Header().Set("Content-Type", ct)
				w.Header().Set(HeaderReplayed, "true")
				w.Header().Set(HeaderTraceID, TraceID(r))
				w.WriteHeader(replay.Status)
				_, _ = w.Write(replay.Body)
				return
			}

			// Version checks run after a replay miss so retrying a successful
			// write with its original key returns the stored result even after
			// the resource rev has advanced. A failed check releases the key.
			if spec.IfMatch && res != nil {
				rev, ifErr := ParseIfMatch(r)
				if ifErr != nil {
					rt.deps.Idempotency.Abort(ctx, namespace, key, fingerprint)
					WriteError(w, r, ifErr)
					return
				}
				if rev != res.Rev {
					rt.deps.Idempotency.Abort(ctx, namespace, key, fingerprint)
					WriteError(w, r, ErrRevConflict(""))
					return
				}
			}

			rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			if rec.status >= 200 && rec.status < 300 {
				rt.deps.Idempotency.Complete(ctx, namespace, key, fingerprint, rec.status, rec.Header().Get("Content-Type"), rec.body.Bytes())
			} else {
				rt.deps.Idempotency.Abort(ctx, namespace, key, fingerprint)
			}
		})
	}
}

func (rt *Router) resolveTarget(r *http.Request, spec RouteSpec, bodyValue any, id Identity) (Scope, *ResourceMeta, *Scope, *Error) {
	switch spec.ScopeFrom {
	case ScopeFromQuery:
		scope, err := ParseQueryScope(r, id.TenantID)
		if err != nil {
			return Scope{}, nil, nil, err
		}
		return scope, nil, nil, nil

	case ScopeFromBody:
		scoped, ok := bodyValue.(ScopedRequest)
		if !ok || scoped.RequestScope() == nil {
			return Scope{}, nil, nil, ErrInvalidField("scope", "scope is required")
		}
		scope := *scoped.RequestScope()
		if err := scope.Validate(); err != nil {
			return Scope{}, nil, nil, err
		}
		return scope, nil, nil, nil

	case ScopeFromResource:
		if spec.Loader == nil {
			return Scope{}, nil, nil, ErrInternal()
		}
		resID := chi.URLParam(r, spec.EffectiveIDParam())
		if resID == "" {
			return Scope{}, nil, nil, ErrNotFound()
		}
		// Loaders must load by id globally and never pre-filter by caller
		// visibility. Visibility and scope coverage are decided by the
		// Authorizer, after which both missing and hidden ids look the same.
		res, err := spec.Loader(r.Context(), r, resID)
		if err != nil {
			return Scope{}, nil, nil, err
		}
		if res == nil {
			return Scope{}, nil, nil, ErrNotFound()
		}
		if res.Scope.TenantID == "" || res.Scope.Validate() != nil {
			return Scope{}, nil, nil, ErrInternal()
		}
		var requested *Scope
		if s, ok := requestedScope(r, bodyValue); ok {
			requested = &s
		}
		return res.Scope, res, requested, nil

	default:
		return Scope{}, nil, nil, ErrInternal()
	}
}

// requestedScope extracts an optional scope from the body (ScopedRequest) or
// the query string on object routes.
func requestedScope(r *http.Request, bodyValue any) (Scope, bool) {
	if scoped, ok := bodyValue.(ScopedRequest); ok && scoped.RequestScope() != nil {
		s := *scoped.RequestScope()
		if s.Kind != "" || s.TenantID != "" {
			return s, true
		}
	}
	q := r.URL.Query()
	if q.Get("scope_kind") != "" || q.Get("tenant_id") != "" || q.Get("workspace_id") != "" || q.Get("project_id") != "" {
		s := Scope{
			Kind:        ScopeKind(q.Get("scope_kind")),
			TenantID:    q.Get("tenant_id"),
			WorkspaceID: q.Get("workspace_id"),
			ProjectID:   q.Get("project_id"),
		}
		if s.Kind == "" {
			s.Kind = ScopeKindTenant
		}
		return s, true
	}
	return Scope{}, false
}

func requestFingerprint(id Identity, method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(id.DelegationKey("")))
	h.Write([]byte{0})
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// responseRecorder captures the handler response for idempotent replay while
// passing bytes through to the client.
type responseRecorder struct {
	http.ResponseWriter
	status  int
	written bool
	body    bytes.Buffer
}

func (rr *responseRecorder) WriteHeader(status int) {
	if !rr.written {
		rr.status = status
		rr.written = true
	}
	rr.ResponseWriter.WriteHeader(status)
}

func (rr *responseRecorder) Write(p []byte) (int, error) {
	if !rr.written {
		rr.WriteHeader(http.StatusOK)
	}
	rr.body.Write(p)
	return rr.ResponseWriter.Write(p)
}

// ---- request context helpers ----

type ctxKey int

const (
	identityKey ctxKey = iota
	scopeKey
	resourceKey
	bodyKey
	traceKey
	routeKey
)

func withIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey, id)
}

// IdentityFromContext returns the resolved collaboration identity.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey).(Identity)
	return id, ok
}

func withScope(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, scopeKey, scope)
}

// ScopeFromContext returns the authorized target scope.
func ScopeFromContext(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(scopeKey).(Scope)
	return s, ok
}

func withResource(ctx context.Context, res *ResourceMeta) context.Context {
	return context.WithValue(ctx, resourceKey, res)
}

// ResourceFromContext returns the loaded target resource on object routes.
func ResourceFromContext(ctx context.Context) (*ResourceMeta, bool) {
	res, ok := ctx.Value(resourceKey).(*ResourceMeta)
	return res, ok
}

func withBody(ctx context.Context, raw []byte) context.Context {
	return context.WithValue(ctx, bodyKey, raw)
}

func bodyFromContext(ctx context.Context) ([]byte, bool) {
	raw, ok := ctx.Value(bodyKey).([]byte)
	return raw, ok
}

func withTrace(ctx context.Context, trace string) context.Context {
	return context.WithValue(ctx, traceKey, trace)
}

func traceFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(traceKey).(string); ok && v != "" {
		return v
	}
	return "-"
}

type routeInfo struct {
	method string
	path   string
}

func withRoute(ctx context.Context, method, path string) context.Context {
	return context.WithValue(ctx, routeKey, routeInfo{method: method, path: path})
}

func routeFromContext(ctx context.Context) (string, string, bool) {
	ri, ok := ctx.Value(routeKey).(routeInfo)
	if !ok {
		return "", "", false
	}
	return ri.method, ri.path, true
}

// PageFromRequest parses pagination for the current list request.
func PageFromRequest(r *http.Request) (Page, *Error) { return ParsePage(r) }

// AllowedActionsFor is a convenience for handlers building the response
// envelope from the current resource.
func AllowedActionsFor(ctx context.Context) []string {
	if res, ok := ResourceFromContext(ctx); ok && res != nil && res.AllowedActions != nil {
		return res.AllowedActions
	}
	return []string{}
}
