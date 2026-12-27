package collabv1

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PolicyListQuery holds optional list filters for explicit authorization
// policies.
type PolicyListQuery struct {
	Action      string
	SubjectKind string
	SubjectID   string
}

// PolicyService implements tenant-scoped authorization policy administration.
type PolicyService struct {
	authz *Authorizer
	store PolicyAdminStore
	now   func() time.Time
}

// NewPolicyService builds a PolicyService. A nil store defaults to an empty
// in-memory store.
func NewPolicyService(authz *Authorizer, store PolicyAdminStore, now func() time.Time) *PolicyService {
	if store == nil {
		store = NewMemoryPolicyStore()
	}
	if now == nil {
		now = time.Now
	}
	return &PolicyService{authz: authz, store: store, now: now}
}

func (s *PolicyService) nowTime() time.Time { return s.now().UTC() }

func actorUUIDFromIdentity(id Identity) (uuid.UUID, *Error) {
	raw := id.ActorID()
	if raw == "" {
		return uuid.Nil, ErrInternal()
	}
	actor, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, ErrInternal()
	}
	return actor, nil
}

func normalizePolicyAction(raw string) (string, *Error) {
	action := strings.ToLower(strings.TrimSpace(raw))
	if action == "" {
		return "", ErrInvalidField("action", "action is required")
	}
	if action == "*" {
		return action, nil
	}
	if _, ok := LookupPermission(Permission(action)); !ok {
		return "", ErrInvalidField("action", "action must be * or a known permission key")
	}
	return action, nil
}

func normalizePolicySubjectKind(raw string) (SubjectKind, *Error) {
	kind := SubjectKind(strings.ToLower(strings.TrimSpace(raw)))
	switch kind {
	case SubjectRole, SubjectUser, SubjectAgent, SubjectWorkspace:
		return kind, nil
	}
	return "", ErrInvalidField("subject_kind", "subject_kind must be role, user, agent or workspace")
}

func validPolicyRole(role string) bool {
	switch role {
	case "scope_admin", "tenant_admin", "workspace_admin", "project_lead", "agent",
		"owner", "admin", "member", "guest", "tenant_member":
		return true
	}
	return false
}

func normalizePolicySubjectID(kind SubjectKind, raw string) (string, *Error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 200 {
		return "", ErrInvalidField("subject_id", "subject_id must be 1-200 characters")
	}
	switch kind {
	case SubjectRole:
		value = strings.ToLower(value)
		if !validPolicyRole(value) {
			return "", ErrInvalidField("subject_id", "role subject_id is not a known role")
		}
		return value, nil
	case SubjectUser, SubjectAgent, SubjectWorkspace:
		parsed, err := uuid.Parse(value)
		if err != nil {
			return "", ErrInvalidField("subject_id", "subject_id must be a UUID for this subject_kind")
		}
		return parsed.String(), nil
	}
	return "", ErrInvalidField("subject_kind", "subject_kind must be role, user, agent or workspace")
}

func normalizePolicyEffect(raw string) (Effect, *Error) {
	effect := Effect(strings.ToLower(strings.TrimSpace(raw)))
	switch effect {
	case EffectAllow, EffectDeny:
		return effect, nil
	}
	return "", ErrInvalidField("effect", "effect must be allow or deny")
}

func (s *PolicyService) loadPolicyForCaller(ctx context.Context, id Identity, scope Scope, policyID string) (Policy, *Error) {
	policy, aerr := s.store.GetPolicy(ctx, policyID)
	if aerr != nil {
		return Policy{}, aerr
	}
	if policy.TenantID == "" || policy.TenantID != scope.TenantID {
		return Policy{}, ErrNotFound()
	}
	if id.TenantID != "" && policy.TenantID != id.TenantID {
		return Policy{}, ErrNotFound()
	}
	return policy, nil
}

