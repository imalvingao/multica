package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/multica-ai/multica/server/internal/authz"
)

// humanCandidateIdentity builds the human principal used to evaluate a
// resolved person against the RBAC policies and scope membership. The
// candidate is always evaluated as a human user; agent identities are never
// resolved as role assignees.
func humanCandidateIdentity(tenantID, userID string) Identity {
	return Identity{
		TenantID:        tenantID,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
	}
}

// ActiveTenantMember reports whether userID is an active human member of the
// tenant. Organization membership rows may only reference such users.
func (a *Authorizer) ActiveTenantMember(ctx context.Context, tenantID, userID string) (bool, *Error) {
	if a == nil || a.Directory == nil || tenantID == "" || userID == "" {
		return false, nil
	}
	scope := Scope{Kind: ScopeKindTenant, TenantID: tenantID}
	access, aerr := a.Directory.LoadAccess(ctx, humanCandidateIdentity(tenantID, userID), scope)
	if aerr != nil {
		if aerr.Code == CodeInternal {
			return false, aerr
		}
		return false, nil
	}
	t := access.Tenant
	ok := t.TenantID == tenantID &&
		t.Role != "" &&
		t.Status == authz.TenantActive &&
		t.MembershipStatus == authz.MembershipActive
	return ok, nil
}

// CandidateAllowed evaluates a resolved person against the same scope access
// and deny-wins policy evaluation as the caller. Organization membership never
// grants access: the candidate must independently hold the scope membership
// and the permission.
func (a *Authorizer) CandidateAllowed(ctx context.Context, tenantID, userID string, perm Permission, scope Scope) (bool, *Error) {
	if a == nil || a.Directory == nil || tenantID == "" || userID == "" {
		return false, nil
	}
	if scope.TenantID != tenantID {
		return false, nil
	}
	candidate := humanCandidateIdentity(tenantID, userID)
	access, aerr := a.Directory.LoadAccess(ctx, candidate, scope)
	if aerr != nil {
		if aerr.Code == CodeInternal {
			return false, aerr
		}
		return false, nil
	}
	if err := a.checkAccess(candidate, scope, access, false); err != nil {
		if err.Code == CodeInternal {
			return false, err
		}
		return false, nil
	}
	allowed, aerr := a.allowed(ctx, candidate, access, scope, perm)
	if aerr != nil {
		return false, aerr
	}
	return allowed, nil
}

// PolicySnapshot describes the tenant policy set observed while a decision
// was made. Rev is only a watermark (the highest policy row revision, 0 when
// no rows exist); it is not a replayable snapshot. Fingerprint deterministically
// covers every policy row in the tenant set and Versions lists the individual
// row revisions, so audit records can identify the exact policy inputs even
// when revisions are sparse or non-monotonic.
type PolicySnapshot struct {
	Rev         int64   `json:"rev"`
	Count       int     `json:"count"`
	Versions    []int64 `json:"versions"`
	Fingerprint string  `json:"fingerprint"`
}

// PolicySnapshot reads and fingerprints the tenant policy set. A store failure
// is returned as an internal error; there is no fallback.
func (a *Authorizer) PolicySnapshot(ctx context.Context, tenantID string) (PolicySnapshot, *Error) {
	if a == nil || a.Policies == nil {
		return PolicySnapshot{Versions: []int64{}, Fingerprint: emptyPolicyFingerprint}, nil
	}
	policies, err := a.Policies.ListByTenant(ctx, tenantID)
	if err != nil {
		return PolicySnapshot{}, ErrInternal()
	}
	rows := make([]Policy, len(policies))
	copy(rows, policies)
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ID != rows[j].ID {
			return rows[i].ID < rows[j].ID
		}
		if rows[i].Rev != rows[j].Rev {
			return rows[i].Rev < rows[j].Rev
		}
		return policySortKey(rows[i]) < policySortKey(rows[j])
	})
	snap := PolicySnapshot{Count: len(rows), Versions: make([]int64, 0, len(rows))}
	for _, p := range rows {
		if p.Rev > snap.Rev {
			snap.Rev = p.Rev
		}
		snap.Versions = append(snap.Versions, p.Rev)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return PolicySnapshot{}, ErrInternal()
	}
	sum := sha256.Sum256(raw)
	snap.Fingerprint = hex.EncodeToString(sum[:])
	return snap, nil
}

const emptyPolicyFingerprint = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"

func policySortKey(p Policy) string {
	scope := p.Scope
	return string(scope.Kind) + "|" + scope.TenantID + "|" + scope.WorkspaceID + "|" +
		scope.ProjectID + "|" + string(p.Action) + "|" +
		string(p.SubjectKind) + "|" + p.SubjectID + "|" + string(p.Effect) + "|" + p.TenantID
}

// PolicyRev returns the highest policy row revision for the tenant (0 when no
// rows exist). It is a watermark only; callers recording a decision must use
// PolicySnapshot to capture the actual policy versions and fingerprint.
func (a *Authorizer) PolicyRev(ctx context.Context, tenantID string) (int64, *Error) {
	snap, aerr := a.PolicySnapshot(ctx, tenantID)
	if aerr != nil {
		return 0, aerr
	}
	return snap.Rev, nil
}

// AuditResolution records the role resolution outcome, including exempt,
// blocked and denied outcomes, as a desensitized collab audit event.
func (a *Authorizer) AuditResolution(ctx context.Context, id Identity, scope Scope, reqID, result, reason string, extras map[string]any) {
	if a == nil {
		return
	}
	res := &ResourceMeta{ID: reqID, Kind: "requirement", Scope: scope, State: "resolve"}
	md := map[string]any{"phase": "resolve"}
	for k, v := range extras {
		md[k] = v
	}
	a.audit(ctx, id, PermBindingRead, scope, res, result, reason, md)
}

// AuditNominationUpdate records a successful nomination set replacement. The
// audit event is attributed to the requirement update permission and carries
// only user identifiers, counts and revision metadata.
func (a *Authorizer) AuditNominationUpdate(ctx context.Context, id Identity, scope Scope, reqID, role string, rev int64, userCount int, cleared bool, extras map[string]any) {
	if a == nil {
		return
	}
	res := &ResourceMeta{ID: reqID, Kind: "requirement", Scope: scope, State: "updated"}
	md := map[string]any{
		"phase":       "nomination_update",
		"role":        role,
		"rev":         rev,
		"users_count": userCount,
		"cleared":     cleared,
	}
	for k, v := range extras {
		md[k] = v
	}
	a.audit(ctx, id, PermRequirementUpdate, scope, res, "success", "nominations_replaced", md)
}
