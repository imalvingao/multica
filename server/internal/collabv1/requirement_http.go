package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	RequirementViewAll           = "all"
	RequirementViewParticipating = "participating"
	RequirementViewCreated       = "created"
	RequirementViewPending       = "pending"
	RequirementViewStale         = "stale"

	maxRequirementTitleBytes = 4000
	maxTransitionComment     = 40000
)

// RequirementDeps bundles the stores required by the requirement routes.
type RequirementDeps struct {
	Requirements RequirementStore
	Templates    TemplateStore
	Notes        NoteStore
	Attachments  AttachmentStore
	Reviews      ReviewStore
	Handover     *HandoverService
	Baselines    BaselineStore
	Gates        GatePendingChecker
	// Events appends requirement lifecycle process events atomically with the
	// requirement write. When nil, lifecycle events are not emitted (legacy
	// fixtures).
	Events RequirementEventAppender
	// Tx supplies the outer transaction wrapping requirement writes and their
	// lifecycle events. When nil, PG requirement stores supply their own.
	Tx PGTxBeginner
}

// GatePendingChecker reports whether a requirement has unfinished required
// stage gate checks (EX-16). GateService implements it.
type GatePendingChecker interface {
	HasPendingGate(ctx context.Context, tenantID, requirementID string) (bool, *Error)
	CheckRequirementGateGuard(ctx context.Context, rec RequirementRecord, cfg TemplateConfig) *Error
}

// RequirementService implements the requirement, note, review, and attachment
// endpoints over the contract middleware.
type RequirementService struct {
	Requirements RequirementStore
	Templates    TemplateStore
	Notes        NoteStore
	Attachments  AttachmentStore
	Reviews      ReviewStore
	Handover     *HandoverService
	Baselines    BaselineStore
	Gates        GatePendingChecker
	Audit        AuditSink
	Events       RequirementEventAppender
	Tx           PGTxBeginner
	Now          func() time.Time
	authz        *Authorizer
}

func NewRequirementService(deps RequirementDeps) *RequirementService {
	svc := &RequirementService{
		Requirements: deps.Requirements,
		Templates:    deps.Templates,
		Notes:        deps.Notes,
		Attachments:  deps.Attachments,
		Reviews:      deps.Reviews,
		Handover:     deps.Handover,
		Baselines:    deps.Baselines,
		Gates:        deps.Gates,
		Audit:        NopAuditSink{},
		Events:       deps.Events,
		Now:          time.Now,
	}
	if deps.Tx != nil {
		svc.Tx = bindTxStarter(deps.Tx)
	} else if provider, ok := deps.Requirements.(interface{ TxStarter() PGTxBeginner }); ok {
		svc.Tx = provider.TxStarter()
	}
	return svc
}

func (s *RequirementService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// runEventedWrite runs a requirement mutation in a transaction that also
// carries its lifecycle event, outbox and notice fan-out. The boolean reports
// whether the write owned (and committed) its transaction so post-commit
// delivery runs after the event is visible; writes joining an outer request
// transaction skip immediate delivery and rely on the durable outbox worker.
func (s *RequirementService) runEventedWrite(ctx context.Context, fn func(txCtx context.Context, tx pgx.Tx) *Error) (bool, *Error) {
	if s.Events == nil {
		return false, fn(ctx, nil)
	}
	if existing := contextTxFrom(ctx); existing != nil {
		return false, fn(ctx, existing)
	}
	if s.Tx == nil {
		return true, fn(ctx, nil)
	}
	tx, err := s.Tx.Begin(ctx)
	if err != nil {
		return false, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	txCtx := withContextTx(ctx, tx)
	if ferr := fn(txCtx, tx); ferr != nil {
		return false, ferr
	}
	if err := tx.Commit(ctx); err != nil {
		return false, ErrInternal()
	}
	return true, nil
}

type requirementCreateRequest struct {
	Scope    *Scope            `json:"scope"`
	Type     string            `json:"type"`
	Title    string            `json:"title"`
	Owner    *string           `json:"owner,omitempty"`
	Priority *string           `json:"priority,omitempty"`
	Values   map[string]any    `json:"values,omitempty"`
	Roles    []RequirementRole `json:"roles,omitempty"`
}

func (r *requirementCreateRequest) RequestScope() *Scope { return r.Scope }

// nullableString distinguishes an absent JSON field from an explicit null.
type nullableString struct {
	Set   bool
	Value *string
}

func (n *nullableString) UnmarshalJSON(data []byte) error {
	n.Set = true
	if string(data) == "null" {
		n.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("value must be a string or null")
	}
	n.Value = &s
	return nil
}

// jsonKeyPresent records whether a JSON key appeared, including explicit null,
// while accepting any JSON value so handlers can reject the key consistently.
type jsonKeyPresent struct {
	Set bool
}

func (p *jsonKeyPresent) UnmarshalJSON([]byte) error {
	p.Set = true
	return nil
}

type requirementPatchRequest struct {
	Title    nullableString  `json:"title,omitempty"`
	Owner    nullableString  `json:"owner,omitempty"`
	Priority nullableString  `json:"priority,omitempty"`
	Values   *map[string]any `json:"values,omitempty"`
	Roles    jsonKeyPresent  `json:"roles,omitempty"`
}

// TransitionReceiver is one handover receiver named on a transition request.
type TransitionReceiver struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type requirementTransitionRequest struct {
	To        string               `json:"to"`
	Comment   string               `json:"comment,omitempty"`
	Receivers []TransitionReceiver `json:"receivers,omitempty"`
	Values    map[string]any       `json:"values,omitempty"`
}

func requirementResourceMeta(rec RequirementRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "requirement",
		Subtype: "requirement",
		Scope:   rec.Scope,
		State:   rec.State,
		Rev:     rec.Rev,
	}
}

func requirementLoader(store RequirementStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return requirementResourceMeta(rec), nil
	}
}

