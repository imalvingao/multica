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
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// Deps holds the shared-foundation dependencies mounted by Mount. Only
// Directory is mandatory; stores default to in-memory implementations.
type Deps struct {
	Directory   Directory
	Policies    PolicyStore
	Idempotency IdempotencyStore
	Audit       AuditSink
	// People is the people-organization store used by the slice-04 routes.
	// Nil defaults to an in-memory store.
	People PeopleStore
	// GateConfig supplies server-side gate configuration (check-exempt flag,
	// multi-assignee mode override and trusted operation action) to the role
	// resolver. Nil means no gate is exempt, no node mode override applies, and
	// the action defaults to gate.vote.
	GateConfig GateConfigReader
	// Requirements is the authoritative requirement read port used by resolve
	// isolation, requirement nomination endpoints and iteration requirement
	// reference validation. Nil fails closed.
	Requirements RequirementReader
	// ReleaseContent resolves release content references owned by domains
	// outside the planning slice (baseline, change, story, fix). Nil fails
	// closed for writes that include those reference kinds.
	ReleaseContent ReleaseContentReader
	// Planning is the iteration/release master store used by the slice-05
	// routes. Nil defaults to an in-memory store.
	Planning PlanningStore
	// Sync is the sync record and execution projection store. Nil defaults to
	// the planning store's sync provider when available, otherwise an empty
	// in-memory store.
	Sync SyncStore
	// ReleaseGates reports unfinished required execution gates on a release for
	// merge/acceptance gate responses. Nil means no gate items are configured.
	ReleaseGates ReleaseGateReader
	// PolicyAdmin is the explicit policy administration store. Nil defaults to
	// the in-memory policy store backing Policies when it supports admin CRUD,
	// otherwise an empty in-memory store.
	PolicyAdmin PolicyAdminStore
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
	r        chi.Router
	deps     Deps
	authz    *Authorizer
	people   *PeopleService
	planning *PlanningService
	policy   *PolicyService
	sync     *SyncService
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
	if deps.People == nil {
		deps.People = NewMemoryPeopleStore()
	}
	if deps.Planning == nil {
		deps.Planning = NewMemoryPlanningStore()
	}
	if deps.PolicyAdmin == nil {
		if admin, ok := deps.Policies.(PolicyAdminStore); ok {
			deps.PolicyAdmin = admin
		} else {
			deps.PolicyAdmin = NewMemoryPolicyStore()
		}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	tenantModeOn := func() bool { return true }
	if deps.TenantModeOn != nil {
		tenantModeOn = deps.TenantModeOn
	}
	authz := &Authorizer{
		Directory:    deps.Directory,
		Policies:     deps.Policies,
		Audit:        deps.Audit,
		TenantModeOn: tenantModeOn(),
		Now:          deps.Now,
	}
	rt := &Router{
		deps:     deps,
		authz:    authz,
		people:   NewPeopleService(authz, deps.People, deps.GateConfig, deps.Requirements, deps.Now),
		planning: NewPlanningService(authz, deps.Planning, deps.Requirements, deps.ReleaseContent, deps.Now),
		policy:   NewPolicyService(authz, deps.PolicyAdmin, deps.Now),
	}
	if deps.Sync == nil {
		if provider, ok := deps.Planning.(interface{ SyncStore() SyncStore }); ok {
			deps.Sync = provider.SyncStore()
		}
	}
	if deps.Sync == nil {
		deps.Sync = NewMemorySyncStore()
	}
	rt.deps = deps
	if memSync, ok := deps.Sync.(*MemorySyncStore); ok {
		if memPlanning, ok := deps.Planning.(*MemoryPlanningStore); ok {
			memSync.SetPlanningMirror(memPlanning)
		}
	}
	rt.sync = NewSyncService(authz, deps.Sync, rt.planning, deps.Now)
	rt.sync.releaseGates = deps.ReleaseGates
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

// HandleRaw registers a route outside the static endpoint catalog. The route
// still runs behind the unified identity middleware, but performs its own
// permission, validation and error-envelope handling.
func (rt *Router) HandleRaw(method, pattern string, h http.HandlerFunc) {
	if rt.r == nil {
		panic("collabv1: router is not mounted")
	}
	rt.r.Method(strings.ToUpper(method), pattern, h)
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
		trace := TraceID(r)
		template, action := routeTemplateAndAction(r)
		ctx := withTrace(r.Context(), trace)
		ctx = withRoute(ctx, r.Method, template)
		r = r.WithContext(ctx)
		id, err := rt.deps.Directory.ResolveIdentity(r.Context(), p, hint)
		if err != nil {
			rt.auditResolutionError(r, id, action, err)
			WriteError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(withIdentity(r.Context(), id)))
	})
}