// ListPolicies lists explicit policies in the exact requested scope.
func (s *PolicyService) ListPolicies(ctx context.Context, id Identity, scope Scope, query PolicyListQuery, page Page) ([]PolicyView, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	if aerr := scope.Validate(); aerr != nil {
		return nil, "", aerr
	}
	if id.TenantID != "" && id.TenantID != scope.TenantID {
		return nil, "", ErrDenied("tenant mismatch")
	}
	filter := PolicyFilter{
		TenantID:    scope.TenantID,
		Scope:       scope,
		Action:      strings.ToLower(strings.TrimSpace(query.Action)),
		SubjectKind: strings.ToLower(strings.TrimSpace(query.SubjectKind)),
		SubjectID:   strings.TrimSpace(query.SubjectID),
		AfterID:     page.AfterID,
		Limit:       effectiveLimit(page.Limit) + 1,
	}
	if filter.Action != "" {
		if filter.Action != "*" {
			if _, ok := LookupPermission(Permission(filter.Action)); !ok {
				return nil, "", ErrInvalidField("action", "action must be * or a known permission key")
			}
		}
	}
	if filter.SubjectKind != "" {
		kind, aerr := normalizePolicySubjectKind(filter.SubjectKind)
		if aerr != nil {
			return nil, "", aerr
		}
		filter.SubjectKind = string(kind)
	}
	rows, aerr := s.store.ListPolicies(ctx, filter)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	views := make([]PolicyView, 0, len(rows))
	for _, p := range rows {
		views = append(views, policyView(p))
	}
	return views, next, nil
}