// RegisterRequirementRoutes mounts requirement CRUD, transition, note, review,
// and attachment routes on the collaboration router.
func RegisterRequirementRoutes(rt *Router, deps RequirementDeps) *RequirementService {
	if rt == nil {
		panic("collabv1: router is required for requirement routes")
	}
	if deps.Requirements == nil || deps.Templates == nil || deps.Notes == nil || deps.Attachments == nil || deps.Reviews == nil {
		panic("collabv1: requirement stores are required")
	}
	svc := NewRequirementService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	reqLoader := requirementLoader(deps.Requirements)
	rt.RegisterEndpoint(http.MethodGet, "/requirements", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/requirements", nil, func() any { return &requirementCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}", reqLoader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/requirements/{id}", reqLoader, nil, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodDelete, "/requirements/{id}", reqLoader, nil, svc.handleArchive)
	rt.RegisterEndpoint(http.MethodPost, "/requirements/{id}/transition", reqLoader, func() any { return &requirementTransitionRequest{} }, svc.handleTransition)
	svc.registerNoteRoutes(rt, reqLoader)
	svc.registerReviewRoutes(rt, reqLoader)
	svc.registerAttachmentRoutes(rt, reqLoader)
	return svc
}

// ---- field helpers ----

type requirementFieldSpec struct {
	typ      string
	options  []string
	required bool
	topLevel bool
}

func isTopLevelRequirementField(key string) bool {
	return key == "title" || key == "owner" || key == "priority"
}

func requirementFieldSpecs(cfg TemplateConfig) map[string]requirementFieldSpec {
	specs := make(map[string]requirementFieldSpec, len(BuiltinFieldTypes)+len(cfg.Fields))
	for key, typ := range BuiltinFieldTypes {
		specs[key] = requirementFieldSpec{typ: typ, topLevel: isTopLevelRequirementField(key)}
	}
	for _, f := range cfg.Fields {
		specs[f.Key] = requirementFieldSpec{typ: f.Type, options: f.Options, required: f.Required}
	}
	return specs
}

func findStateDef(cfg TemplateConfig, code string) *StateDef {
	for i := range cfg.States {
		if cfg.States[i].Code == code {
			st := cfg.States[i]
			return &st
		}
	}
	return nil
}

func normalizeRequirementTitle(raw string) (string, *Error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "", ErrInvalidField("title", "title is required")
	}
	if len(title) > maxRequirementTitleBytes {
		return "", ErrInvalidField("title", "title must be at most 4000 characters")
	}
	return title, nil
}

func normalizeRequirementOwner(raw string) (string, *Error) {
	owner := strings.TrimSpace(raw)
	if owner == "" {
		return "", nil
	}
	if !ValidUUID(owner) || strings.ToLower(owner) != owner {
		return "", ErrInvalidField("owner", "owner must be a canonical UUID")
	}
	return owner, nil
}

func normalizeRequirementPriority(raw string) (string, *Error) {
	priority := strings.TrimSpace(raw)
	if priority == "" {
		return "", nil
	}
	if len(priority) > 4000 {
		return "", ErrInvalidField("priority", "priority must be at most 4000 characters")
	}
	return priority, nil
}

func validateRequirementRoles(roles []RequirementRole) ([]RequirementRole, *Error) {
	out := make([]RequirementRole, 0, len(roles))
	seen := map[string]bool{}
	for i, entry := range roles {
		role := strings.TrimSpace(entry.Role)
		if !configSlugRe.MatchString(role) {
			return nil, ErrInvalidField(fmt.Sprintf("roles[%d].role", i), "role must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		if seen[role] {
			return nil, ErrInvalidField(fmt.Sprintf("roles[%d].role", i), "duplicate role assignment")
		}
		seen[role] = true
		if len(entry.Users) == 0 {
			return nil, ErrInvalidField(fmt.Sprintf("roles[%d].users", i), "role users must contain at least one user id")
		}
		users := make([]string, 0, len(entry.Users))
		for j, raw := range entry.Users {
			user := strings.TrimSpace(raw)
			if !ValidUUID(user) || strings.ToLower(user) != user {
				return nil, ErrInvalidField(fmt.Sprintf("roles[%d].users[%d]", i, j), "user id must be a canonical UUID")
			}
			users = append(users, user)
		}
		out = append(out, RequirementRole{Role: role, Users: dedupeStrings(users)})
	}
	return out, nil
}

func fieldValueMissing(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	}
	return false
}

// validateRequirementValues validates the values map against the pinned
// template field definitions. Nil entries are dropped by callers before this
// check runs.
func validateRequirementValues(values map[string]any, cfg TemplateConfig) *Error {
	specs := requirementFieldSpecs(cfg)
	for key, val := range values {
		if isTopLevelRequirementField(key) {
			return ErrInvalidField("values."+key, "field "+key+" must be provided at the top level, not in values")
		}
		spec, ok := specs[key]
		if !ok {
			return ErrInvalidField("values."+key, "unknown field")
		}
		if val == nil {
			return ErrInvalidField("values."+key, "value must not be null")
		}
		if err := validateConfigValue("values."+key, spec.typ, spec.options, val); err != nil {
			return err
		}
	}
	return nil
}

func validateCustomRequiredValues(values map[string]any, cfg TemplateConfig) *Error {
	for _, f := range cfg.Fields {
		if !f.Required {
			continue
		}
		if fieldValueMissing(values[f.Key]) {
			return ErrInvalidField("values."+f.Key, "field is required by the template")
		}
	}
	return nil
}

func validateRequirementRecord(rec *RequirementRecord, cfg TemplateConfig) *Error {
	title, err := normalizeRequirementTitle(rec.Title)
	if err != nil {
		return err
	}
	rec.Title = title
	owner, err := normalizeRequirementOwner(rec.Owner)
	if err != nil {
		return err
	}
	rec.Owner = owner
	priority, err := normalizeRequirementPriority(rec.Priority)
	if err != nil {
		return err
	}
	rec.Priority = priority
	clean := map[string]any{}
	for key, val := range rec.Values {
		if val == nil {
			continue
		}
		clean[key] = val
	}
	if err := validateRequirementValues(clean, cfg); err != nil {
		return err
	}
	rec.Values = clean
	return validateCustomRequiredValues(rec.Values, cfg)
}