func (rt *Router) auditResolutionError(r *http.Request, id Identity, action string, err *Error) {
	if err == nil || err.resolution == nil {
		return
	}
	if action == "" {
		action = "collab.identity.resolve"
	}
	meta := *err.resolution
	switch {
	case meta.security:
		rt.authz.AuditPlatformSecurity(r.Context(), id, action, err.Code, meta)
	case meta.crossTenant:
		rt.authz.AuditResolutionCrossTenant(r.Context(), id, action, err.Code, meta)
	}
}

// routeTemplateAndAction returns the route template (never the concrete URL)
// and attempted permission for the request. Chi's matched route pattern is
// preferred; a catalog fallback handles middleware stages without a pattern.
func routeTemplateAndAction(r *http.Request) (string, string) {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := rctx.RoutePattern(); strings.HasPrefix(pattern, APIPrefix) {
			if e, ok := LookupEndpoint(r.Method, strings.TrimPrefix(pattern, APIPrefix)); ok {
				return pattern, string(e.Permission)
			}
		}
	}
	for _, e := range EndpointCatalog {
		if !strings.EqualFold(e.Method, r.Method) {
			continue
		}
		template := APIPrefix + e.Path
		if matchRoutePath(template, r.URL.Path) {
			return template, string(e.Permission)
		}
	}
	return APIPrefix + "/{unmatched}", "collab.identity.resolve"
}

