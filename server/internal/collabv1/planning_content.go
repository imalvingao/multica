package collabv1

import (
	"context"

	"github.com/google/uuid"
)

// ReleaseContentInfo is the authoritative snapshot of a release content
// reference supplied by the owning domain reader. Scope, state and rev are
// used for tenant/scope containment checks and caller readability
// authorization; ReadPermission must be a read permission key from the
// permission catalog (baseline.read, change.read, story.read, or the
// equivalent permission for a fix reference).
type ReleaseContentInfo struct {
	Kind           string
	ID             uuid.UUID
	Scope          Scope
	State          string
	Rev            int64
	ReadPermission Permission
}

// ReleaseContentReader resolves release content references whose owning
// domain lives outside the planning slice. Implementations must look up
// references globally and return 404 NOT_FOUND when the target does not
// exist. A nil reader fails closed for writes that reference that domain.
type ReleaseContentReader interface {
	LoadReleaseContent(ctx context.Context, kind string, id uuid.UUID) (ReleaseContentInfo, *Error)
}

// ReleaseContentTxReader is optionally implemented by a ReleaseContentReader
// that can lock and re-read references through the active planning transaction.
// Implementations must acquire a row lock (for example SELECT ... FOR SHARE)
// in the supplied transaction until commit.
type ReleaseContentTxReader interface {
	LoadReleaseContentTx(ctx context.Context, q RequirementQueryer, kind string, id uuid.UUID) (ReleaseContentInfo, *Error)
}

func releaseContentMeta(info ReleaseContentInfo) *ResourceMeta {
	return &ResourceMeta{
		ID:             info.ID.String(),
		Kind:           info.Kind,
		Subtype:        info.Kind,
		Scope:          info.Scope,
		State:          info.State,
		Rev:            info.Rev,
		AllowedActions: []string{},
	}
}

func validReleaseContentPermission(perm Permission) bool {
	if perm == "" {
		return false
	}
	spec, ok := LookupPermission(perm)
	return ok && spec.Operation == "read"
}

// validateReleaseContentInfo verifies the reader response shape before any
// scope or permission check trusts it.
func validateReleaseContentInfo(kind string, id uuid.UUID, info ReleaseContentInfo) (ReleaseContentInfo, *Error) {
	if info.Kind != "" && info.Kind != kind {
		return ReleaseContentInfo{}, ErrInternal()
	}
	info.Kind = kind
	if info.ID != uuid.Nil && info.ID != id {
		return ReleaseContentInfo{}, ErrInternal()
	}
	info.ID = id
	if info.Scope.Validate() != nil {
		return ReleaseContentInfo{}, ErrInternal()
	}
	if _, err := uuid.Parse(info.Scope.TenantID); err != nil {
		return ReleaseContentInfo{}, ErrInternal()
	}
	return info, nil
}

// validateReleaseContentPermission verifies the reader provided a read
// permission that can be evaluated for this reference kind.
func validateReleaseContentPermission(info ReleaseContentInfo) *Error {
	if !validReleaseContentPermission(info.ReadPermission) {
		return ErrInternal()
	}
	return nil
}

// scopeChangeImpact records the related edges revalidated inside a scope
// change transaction for audit output.
type scopeChangeImpact struct {
	Requirements int `json:"requirements"`
	Content      int `json:"content"`
	Parent       int `json:"parent"`
	Children     int `json:"children"`
}

func (i scopeChangeImpact) relatedCount() int {
	return i.Requirements + i.Content + i.Parent + i.Children
}

func (i scopeChangeImpact) auditExtras(oldScope, newScope Scope) map[string]any {
	return map[string]any{
		"old_scope":     oldScope.ScopeKey(),
		"new_scope":     newScope.ScopeKey(),
		"related_count": i.relatedCount(),
		"impact": map[string]any{
			"requirements": i.Requirements,
			"content":      i.Content,
			"parent":       i.Parent,
			"children":     i.Children,
		},
	}
}