// applyRequirementField sets one field value by key. A nil value clears owner,
// priority, and values entries; title cannot be cleared.
func applyRequirementField(rec *RequirementRecord, key string, val any, path string) *Error {
	switch key {
	case "title":
		s, ok := val.(string)
		if !ok {
			return ErrInvalidField(path, "title must be a non-empty string")
		}
		title, err := normalizeRequirementTitle(s)
		if err != nil {
			return ErrInvalidField(path, "title must be a non-empty string of at most 4000 characters")
		}
		rec.Title = title
	case "owner":
		if val == nil {
			rec.Owner = ""
			return nil
		}
		s, ok := val.(string)
		if !ok {
			return ErrInvalidField(path, "owner must be a canonical UUID or null")
		}
		owner, err := normalizeRequirementOwner(s)
		if err != nil || owner == "" {
			return ErrInvalidField(path, "owner must be a canonical UUID or null")
		}
		rec.Owner = owner
	case "priority":
		if val == nil {
			rec.Priority = ""
			return nil
		}
		s, ok := val.(string)
		if !ok {
			return ErrInvalidField(path, "priority must be a non-empty string or null")
		}
		priority, err := normalizeRequirementPriority(s)
		if err != nil || priority == "" {
			return ErrInvalidField(path, "priority must be a non-empty string or null")
		}
		rec.Priority = priority
	default:
		if rec.Values == nil {
			rec.Values = map[string]any{}
		}
		if val == nil {
			delete(rec.Values, key)
			return nil
		}
		rec.Values[key] = val
	}
	return nil
}

func resolveActiveTemplate(ctx context.Context, store TemplateStore, scope Scope, typ string) (TemplateRecord, *Error) {
	records, err := store.List(ctx, scope.TenantID, ScopeChain(scope), typ, []string{TemplateVersionActive})
	if err != nil {
		return TemplateRecord{}, err
	}
	effective := ResolveEffectiveTemplates(scope, records)
	for _, eff := range effective {
		if eff.Template.Type == typ {
			return eff.Template, nil
		}
	}
	return TemplateRecord{}, ErrInvalidField("type", "no active template is configured for this type in the requested scope")
}

// ---- audit / allowed actions ----

func (s *RequirementService) auditRequirement(ctx context.Context, r *http.Request, ident Identity, action string, rec RequirementRecord, extra map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	metadata := map[string]any{
		"scope_kind": string(rec.Scope.Kind),
		"type":       rec.Type,
		"state":      rec.State,
		"rev":        rec.Rev,
	}
	for k, v := range extra {
		metadata[k] = v
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    rec.Scope.TenantID,
		WorkspaceID: rec.Scope.WorkspaceID,
		ProjectID:   rec.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     ident.ActorID(),
		TargetType:  "requirement",
		TargetID:    rec.ID,
		Result:      "success",
		RequestID:   TraceID(r),
		Metadata:    metadata,
	})
}

// allowedActions returns the lifecycle actions the caller may perform on the
// requirement, intersected with the caller's effective permissions. Archived
// or handover-locked requirements yield an empty list.
func (s *RequirementService) allowedActions(ctx context.Context, ident Identity, rec RequirementRecord, st *StateDef, cfg *TemplateConfig) []string {
	actions := []string{}
	if s == nil || s.authz == nil {
		return actions
	}
	if rec.Archived() || rec.HandoverLockID != "" {
		return actions
	}
	a := s.authz
	if !a.tenantModeEnabled() || ident.PlatformAdmin {
		return actions
	}
	scope := rec.Scope
	if scope.TenantID == "" || scope.Validate() != nil {
		return actions
	}
	if ident.TenantID != "" && scope.TenantID != ident.TenantID {
		return actions
	}
	access, err := a.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return actions
	}
	if err := a.checkAccess(ident, scope, access, true); err != nil {
		return actions
	}
	readable, allowErr := a.allowed(ctx, ident, access, scope, PermRequirementRead)
	if allowErr != nil || !readable {
		return actions
	}
	can := func(perm Permission) bool {
		spec, ok := LookupPermission(perm)
		if !ok || (spec.HumanOnly && !ident.IsHuman()) {
			return false
		}
		allowed, allowErr := a.allowed(ctx, ident, access, scope, perm)
		return allowErr == nil && allowed
	}
	if can(PermRequirementUpdate) {
		actions = append(actions, "update")
	}
	if can(PermRequirementTransition) && cfg != nil && st != nil && !st.Terminal {
		leavingBaselineOK := true
		if s.Baselines != nil && st.BaselineConfirmed {
			if _, berr := s.Baselines.CurrentConfirmed(ctx, rec.ID); berr != nil {
				leavingBaselineOK = false
			}
		}
		for _, edge := range cfg.Edges {
			if edge.From != rec.State {
				continue
			}
			target := findStateDef(*cfg, edge.To)
			if target == nil {
				continue
			}
			if target.BaselineConfirmed {
				if s.Baselines == nil {
					continue
				}
				if _, berr := s.Baselines.CurrentConfirmed(ctx, rec.ID); berr != nil {
					continue
				}
			} else if !leavingBaselineOK {
				continue
			}
			actions = append(actions, "transition")
			break
		}
	}
	if can(PermRequirementArchive) {
		actions = append(actions, "archive")
	}
	return actions
}

// ---- requirement handlers ----