// CreatePolicy validates and persists a new allow/deny policy.
func (s *PolicyService) CreatePolicy(ctx context.Context, id Identity, scope Scope, req PolicyCreateRequest) (PolicyView, *Error) {
	if aerr := scope.Validate(); aerr != nil {
		return PolicyView{}, aerr
	}
	if id.TenantID != "" && id.TenantID != scope.TenantID {
		return PolicyView{}, ErrDenied("tenant mismatch")
	}
	actionRaw, aerr := requiredRawString(req.Action, "action")
	if aerr != nil {
		return PolicyView{}, aerr
	}
	action, aerr := normalizePolicyAction(actionRaw)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	kindRaw, aerr := requiredRawString(req.SubjectKind, "subject_kind")
	if aerr != nil {
		return PolicyView{}, aerr
	}
	kind, aerr := normalizePolicySubjectKind(kindRaw)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	subjectRaw, aerr := requiredRawString(req.SubjectID, "subject_id")
	if aerr != nil {
		return PolicyView{}, aerr
	}
	subjectID, aerr := normalizePolicySubjectID(kind, subjectRaw)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	effectRaw, aerr := requiredRawString(req.Effect, "effect")
	if aerr != nil {
		return PolicyView{}, aerr
	}
	effect, aerr := normalizePolicyEffect(effectRaw)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	now := s.nowTime()
	policy := Policy{
		ID:          uuid.NewString(),
		TenantID:    scope.TenantID,
		Scope:       scope,
		Action:      Permission(action),
		SubjectKind: kind,
		SubjectID:   subjectID,
		Effect:      effect,
		Rev:         1,
		CreatedBy:   actor.String(),
		UpdatedBy:   actor.String(),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	saved, aerr := s.store.CreatePolicy(ctx, policy, nil)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	if s.authz != nil {
		s.authz.AuditSuccess(ctx, id, PermPolicyManage, &ResourceMeta{
			ID:             saved.ID,
			Kind:           "policy",
			Subtype:        "policy",
			Scope:          saved.Scope,
			Rev:            saved.Rev,
			AllowedActions: []string{},
		}, map[string]any{
			"action":        "created",
			"policy_action": string(saved.Action),
			"subject_kind":  string(saved.SubjectKind),
			"effect":        string(saved.Effect),
		})
	}
	return policyView(saved), nil
}

// UpdatePolicy replaces editable fields of an existing policy.
func (s *PolicyService) UpdatePolicy(ctx context.Context, id Identity, scope Scope, policyID string, req PolicyPatchRequest, expectedRev int64) (PolicyView, *Error) {
	existing, aerr := s.loadPolicyForCaller(ctx, id, scope, policyID)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	present := rawPresent(req.Scope) || rawPresent(req.Action) || rawPresent(req.SubjectKind) || rawPresent(req.SubjectID) || rawPresent(req.Effect)
	if !present {
		return PolicyView{}, ErrInvalidField("", "at least one editable field is required")
	}
	updated := existing
	oldScope := existing.Scope
	if rawPresent(req.Scope) {
		newScope, aerr := optionalRawScope(req.Scope, "scope")
		if aerr != nil {
			return PolicyView{}, aerr
		}
		if newScope.TenantID != existing.TenantID {
			return PolicyView{}, ErrNotFound()
		}
		if id.TenantID != "" && newScope.TenantID != id.TenantID {
			return PolicyView{}, ErrNotFound()
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermPolicyManage, *newScope); aerr != nil {
				return PolicyView{}, aerr
			}
		}
		if !ScopeCovers(*newScope, oldScope) {
			if s.authz != nil {
				s.authz.audit(ctx, id, PermPolicyManage, oldScope, &ResourceMeta{
					ID:             existing.ID,
					Kind:           "policy",
					Subtype:        "policy",
					Scope:          existing.Scope,
					State:          "active",
					Rev:            existing.Rev,
					AllowedActions: policyNoActions,
				}, "denied", CodeScopeMismatch, map[string]any{
					"field":     "scope",
					"old_scope": oldScope.ScopeKey(),
					"new_scope": newScope.ScopeKey(),
				})
			}
			return PolicyView{}, ErrScopeMismatch("new scope must cover the stored policy scope")
		}
		updated.Scope = *newScope
	}
	if rawPresent(req.Action) {
		rawValue, aerr := optionalRawString(req.Action, "action")
		if aerr != nil {
			return PolicyView{}, aerr
		}
		action, aerr := normalizePolicyAction(*rawValue)
		if aerr != nil {
			return PolicyView{}, aerr
		}
		updated.Action = Permission(action)
	}
	if rawPresent(req.SubjectKind) {
		rawValue, aerr := optionalRawString(req.SubjectKind, "subject_kind")
		if aerr != nil {
			return PolicyView{}, aerr
		}
		kind, aerr := normalizePolicySubjectKind(*rawValue)
		if aerr != nil {
			return PolicyView{}, aerr
		}
		updated.SubjectKind = kind
	}
	if rawPresent(req.SubjectID) {
		rawValue, aerr := optionalRawString(req.SubjectID, "subject_id")
		if aerr != nil {
			return PolicyView{}, aerr
		}
		updated.SubjectID = *rawValue
	}
	if rawPresent(req.SubjectKind) || rawPresent(req.SubjectID) {
		subjectID, aerr := normalizePolicySubjectID(updated.SubjectKind, updated.SubjectID)
		if aerr != nil {
			return PolicyView{}, aerr
		}
		updated.SubjectID = subjectID
	}
	if rawPresent(req.Effect) {
		rawValue, aerr := optionalRawString(req.Effect, "effect")
		if aerr != nil {
			return PolicyView{}, aerr
		}
		effect, aerr := normalizePolicyEffect(*rawValue)
		if aerr != nil {
			return PolicyView{}, aerr
		}
		updated.Effect = effect
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	updated.TenantID = existing.TenantID
	updated.UpdatedBy = actor.String()
	updated.UpdatedAt = s.nowTime()
	saved, aerr := s.store.UpdatePolicy(ctx, updated, expectedRev, nil)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	if s.authz != nil {
		extras := map[string]any{
			"action":        "updated",
			"policy_action": string(saved.Action),
			"subject_kind":  string(saved.SubjectKind),
			"effect":        string(saved.Effect),
		}
		if !samePolicyScope(oldScope, saved.Scope) {
			extras["old_scope"] = oldScope.ScopeKey()
			extras["new_scope"] = saved.Scope.ScopeKey()
		}
		s.authz.AuditSuccess(ctx, id, PermPolicyManage, &ResourceMeta{
			ID:             saved.ID,
			Kind:           "policy",
			Subtype:        "policy",
			Scope:          saved.Scope,
			Rev:            saved.Rev,
			AllowedActions: []string{},
		}, extras)
	}
	return policyView(saved), nil
}

// DeletePolicy removes a policy after revision verification.
func (s *PolicyService) DeletePolicy(ctx context.Context, id Identity, scope Scope, policyID string, expectedRev int64) (PolicyView, *Error) {
	existing, aerr := s.loadPolicyForCaller(ctx, id, scope, policyID)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	deleted, aerr := s.store.DeletePolicy(ctx, existing.TenantID, existing.ID, expectedRev)
	if aerr != nil {
		return PolicyView{}, aerr
	}
	if s.authz != nil {
		s.authz.AuditSuccess(ctx, id, PermPolicyManage, &ResourceMeta{
			ID:             deleted.ID,
			Kind:           "policy",
			Subtype:        "policy",
			Scope:          deleted.Scope,
			Rev:            deleted.Rev,
			AllowedActions: []string{},
		}, map[string]any{
			"action":        "deleted",
			"policy_action": string(deleted.Action),
			"subject_kind":  string(deleted.SubjectKind),
			"effect":        string(deleted.Effect),
		})
	}
	return policyView(deleted), nil
}