func (s *PlanningService) loadReleaseContentTarget(ctx context.Context, ref ReleaseContent, tx PlanningTx) (ReleaseContentInfo, bool, *Error) {
	if ref.Kind == "iteration" {
		var (
			iter Iteration
			aerr *Error
		)
		if tx != nil {
			iter, aerr = tx.LockIterationForShare(ctx, ref.ID)
		} else {
			iter, aerr = s.store.GetIteration(ctx, ref.ID)
		}
		if aerr != nil {
			return ReleaseContentInfo{}, true, aerr
		}
		sharedScope, aerr := iterationSharedScope(iter)
		if aerr != nil {
			return ReleaseContentInfo{}, true, aerr
		}
		return ReleaseContentInfo{
			Kind:           "iteration",
			ID:             ref.ID,
			Scope:          contractScopeFromShared(sharedScope),
			State:          iter.State,
			Rev:            iter.Rev,
			ReadPermission: PermIterationRead,
		}, true, nil
	}
	if s.content == nil {
		return ReleaseContentInfo{}, false, nil
	}
	var (
		info ReleaseContentInfo
		aerr *Error
	)
	if tx != nil {
		if local, ok := tx.(planningTxLocalReads); ok && local.AllowsLocalReferenceReads() {
			info, aerr = s.content.LoadReleaseContent(ctx, ref.Kind, ref.ID)
		} else {
			txReader, ok := s.content.(ReleaseContentTxReader)
			if !ok {
				return ReleaseContentInfo{}, true, ErrInternal()
			}
			q, ok := tx.(RequirementQueryer)
			if !ok {
				return ReleaseContentInfo{}, true, ErrInternal()
			}
			info, aerr = txReader.LoadReleaseContentTx(ctx, q, ref.Kind, ref.ID)
		}
	} else {
		info, aerr = s.content.LoadReleaseContent(ctx, ref.Kind, ref.ID)
	}
	if aerr != nil {
		return ReleaseContentInfo{}, true, aerr
	}
	info, aerr = validateReleaseContentInfo(ref.Kind, ref.ID, info)
	if aerr != nil {
		return ReleaseContentInfo{}, true, aerr
	}
	if aerr := validateReleaseContentPermission(info); aerr != nil {
		return ReleaseContentInfo{}, true, aerr
	}
	return info, true, nil
}

// releaseContentAuditContext carries the operation permission and primary
// target for association denial audits on write paths. Nil disables auditing
// for read-side filtering, which returns a filtered response rather than a
// rejection.
type releaseContentAuditContext struct {
	perm   Permission
	target *ResourceMeta
}

// resolveReleaseContentRef validates tenant, scope containment and optionally
// caller readability for one release content reference. strictReader makes a
// missing external reader an internal error for writes; read filtering treats
// unverifiable references as hidden. Write paths pass audit context so
// association rejections emit a desensitized denial audit.
func (s *PlanningService) resolveReleaseContentRef(ctx context.Context, id Identity, relTenant uuid.UUID, relScope Scope, ref ReleaseContent, tx PlanningTx, requireRead, strictReader bool, audit *releaseContentAuditContext) (ReleaseContentInfo, bool, *Error) {
	info, available, aerr := s.loadReleaseContentTarget(ctx, ref, tx)
	if aerr != nil {
		return ReleaseContentInfo{}, available, aerr
	}
	if !available {
		if strictReader {
			if audit != nil {
				err := ErrInternal()
				auditAssociationDenied(ctx, s.authz, nil, id, audit.perm, relScope, Scope{}, audit.target, err, map[string]any{"relation": "content"})
				return ReleaseContentInfo{}, false, err
			}
			return ReleaseContentInfo{}, false, ErrInternal()
		}
		return ReleaseContentInfo{}, false, nil
	}
	if info.Scope.TenantID != relTenant.String() {
		assocErr := ErrNotFound()
		if audit != nil {
			auditAssociationDenied(ctx, s.authz, nil, id, audit.perm, relScope, info.Scope, audit.target, assocErr, map[string]any{"relation": "content"})
		}
		return ReleaseContentInfo{}, true, assocErr
	}
	if aerr := ValidateAssociationScopes(relScope, info.Scope); aerr != nil {
		if audit != nil {
			auditAssociationDenied(ctx, s.authz, nil, id, audit.perm, relScope, info.Scope, audit.target, aerr, map[string]any{"relation": "content"})
		}
		return ReleaseContentInfo{}, true, aerr
	}
	if requireRead && s.authz != nil {
		if _, aerr := s.authz.AuthorizeObject(ctx, id, info.ReadPermission, info.Scope, releaseContentMeta(info)); aerr != nil {
			return ReleaseContentInfo{}, true, aerr
		}
	}
	return info, true, nil
}