func (s *RequirementService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req requirementCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	typ := strings.TrimSpace(req.Type)
	if !configSlugRe.MatchString(typ) {
		WriteError(w, r, ErrInvalidField("type", "type must match ^[a-z][a-z0-9_-]{0,63}$"))
		return
	}
	tpl, err := resolveActiveTemplate(r.Context(), s.Templates, scope, typ)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	cfg := tpl.TemplateConfig()
	cfg.Normalize()
	var initial *StateDef
	for i := range cfg.States {
		if cfg.States[i].Initial {
			st := cfg.States[i]
			initial = &st
			break
		}
	}
	if initial == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	rec := RequirementRecord{
		Scope:           scope,
		Type:            typ,
		TemplateID:      tpl.ID,
		TemplateVersion: tpl.Version,
		TemplateRev:     tpl.Rev,
		Title:           req.Title,
		State:           initial.Code,
		Values:          map[string]any{},
	}
	if req.Owner != nil {
		rec.Owner = *req.Owner
	}
	if req.Priority != nil {
		rec.Priority = *req.Priority
	}
	for key, val := range req.Values {
		if val == nil {
			continue
		}
		rec.Values[key] = val
	}
	for _, f := range cfg.Fields {
		if f.Default == nil {
			continue
		}
		if _, exists := rec.Values[f.Key]; !exists {
			rec.Values[f.Key] = f.Default
		}
	}
	roles, roleErr := validateRequirementRoles(req.Roles)
	if roleErr != nil {
		WriteError(w, r, roleErr)
		return
	}
	rec.Roles = roles
	if err := validateRequirementRecord(&rec, cfg); err != nil {
		WriteError(w, r, err)
		return
	}
	created, _, err := s.createRequirementWithEvent(r.Context(), ident, rec)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditRequirement(r.Context(), r, ident, "requirement.create", created, map[string]any{"template_id": created.TemplateID, "template_version": created.TemplateVersion})
	WriteData(w, r, http.StatusCreated, created.View(initial), s.allowedActions(r.Context(), ident, created, initial, &cfg))
}

func (s *RequirementService) createRequirementWithEvent(ctx context.Context, ident Identity, rec RequirementRecord) (RequirementRecord, []RequirementEventReceipt, *Error) {
	var created RequirementRecord
	var receipts []RequirementEventReceipt
	now := s.now()
	deliver, err := s.runEventedWrite(ctx, func(txCtx context.Context, tx pgx.Tx) *Error {
		out, createErr := s.Requirements.Create(txCtx, rec, ident.ActorID(), now)
		if createErr != nil {
			return createErr
		}
		created = out
		ev := newRequirementCreatedEvent(created, ident, traceFromContext(txCtx), now)
		receipt, evErr := appendRequirementEvent(txCtx, s.Events, tx, ev)
		if evErr != nil {
			if undo := requirementUndoFor(s.Requirements); undo != nil {
				undo.DeleteRecord(created.ID)
			}
			return evErr
		}
		if receipt.EventID != "" {
			receipts = append(receipts, receipt)
		}
		return nil
	})
	if err != nil {
		return RequirementRecord{}, nil, err
	}
	if deliver {
		deliverRequirementEvents(ctx, s.Events, receipts)
	}
	return created, receipts, nil
}

func (s *RequirementService) loadPinnedTemplate(ctx context.Context, rec RequirementRecord) (TemplateConfig, *Error) {
	tpl, err := s.Templates.GetByID(ctx, rec.TemplateID)
	if err != nil {
		if err.Code == CodeNotFound {
			return TemplateConfig{}, ErrInternal()
		}
		return TemplateConfig{}, err
	}
	cfg := tpl.TemplateConfig()
	cfg.Normalize()
	return cfg, nil
}

func (s *RequirementService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	cfg, err := s.loadPinnedTemplate(r.Context(), rec)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	st := findStateDef(cfg, rec.State)
	if st == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(st), s.allowedActions(r.Context(), ident, rec, st, &cfg))
}