func matchRoutePath(pattern, actual string) bool {
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	actualParts := strings.Split(strings.Trim(actual, "/"), "/")
	if len(patternParts) != len(actualParts) {
		return false
	}
	for i := range patternParts {
		if strings.HasPrefix(patternParts[i], "{") && strings.HasSuffix(patternParts[i], "}") {
			if actualParts[i] == "" {
				return false
			}
			continue
		}
		if patternParts[i] != actualParts[i] {
			return false
		}
	}
	return true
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
			ctx = withRoute(ctx, r.Method, APIPrefix+spec.Path)
			r = r.WithContext(ctx)

			// Buffer the body so authorization runs before any payload
			// handling, idempotency can fingerprint it, and the handler can
			// decode it strictly after the guard passes.
			var rawBody []byte
			needsBody := spec.Write || spec.ScopeFrom == ScopeFromBody || spec.BodyProto != nil
			multipartUpload := isMultipartAttachmentRequest(spec.Method, spec.Path, r.Header.Get("Content-Type"))
			bodyLimit := int64(MaxBodyBytes)
			if multipartUpload {
				bodyLimit = int64(MaxAttachmentBodyBytes)
			}
			if needsBody {
				limited := io.LimitReader(r.Body, bodyLimit+1)
				data, readErr := io.ReadAll(limited)
				if readErr != nil {
					WriteError(w, r, ErrInvalidField("", "request body could not be read"))
					return
				}
				if int64(len(data)) > bodyLimit {
					if multipartUpload {
						WriteError(w, r, ErrInvalidField("file", "file must be at most 50 MB"))
					} else {
						WriteError(w, r, ErrInvalidField("", "request body too large"))
					}
					return
				}
				rawBody = data
				ctx = withBody(ctx, rawBody)
				r = r.WithContext(ctx)
				r.Body = io.NopCloser(bytes.NewReader(rawBody))
			}

			var bodyValue any
			if multipartUpload {
				parsed, parseErr := parseAttachmentUploadScope(rawBody, r.Header.Get("Content-Type"), r, id)
				if parseErr != nil {
					WriteError(w, r, parseErr)
					return
				}
				bodyValue = parsed
			} else if spec.BodyProto != nil {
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

			resolved, err := rt.resolveTarget(r, spec, bodyValue, rawBody, id)
			if err != nil {
				if spec.ScopeFrom == ScopeFromResource && err.Code == CodeNotFound {
					resID := chi.URLParam(r, spec.EffectiveIDParam())
					rt.authz.AuditLoaderMiss(r.Context(), id, spec.Permission, resID)
				}
				WriteError(w, r, err)
				return
			}
			scope, res := resolved.Scope, resolved.Resource
			requested, newScope := resolved.Requested, resolved.NewScope

			perm := spec.Permission
			if perm == PermAcceptanceDecide && res != nil && (res.Subtype == AcceptanceKindUserFinal || res.Kind == AcceptanceKindUserFinal) {
				// User final acceptance is recorded through a separate key and
				// is never derived from internal acceptance decisions.
				perm = PermAcceptanceUserConfirm
			}
			// Dynamic transition mapping runs in the public guard, not only in
			// the authorizer helper: leaving a terminal iteration maps to
			// iteration.reopen, while release transitions keep release.update.
			isReopen := false
			reopenFrom, transitionTo := "", ""
			if res != nil && isTransitionEndpoint(spec.Endpoint) {
				transitionTo = transitionTarget(bodyValue, rawBody)
				if actual := TransitionPermissionFor(res, transitionTo); actual != "" {
					perm = actual
				}
				if perm == PermIterationReopen {
					isReopen = true
					reopenFrom = res.State
				}
			}
			isScopeChange := false
			var scopeChangePerm Permission
			if res != nil && newScope != nil && isScopeChangeEndpoint(spec.Endpoint, res) {
				if actual, ok := ScopeChangePermissionFor(res.Kind, res.Subtype); ok {
					isScopeChange = true
					scopeChangePerm = actual
				}
			}

			var appliedAudit func(context.Context)
			if res != nil {
				authScope := scope
				if requested != nil {
					authScope = *requested
				}
				if isReopen {
					_, err = rt.authz.AuthorizeIterationTransition(r.Context(), id, authScope, res, transitionTo)
				} else {
					_, err = rt.authz.AuthorizeObject(r.Context(), id, perm, authScope, res)
				}
				if err == nil && isScopeChange {
					// The body scope is the target new scope of the scope
					// change, not a requested visibility scope. The chain
					// re-checks old-scope access, same tenant, sync lock, new
					// scope authorization, and associated edge coverage.
					_, err = rt.authz.AuthorizeScopeChange(r.Context(), id, ScopeChangeRequest{
						Target:        res,
						NewScope:      *newScope,
						RelatedScopes: res.RelatedScopes,
					})
				}
				if err == nil && isReopen {
					fromState, toState := reopenFrom, transitionTo
					target := res
					appliedAudit = func(auditCtx context.Context) {
						rt.authz.AuditIterationReopenApplied(auditCtx, id, target, fromState, toState)
					}
				}
				if err == nil && isScopeChange {
					oldScope := res.Scope
					newScopeValue := *newScope
					relatedCount := len(res.RelatedScopes)
					target := res
					appliedAudit = func(auditCtx context.Context) {
						rt.authz.AuditScopeChangeApplied(auditCtx, id, scopeChangePerm, oldScope, newScopeValue, target, relatedCount)
					}
				}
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
			if starter, ok := rt.deps.Idempotency.(interface {
				BeginTx(context.Context) (pgx.Tx, error)
			}); ok {
				tx, txErr := starter.BeginTx(ctx)
				if txErr != nil {
					WriteError(w, r, ErrInternal())
					return
				}
				if tx != nil {
					rt.serveIdempotentWriteTx(w, r, next, ctx, namespace, key, fingerprint, tx, spec.IfMatch, res, appliedAudit)
					return
				}
			}
			replay, idemErr := rt.deps.Idempotency.Begin(ctx, namespace, key, fingerprint)
			if idemErr != nil {
				WriteError(w, r, idemErr)
				return
			}
			if replay != nil {
				writeIdempotentReplay(w, r, replay)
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
				if appliedAudit != nil {
					appliedAudit(ctx)
				}
				rt.deps.Idempotency.Complete(ctx, namespace, key, fingerprint, rec.status, rec.Header().Get("Content-Type"), rec.body.Bytes())
			} else {
				rt.deps.Idempotency.Abort(ctx, namespace, key, fingerprint)
			}
		})
	}
}