// validateReleaseContentRefsTx rechecks every new/replacement release content
// reference inside the write transaction for tenant, scope containment and
// readability.
func (s *PlanningService) validateReleaseContentRefsTx(ctx context.Context, id Identity, relTenant uuid.UUID, relScope Scope, content []ReleaseContent, tx PlanningTx, perm Permission, target *ResourceMeta) ([]Scope, *Error) {
	scopes := make([]Scope, 0, len(content))
	audit := &releaseContentAuditContext{perm: perm, target: target}
	for _, ref := range content {
		info, _, aerr := s.resolveReleaseContentRef(ctx, id, relTenant, relScope, ref, tx, true, true, audit)
		if aerr != nil {
			return nil, aerr
		}
		scopes = append(scopes, info.Scope)
	}
	return scopes, nil
}

// validateReleaseContentCoverageTx resolves every stored or replacement content
// reference inside the transaction for tenant and scope containment; it is
// used for scope-change edge coverage and impact recording.
func (s *PlanningService) validateReleaseContentCoverageTx(ctx context.Context, id Identity, relTenant uuid.UUID, newScope Scope, content []ReleaseContent, tx PlanningTx, perm Permission, target *ResourceMeta) ([]Scope, *Error) {
	scopes := make([]Scope, 0, len(content))
	audit := &releaseContentAuditContext{perm: perm, target: target}
	for _, ref := range content {
		info, _, aerr := s.resolveReleaseContentRef(ctx, id, relTenant, newScope, ref, tx, false, true, audit)
		if aerr != nil {
			return nil, aerr
		}
		scopes = append(scopes, info.Scope)
	}
	return scopes, nil
}

// ensureExistingReleaseContentReadable blocks replacement of the content array
// when the stored set is not fully readable by the caller, preventing
// accidental deletion of hidden references.
func (s *PlanningService) ensureExistingReleaseContentReadable(ctx context.Context, id Identity, relTenant uuid.UUID, oldScope Scope, content []ReleaseContent, tx PlanningTx, perm Permission, target *ResourceMeta) *Error {
	audit := &releaseContentAuditContext{perm: perm, target: target}
	for _, ref := range content {
		_, _, aerr := s.resolveReleaseContentRef(ctx, id, relTenant, oldScope, ref, tx, true, true, audit)
		if aerr == nil {
			continue
		}
		if aerr.Code == CodeInternal {
			return aerr
		}
		return ErrDenied("existing release content references are not fully readable")
	}
	return nil
}

// filterReadableReleaseContent drops references the caller cannot read or
// that no longer satisfy tenant/scope checks. Read filtering is not an
// association rejection and writes no denial audit.
func (s *PlanningService) filterReadableReleaseContent(ctx context.Context, id Identity, relTenant uuid.UUID, relScope Scope, content []ReleaseContent) ([]ReleaseContent, *Error) {
	out := make([]ReleaseContent, 0, len(content))
	for _, ref := range content {
		_, available, aerr := s.resolveReleaseContentRef(ctx, id, relTenant, relScope, ref, nil, true, false, nil)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return nil, aerr
			}
			continue
		}
		if !available {
			continue
		}
		out = append(out, ref)
	}
	return out, nil
}

func (s *PlanningService) canReadReleaseParent(ctx context.Context, id Identity, parent Release) bool {
	if s.authz == nil {
		return true
	}
	sharedScope, aerr := releaseSharedScope(parent)
	if aerr != nil {
		return false
	}
	meta, aerr := releaseMetaFor(parent)
	if aerr != nil {
		return false
	}
	_, aerr = s.authz.AuthorizeObject(ctx, id, PermReleaseRead, contractScopeFromShared(sharedScope), meta)
	return aerr == nil
}

// viewReleaseFor renders a release with parent and content references filtered
// by tenant/scope validity and caller readability. All release read and write
// responses use this view.
func (s *PlanningService) viewReleaseFor(ctx context.Context, id Identity, rel Release) (ReleaseView, *Error) {
	filtered := cloneRelease(rel)
	if rel.ParentID != nil {
		parent, aerr := s.store.GetRelease(ctx, *rel.ParentID)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return ReleaseView{}, aerr
			}
			filtered.ParentID = nil
		} else if parent.TenantID != rel.TenantID || !s.canReadReleaseParent(ctx, id, parent) {
			filtered.ParentID = nil
		}
	}
	relShared, aerr := releaseSharedScope(rel)
	if aerr != nil {
		return ReleaseView{}, ErrInternal()
	}
	content, aerr := s.filterReadableReleaseContent(ctx, id, rel.TenantID, contractScopeFromShared(relShared), rel.Content)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	filtered.Content = content
	return releaseView(filtered), nil
}