func (s *RequirementService) handlePatch(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req requirementPatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Roles.Set {
		WriteError(w, r, ErrInvalidField("roles", "roles cannot be modified via PATCH; roles may only be provided on create"))
		return
	}
	if !req.Title.Set && !req.Owner.Set && !req.Priority.Set && req.Values == nil {
		WriteError(w, r, ErrInvalidField("", "at least one editable field must be provided"))
		return
	}
	current, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if current.HandoverLockID != "" {
		WriteError(w, r, requirementLockedError())
		return
	}
	cfg, err := s.loadPinnedTemplate(r.Context(), current)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	st := findStateDef(cfg, current.State)
	if st == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	editable := func(field string) bool {
		return containsString(st.EditableFields, field)
	}
	candidate := cloneRequirementRecord(current)
	changed := []string{}
	if req.Title.Set {
		if !editable("title") {
			WriteError(w, r, ErrInvalidField("title", "field is not editable in the current state"))
			return
		}
		if req.Title.Value == nil {
			WriteError(w, r, ErrInvalidField("title", "title must be a non-empty string"))
			return
		}
		if ferr := applyRequirementField(&candidate, "title", *req.Title.Value, "title"); ferr != nil {
			WriteError(w, r, ferr)
			return
		}
		changed = append(changed, "title")
	}
	if req.Owner.Set {
		if !editable("owner") {
			WriteError(w, r, ErrInvalidField("owner", "field is not editable in the current state"))
			return
		}
		var val any
		if req.Owner.Value != nil {
			val = *req.Owner.Value
		}
		if ferr := applyRequirementField(&candidate, "owner", val, "owner"); ferr != nil {
			WriteError(w, r, ferr)
			return
		}
		changed = append(changed, "owner")
	}
	if req.Priority.Set {
		if !editable("priority") {
			WriteError(w, r, ErrInvalidField("priority", "field is not editable in the current state"))
			return
		}
		var val any
		if req.Priority.Value != nil {
			val = *req.Priority.Value
		}
		if ferr := applyRequirementField(&candidate, "priority", val, "priority"); ferr != nil {
			WriteError(w, r, ferr)
			return
		}
		changed = append(changed, "priority")
	}
	if req.Values != nil {
		keys := make([]string, 0, len(*req.Values))
		for key := range *req.Values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if isTopLevelRequirementField(key) {
				WriteError(w, r, ErrInvalidField("values."+key, "field "+key+" must be provided at the top level, not in values"))
				return
			}
			if !editable(key) {
				WriteError(w, r, ErrInvalidField("values."+key, "field is not editable in the current state"))
				return
			}
			if ferr := applyRequirementField(&candidate, key, (*req.Values)[key], "values."+key); ferr != nil {
				WriteError(w, r, ferr)
				return
			}
			changed = append(changed, "values."+key)
		}
	}
	if err := validateRequirementRecord(&candidate, cfg); err != nil {
		WriteError(w, r, err)
		return
	}
	candidate.State = current.State
	var updated RequirementRecord
	var receipts []RequirementEventReceipt
	now := s.now()
	var restore func()
	deliver, updateErr := s.runEventedWrite(r.Context(), func(txCtx context.Context, tx pgx.Tx) *Error {
		if undo := requirementUndoFor(s.Requirements); undo != nil {
			restore = undo.SnapshotRecord(current.ID)
		}
		out, err := s.Requirements.Update(txCtx, scope.TenantID, current.ID, meta.Rev, candidate, ident.ActorID(), now)
		if err != nil {
			return err
		}
		updated = out
		ev := newRequirementUpdatedEvent(updated, changed, ident, traceFromContext(txCtx), now)
		receipt, evErr := appendRequirementEvent(txCtx, s.Events, tx, ev)
		if evErr != nil {
			if restore != nil {
				restore()
			}
			return evErr
		}
		if receipt.EventID != "" {
			receipts = append(receipts, receipt)
		}
		return nil
	})
	if updateErr != nil {
		WriteError(w, r, updateErr)
		return
	}
	if deliver {
		deliverRequirementEvents(r.Context(), s.Events, receipts)
	}
	s.auditRequirement(r.Context(), r, ident, "requirement.update", updated, map[string]any{"fields": changed})
	WriteData(w, r, http.StatusOK, updated.View(st), s.allowedActions(r.Context(), ident, updated, st, &cfg))
}

func (s *RequirementService) handleArchive(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	current, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if current.HandoverLockID != "" {
		WriteError(w, r, requirementLockedError())
		return
	}
	cfg, err := s.loadPinnedTemplate(r.Context(), current)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	st := findStateDef(cfg, current.State)
	if st == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	var guard RequirementWriteGuard
	if s.Gates != nil {
		guard = func(gctx context.Context, locked RequirementRecord) *Error {
			return s.Gates.CheckRequirementGateGuard(gctx, locked, cfg)
		}
	}
	var archived RequirementRecord
	var receipts []RequirementEventReceipt
	now := s.now()
	var restore func()
	deliver, archiveErr := s.runEventedWrite(r.Context(), func(txCtx context.Context, tx pgx.Tx) *Error {
		if undo := requirementUndoFor(s.Requirements); undo != nil {
			restore = undo.SnapshotRecord(current.ID)
		}
		out, err := s.Requirements.ArchiveGuarded(txCtx, scope.TenantID, current.ID, meta.Rev, ident.ActorID(), now, guard)
		if err != nil {
			return err
		}
		archived = out
		ev := newRequirementArchivedEvent(archived, ident, traceFromContext(txCtx), now)
		receipt, evErr := appendRequirementEvent(txCtx, s.Events, tx, ev)
		if evErr != nil {
			if restore != nil {
				restore()
			}
			return evErr
		}
		if receipt.EventID != "" {
			receipts = append(receipts, receipt)
		}
		return nil
	})
	if archiveErr != nil {
		WriteError(w, r, archiveErr)
		return
	}
	if deliver {
		deliverRequirementEvents(r.Context(), s.Events, receipts)
	}
	s.auditRequirement(r.Context(), r, ident, "requirement.archive", archived, nil)
	WriteData(w, r, http.StatusOK, archived.View(st), s.allowedActions(r.Context(), ident, archived, st, &cfg))
}

func validateTransitionReceivers(edge EdgeDef, rec RequirementRecord, receivers []TransitionReceiver) ([]TransitionReceiver, *Error) {
	out := make([]TransitionReceiver, 0, len(receivers))
	seen := map[string]bool{}
	roleUsers := map[string]bool{}
	if edge.ReceiverScope != nil && len(edge.ReceiverScope.Roles) > 0 {
		allowedRoles := stringSet(edge.ReceiverScope.Roles)
		for _, role := range rec.Roles {
			if allowedRoles[role.Role] {
				for _, user := range role.Users {
					roleUsers[user] = true
				}
			}
		}
	}
	userIDs := map[string]bool{}
	if edge.ReceiverScope != nil && len(edge.ReceiverScope.UserIDs) > 0 {
		for _, id := range edge.ReceiverScope.UserIDs {
			userIDs[id] = true
		}
	}
	for _, receiver := range receivers {
		kind := strings.TrimSpace(receiver.Kind)
		if kind != "user" && kind != "agent" {
			return nil, ErrInvalidField("receivers", "receiver kind must be user or agent")
		}
		rid := strings.TrimSpace(receiver.ID)
		if !ValidUUID(rid) || strings.ToLower(rid) != rid {
			return nil, ErrInvalidField("receivers", "receiver id must be a canonical UUID")
		}
		if edge.ReceiverScope != nil {
			if len(edge.ReceiverScope.Kinds) > 0 && !containsString(edge.ReceiverScope.Kinds, kind) {
				return nil, ErrInvalidField("receivers", "receiver kind is not allowed by receiver_scope")
			}
			// roles and user_ids describe human users only. An agent receiver
			// cannot be authorized by a user list or a role's user set, so a
			// scope with either restriction rejects agents.
			if kind == "agent" {
				if len(edge.ReceiverScope.Roles) > 0 || len(userIDs) > 0 {
					return nil, ErrInvalidField("receivers", "agent receiver is not allowed when receiver_scope restricts users")
				}
			} else {
				if len(edge.ReceiverScope.Roles) > 0 && !roleUsers[rid] {
					return nil, ErrInvalidField("receivers", "receiver is not assigned to an allowed role")
				}
				if len(userIDs) > 0 && !userIDs[rid] {
					return nil, ErrInvalidField("receivers", "receiver is not listed in receiver_scope")
				}
			}
		}
		key := kind + ":" + rid
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, TransitionReceiver{Kind: kind, ID: rid})
	}
	return out, nil
}