// serveIdempotentWriteTx runs a write handler and its idempotency reservation,
// response persistence, business writes, and applied audit in one database
// transaction. The client response is flushed only after commit, so a crash
// before completion leaves no committed business state beside an empty
// reservation and a replay either re-executes once or returns the stored
// response atomically.
func (rt *Router) serveIdempotentWriteTx(w http.ResponseWriter, r *http.Request, next http.Handler, ctx context.Context, namespace, key, fingerprint string, tx pgx.Tx, ifMatch bool, res *ResourceMeta, appliedAudit func(context.Context)) {
	txCtx := withContextTx(ctx, tx)
	defer func() { _ = tx.Rollback(ctx) }()

	replay, idemErr := rt.deps.Idempotency.Begin(txCtx, namespace, key, fingerprint)
	if idemErr != nil {
		WriteError(w, r, idemErr)
		return
	}
	if replay != nil {
		_ = tx.Rollback(ctx)
		writeIdempotentReplay(w, r, replay)
		return
	}
	if ifMatch && res != nil {
		rev, ifErr := ParseIfMatch(r)
		if ifErr != nil {
			WriteError(w, r, ifErr)
			return
		}
		if rev != res.Rev {
			WriteError(w, r, ErrRevConflict(""))
			return
		}
	}

	rec := newBufferedResponseWriter()
	next.ServeHTTP(rec, r.WithContext(txCtx))
	if rec.status >= 200 && rec.status < 300 {
		if appliedAudit != nil {
			appliedAudit(txCtx)
		}
		if aerr := rt.deps.Idempotency.Complete(txCtx, namespace, key, fingerprint, rec.status, rec.Header().Get("Content-Type"), rec.body.Bytes()); aerr != nil {
			WriteError(w, r, aerr)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, ErrInternal())
			return
		}
		rec.flushTo(w)
		return
	}
	if aerr := rt.deps.Idempotency.Abort(txCtx, namespace, key, fingerprint); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, ErrInternal())
		return
	}
	rec.flushTo(w)
}

func writeIdempotentReplay(w http.ResponseWriter, r *http.Request, replay *IdempotencyRecord) {
	ct := replay.ContentType
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set(HeaderReplayed, "true")
	w.Header().Set(HeaderTraceID, TraceID(r))
	w.WriteHeader(replay.Status)
	_, _ = w.Write(replay.Body)
}

type targetResolution struct {
	Scope     Scope
	Resource  *ResourceMeta
	Requested *Scope
	NewScope  *Scope
}

func (rt *Router) resolveTarget(r *http.Request, spec RouteSpec, bodyValue any, rawBody []byte, id Identity) (targetResolution, *Error) {
	switch spec.ScopeFrom {
	case ScopeFromQuery:
		scope, err := ParseQueryScope(r, id.TenantID)
		if err != nil {
			return targetResolution{}, err
		}
		return targetResolution{Scope: scope}, nil

	case ScopeFromBody:
		scoped, ok := bodyValue.(ScopedRequest)
		if !ok || scoped.RequestScope() == nil {
			return targetResolution{}, ErrInvalidField("scope", "scope is required")
		}
		scope := *scoped.RequestScope()
		if err := scope.Validate(); err != nil {
			return targetResolution{}, err
		}
		return targetResolution{Scope: scope}, nil

	case ScopeFromResource:
		if spec.Loader == nil {
			return targetResolution{}, ErrInternal()
		}
		resID := chi.URLParam(r, spec.EffectiveIDParam())
		if resID == "" {
			return targetResolution{}, ErrNotFound()
		}
		// Loaders must load by id globally and never pre-filter by caller
		// visibility. Visibility and scope coverage are decided by the
		// Authorizer, after which both missing and hidden ids look the same.
		res, err := spec.Loader(r.Context(), r, resID)
		if err != nil {
			return targetResolution{}, err
		}
		if res == nil {
			return targetResolution{}, ErrNotFound()
		}
		if res.Scope.TenantID == "" || res.Scope.Validate() != nil {
			return targetResolution{}, ErrInternal()
		}
		var requested, newScope *Scope
		if isScopeChangeEndpoint(spec.Endpoint, res) {
			if s, ok := scopeChangeBodyScope(bodyValue, rawBody); ok {
				newScope = &s
			}
			if s, ok := queryRequestedScope(r); ok {
				requested = &s
			}
		} else if s, ok := requestedScope(r, bodyValue); ok {
			requested = &s
		}
		return targetResolution{
			Scope:     res.Scope,
			Resource:  res,
			Requested: requested,
			NewScope:  newScope,
		}, nil

	default:
		return targetResolution{}, ErrInternal()
	}
}