type preparedRequirementTransition struct {
	Edge        EdgeDef
	TargetState *StateDef
	Candidate   RequirementRecord
	Receivers   []Receiver
	Comment     string
}

// prepareRequirementTransition validates a transition request against the
// pinned template without mutating any state. It is shared by the ordinary
// transition handler and the handover create endpoint so both apply identical
// edge, field, comment and receiver-scope rules.
func prepareRequirementTransition(cfg TemplateConfig, current RequirementRecord, to, comment string, values map[string]any, receivers []Receiver) (preparedRequirementTransition, *Error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return preparedRequirementTransition{}, ErrInvalidField("to", "target state is required")
	}
	var edge *EdgeDef
	for i := range cfg.Edges {
		if cfg.Edges[i].From == current.State && cfg.Edges[i].To == to {
			cp := cfg.Edges[i]
			edge = &cp
			break
		}
	}
	if edge == nil {
		return preparedRequirementTransition{}, ErrInvalidEdge(fmt.Sprintf("transition from %q to %q is not allowed by the pinned template", current.State, to))
	}
	targetState := findStateDef(cfg, to)
	if targetState == nil {
		return preparedRequirementTransition{}, ErrInternal()
	}
	comment = strings.TrimSpace(comment)
	if edge.CommentRequired && comment == "" {
		return preparedRequirementTransition{}, ErrInvalidField("comment", "a comment is required for this transition")
	}
	if len(comment) > maxTransitionComment {
		return preparedRequirementTransition{}, ErrInvalidField("comment", "comment must be at most 40000 characters")
	}
	if !edge.HandoverRequired && len(receivers) > 0 {
		return preparedRequirementTransition{}, ErrInvalidField("receivers", "receivers are only allowed on handover transitions")
	}
	specs := requirementFieldSpecs(cfg)
	candidate := cloneRequirementRecord(current)
	for key := range edge.Defaults {
		val := edge.Defaults[key]
		if val == nil {
			continue
		}
		if _, known := specs[key]; !known {
			continue
		}
		path := "values." + key
		if isTopLevelRequirementField(key) {
			path = key
		}
		if ferr := applyRequirementField(&candidate, key, val, path); ferr != nil {
			return preparedRequirementTransition{}, ferr
		}
	}
	requestKeys := make([]string, 0, len(values))
	for key := range values {
		requestKeys = append(requestKeys, key)
	}
	sort.Strings(requestKeys)
	editable := stringSet(edge.EditableFields)
	for _, key := range requestKeys {
		if _, known := specs[key]; !known {
			return preparedRequirementTransition{}, ErrInvalidField("values."+key, "unknown field")
		}
		if !editable[key] {
			return preparedRequirementTransition{}, ErrInvalidField("values."+key, "field is not editable on this transition")
		}
		path := "values." + key
		if isTopLevelRequirementField(key) {
			path = key
		}
		if ferr := applyRequirementField(&candidate, key, values[key], path); ferr != nil {
			return preparedRequirementTransition{}, ferr
		}
	}
	if err := validateRequirementRecord(&candidate, cfg); err != nil {
		return preparedRequirementTransition{}, err
	}
	for _, field := range edge.RequiredFields {
		missing := false
		path := "values." + field
		switch field {
		case "title":
			path = "title"
			missing = strings.TrimSpace(candidate.Title) == ""
		case "owner":
			path = "owner"
			missing = candidate.Owner == ""
		case "priority":
			path = "priority"
			missing = candidate.Priority == ""
		default:
			missing = fieldValueMissing(candidate.Values[field])
		}
		if missing {
			return preparedRequirementTransition{}, ErrInvalidField(path, "field is required for this transition")
		}
	}
	if edge.HandoverRequired && len(receivers) == 0 {
		return preparedRequirementTransition{}, ErrInvalidField("receivers", "a handover requires at least one receiver")
	}
	transitionReceivers := make([]TransitionReceiver, 0, len(receivers))
	for _, receiver := range receivers {
		transitionReceivers = append(transitionReceivers, TransitionReceiver{Kind: receiver.Kind, ID: receiver.ID})
	}
	normalized, recvErr := validateTransitionReceivers(*edge, candidate, transitionReceivers)
	if recvErr != nil {
		return preparedRequirementTransition{}, recvErr
	}
	outReceivers := make([]Receiver, 0, len(normalized))
	for _, receiver := range normalized {
		outReceivers = append(outReceivers, Receiver{Kind: receiver.Kind, ID: receiver.ID})
	}
	return preparedRequirementTransition{
		Edge:        *edge,
		TargetState: targetState,
		Candidate:   candidate,
		Receivers:   outReceivers,
		Comment:     comment,
	}, nil
}

func transitionReceiversAsContract(receivers []TransitionReceiver) []Receiver {
	out := make([]Receiver, 0, len(receivers))
	for _, receiver := range receivers {
		out = append(out, Receiver{Kind: receiver.Kind, ID: receiver.ID})
	}
	return out
}

func (s *RequirementService) handleTransition(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req requirementTransitionRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	to := strings.TrimSpace(req.To)
	if to == "" {
		WriteError(w, r, ErrInvalidField("to", "target state is required"))
		return
	}
	current, err := s.Requirements.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if current.HandoverLockID != "" {
		WriteError(w, r, requirementLockedError())
		return
	}
	if current.Rev != meta.Rev {
		WriteError(w, r, ErrRevConflict(""))
		return
	}
	cfg, err := s.loadPinnedTemplate(r.Context(), current)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if findStateDef(cfg, current.State) == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	prep, prepErr := prepareRequirementTransition(cfg, current, to, req.Comment, req.Values, transitionReceiversAsContract(req.Receivers))
	if prepErr != nil {
		WriteError(w, r, prepErr)
		return
	}
	targetState := findStateDef(cfg, to)
	if targetState == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	if targetState.BaselineConfirmed {
		if s.Baselines == nil {
			WriteError(w, r, ErrInvalidEdge(fmt.Sprintf("transition from %q to %q enters the baseline_confirmed state and requires the baseline confirmation flow", current.State, to)))
			return
		}
		if _, berr := s.Baselines.CurrentConfirmed(r.Context(), current.ID); berr != nil {
			WriteError(w, r, berr)
			return
		}
	} else if s.Baselines != nil {
		if currentState := findStateDef(cfg, current.State); currentState != nil && currentState.BaselineConfirmed {
			if _, berr := s.Baselines.CurrentConfirmed(r.Context(), current.ID); berr != nil {
				WriteError(w, r, berr)
				return
			}
		}
	}
	var writeGuard RequirementWriteGuard
	if (targetState.Terminal || isClosedRequirementState(to)) && s.Gates != nil {
		writeGuard = func(gctx context.Context, locked RequirementRecord) *Error {
			return s.Gates.CheckRequirementGateGuard(gctx, locked, cfg)
		}
	}
	if prep.Edge.HandoverRequired {
		if writeGuard != nil {
			if guardErr := writeGuard(r.Context(), current); guardErr != nil {
				WriteError(w, r, guardErr)
				return
			}
		}
		if s.Handover == nil {
			WriteError(w, r, ErrInvalidEdge(fmt.Sprintf("handover transition from %q to %q requires the handover flow and is not available yet", current.State, to)))
			return
		}
		if _, createErr := s.Handover.CreateFromTransitionWithGuard(r.Context(), ident, current, prep.Candidate, prep.Edge, prep.Receivers, prep.Comment, writeGuard); createErr != nil {
			WriteError(w, r, createErr)
			return
		}
		updated, getErr := s.Requirements.GetByID(r.Context(), current.ID)
		if getErr != nil {
			WriteError(w, r, getErr)
			return
		}
		currentState := findStateDef(cfg, updated.State)
		if currentState == nil {
			WriteError(w, r, ErrInternal())
			return
		}
		WriteData(w, r, http.StatusOK, updated.View(currentState), s.allowedActions(r.Context(), ident, updated, currentState, &cfg))
		return
	}
	candidate := prep.Candidate
	candidate.State = prep.Edge.To
	var transitionNote *NoteRecord
	if prep.Comment != "" {
		transitionNote = &NoteRecord{
			Scope:         current.Scope,
			RequirementID: current.ID,
			Kind:          NoteKindTransition,
			Body:          prep.Comment,
		}
	}
	var updated RequirementRecord
	var createdNote *NoteRecord
	var receipts []RequirementEventReceipt
	now := s.now()
	var restore func()
	deliver, transErr := s.runEventedWrite(r.Context(), func(txCtx context.Context, tx pgx.Tx) *Error {
		if undo := requirementUndoFor(s.Requirements); undo != nil {
			restore = undo.SnapshotRecord(current.ID)
		}
		out, note, err := s.Requirements.ApplyTransitionGuarded(txCtx, scope.TenantID, current.ID, meta.Rev, candidate, ident.ActorID(), now, transitionNote, s.Notes, writeGuard)
		if err != nil {
			return err
		}
		updated = out
		createdNote = note
		noteID := ""
		if createdNote != nil {
			noteID = createdNote.ID
		}
		reopen := false
		if fromState := findStateDef(cfg, current.State); fromState != nil && !targetState.Terminal && (fromState.Terminal || isClosedRequirementState(fromState.Code)) {
			reopen = true
		}
		ev := newRequirementTransitionedEvent(
			updated,
			current.State,
			updated.State,
			noteID,
			"",
			reopen,
			requirementChangedFields(current, updated),
			requirementActorFromIdentity(ident),
			traceFromContext(txCtx),
			now,
		)
		receipt, evErr := appendRequirementEvent(txCtx, s.Events, tx, ev)
		if evErr != nil {
			if restore != nil {
				restore()
			}
			undoCreatedNote(s.Notes, createdNote)
			return evErr
		}
		if receipt.EventID != "" {
			receipts = append(receipts, receipt)
		}
		return nil
	})
	if transErr != nil {
		WriteError(w, r, transErr)
		return
	}
	if deliver {
		deliverRequirementEvents(r.Context(), s.Events, receipts)
	}
	noteID := ""
	if createdNote != nil {
		noteID = createdNote.ID
	}
	extra := map[string]any{
		"from_state":     current.State,
		"to_state":       updated.State,
		"has_comment":    prep.Comment != "",
		"receiver_count": len(prep.Receivers),
	}
	if fromState := findStateDef(cfg, current.State); fromState != nil && !targetState.Terminal && (fromState.Terminal || isClosedRequirementState(fromState.Code)) {
		extra["reopen"] = true
	}
	if noteID != "" {
		extra["note_id"] = noteID
	}
	s.auditRequirement(r.Context(), r, ident, "requirement.transition", updated, extra)
	WriteData(w, r, http.StatusOK, updated.View(prep.TargetState), s.allowedActions(r.Context(), ident, updated, prep.TargetState, &cfg))
}

// ---- list ----

func isClosedRequirementState(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "closed", "rejected", "cancelled", "canceled", "archived":
		return true
	}
	return false
}