func isTransitionEndpoint(e Endpoint) bool {
	if e.Method != http.MethodPost || e.ScopeFrom != ScopeFromResource {
		return false
	}
	return e.Path == "/iterations/{id}/transition" || e.Path == "/releases/{id}/transition"
}

func isScopeChangeEndpoint(e Endpoint, res *ResourceMeta) bool {
	if res == nil || e.Method != http.MethodPatch || e.ScopeFrom != ScopeFromResource {
		return false
	}
	if e.Path != "/iterations/{id}" && e.Path != "/releases/{id}" {
		return false
	}
	_, ok := ScopeChangePermissionFor(res.Kind, res.Subtype)
	return ok
}

// transitionTarget reads the target state from a transition body. Typed
// bodies may implement TransitionRequest; the raw JSON fallback keeps the
// runtime mapping independent of business handler DTOs.
func transitionTarget(bodyValue any, rawBody []byte) string {
	if tr, ok := bodyValue.(TransitionRequest); ok {
		if to := strings.TrimSpace(tr.TransitionTarget()); to != "" {
			return to
		}
	}
	var payload struct {
		To string `json:"to"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(rawBody), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.To)
}

// scopeChangeBodyScope returns the target new scope carried by an iteration
// or release PATCH body. It accepts a typed ScopedRequest or the raw JSON
// "scope" field; null and absent scopes are not scope changes.
func scopeChangeBodyScope(bodyValue any, rawBody []byte) (Scope, bool) {
	if scoped, ok := bodyValue.(ScopedRequest); ok && scoped.RequestScope() != nil {
		return *scoped.RequestScope(), true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(rawBody), &payload); err != nil {
		return Scope{}, false
	}
	raw, ok := payload["scope"]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return Scope{}, false
	}
	var scope Scope
	if err := json.Unmarshal(raw, &scope); err != nil {
		return Scope{}, false
	}
	return scope, true
}

// requestedScope extracts an optional visibility scope from the body
// (ScopedRequest) or the query string on object routes.
func requestedScope(r *http.Request, bodyValue any) (Scope, bool) {
	if scoped, ok := bodyValue.(ScopedRequest); ok && scoped.RequestScope() != nil {
		s := *scoped.RequestScope()
		if s.Kind != "" || s.TenantID != "" {
			return s, true
		}
	}
	return queryRequestedScope(r)
}

func queryRequestedScope(r *http.Request) (Scope, bool) {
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

// bufferedResponseWriter captures a transactional handler response without
// writing to the client until the request transaction commits.
type bufferedResponseWriter struct {
	header  http.Header
	status  int
	written bool
	body    bytes.Buffer
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{header: make(http.Header), status: http.StatusOK}
}

func (bw *bufferedResponseWriter) Header() http.Header { return bw.header }

func (bw *bufferedResponseWriter) WriteHeader(status int) {
	if !bw.written {
		bw.status = status
		bw.written = true
	}
}

func (bw *bufferedResponseWriter) Write(p []byte) (int, error) {
	if !bw.written {
		bw.WriteHeader(http.StatusOK)
	}
	return bw.body.Write(p)
}

func (bw *bufferedResponseWriter) Flush() {}

func (bw *bufferedResponseWriter) flushTo(w http.ResponseWriter) {
	for key, values := range bw.header {
		w.Header()[key] = append([]string(nil), values...)
	}
	w.WriteHeader(bw.status)
	_, _ = w.Write(bw.body.Bytes())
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