func identityIDs(ident Identity) map[string]bool {
	ids := map[string]bool{}
	for _, v := range []string{ident.UserID, ident.EffectiveUserID, ident.ActorID()} {
		if v != "" {
			ids[v] = true
		}
	}
	return ids
}

func (s *RequirementService) listStates(ctx context.Context, rec RequirementRecord, cache map[string]*TemplateRecord) (*StateDef, bool) {
	tpl, ok := cache[rec.TemplateID]
	if !ok {
		loaded, err := s.Templates.GetByID(ctx, rec.TemplateID)
		if err != nil {
			cache[rec.TemplateID] = nil
			return nil, false
		}
		tpl = &loaded
		cache[rec.TemplateID] = tpl
	}
	if tpl == nil {
		return nil, false
	}
	cfg := tpl.TemplateConfig()
	cfg.Normalize()
	st := findStateDef(cfg, rec.State)
	if st == nil {
		return nil, false
	}
	return st, true
}

func (s *RequirementService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	view := strings.TrimSpace(q.Get("view"))
	if view == "" {
		view = RequirementViewAll
	}
	switch view {
	case RequirementViewAll, RequirementViewParticipating, RequirementViewCreated, RequirementViewPending, RequirementViewStale:
	default:
		WriteError(w, r, ErrInvalidField("view", "view must be all, participating, created, pending or stale"))
		return
	}
	filter := RequirementFilter{}
	if raw := strings.TrimSpace(q.Get("type")); raw != "" {
		if !configSlugRe.MatchString(raw) {
			WriteError(w, r, ErrInvalidField("type", "type must match ^[a-z][a-z0-9_-]{0,63}$"))
			return
		}
		filter.Type = raw
	}
	if raw := strings.TrimSpace(q.Get("state")); raw != "" {
		if !configSlugRe.MatchString(raw) {
			WriteError(w, r, ErrInvalidField("state", "state must match ^[a-z][a-z0-9_-]{0,63}$"))
			return
		}
		filter.State = raw
	}
	if raw := strings.TrimSpace(q.Get("owner")); raw != "" {
		if !ValidUUID(raw) || strings.ToLower(raw) != raw {
			WriteError(w, r, ErrInvalidField("owner", "owner must be a canonical UUID"))
			return
		}
		filter.Owner = raw
	}
	if raw := strings.TrimSpace(q.Get("priority")); raw != "" {
		if len(raw) > 4000 {
			WriteError(w, r, ErrInvalidField("priority", "priority filter is too long"))
			return
		}
		filter.Priority = raw
	}
	if raw := strings.TrimSpace(q.Get("handover_pending")); raw != "" {
		switch raw {
		case "true":
			v := true
			filter.HandoverPending = &v
		case "false":
			v := false
			filter.HandoverPending = &v
		default:
			WriteError(w, r, ErrInvalidField("handover_pending", "handover_pending must be true or false"))
			return
		}
	}
	qText, _, qErr := ParseQ(r)
	if qErr != nil {
		WriteError(w, r, qErr)
		return
	}
	filter.Q = qText
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Requirements.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	ids := identityIDs(ident)
	today := s.now().UTC().Format("2006-01-02")
	tplCache := map[string]*TemplateRecord{}
	type listItem struct {
		key  string
		view RequirementView
	}
	items := make([]listItem, 0, len(records))
	for _, rec := range records {
		st, stateOK := s.listStates(r.Context(), rec, tplCache)
		if !stateOK || st == nil {
			// A missing template or state definition makes field visibility
			// unknowable; omit the row instead of exposing hidden fields.
			continue
		}
		terminal := st.Terminal
		visible := true
		switch view {
		case RequirementViewParticipating:
			visible = ids[rec.Owner] || ids[rec.CreatedBy]
			if !visible && len(rec.Roles) > 0 {
				for _, role := range rec.Roles {
					for _, user := range role.Users {
						if ids[user] {
							visible = true
							break
						}
					}
					if visible {
						break
					}
				}
			}
			if !visible {
				notes, noteErr := s.Notes.ListByRequirement(r.Context(), scope.TenantID, rec.ID, true)
				if noteErr == nil {
					for _, note := range notes {
						if ids[note.CreatedBy] || ids[note.UpdatedBy] {
							visible = true
							break
						}
					}
				}
			}
			if !visible {
				reviews, reviewErr := s.Reviews.ListByRequirement(r.Context(), scope.TenantID, rec.ID)
				if reviewErr == nil {
					for _, review := range reviews {
						if ids[review.ReviewerID] || ids[review.CreatedBy] {
							visible = true
							break
						}
					}
				}
			}
		case RequirementViewCreated:
			visible = ids[rec.CreatedBy]
		case RequirementViewPending:
			if terminal || rec.Archived() {
				visible = false
			} else if rec.Owner != "" {
				visible = ids[rec.Owner]
			} else {
				visible = ids[rec.CreatedBy]
			}
		case RequirementViewStale:
			if terminal || rec.Archived() {
				visible = false
			} else {
				expected, _ := rec.Values["expected_at"].(string)
				visible = expected != "" && expected < today
			}
		}
		if !visible {
			continue
		}
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermRequirementRead, rec.Scope, requirementResourceMeta(rec)); authErr != nil {
				continue
			}
		}
		key := rec.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
		items = append(items, listItem{key: key, view: rec.View(st)})
	}
	// Records arrive ordered by updated_at DESC, id DESC.
	start := 0
	for start < len(items) && page.AfterKey != "" {
		it := items[start]
		if it.key > page.AfterKey || (it.key == page.AfterKey && it.view.ID >= page.AfterID) {
			start++
			continue
		}
		break
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(items) {
		nextCursor = EncodeCursor(r, items[end-1].key, items[end-1].view.ID)
	} else {
		end = len(items)
	}
	views := make([]RequirementView, 0, end-start)
	for _, it := range items[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}
