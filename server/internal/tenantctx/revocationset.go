package tenantctx

import (
	"context"
	"fmt"
)

// Scenario is one named revocation / spoofed-header case in the comparison
// set. It carries the facts fed to the unified port and the decision every
// rollout mode must produce.
type Scenario struct {
	ID           string
	Stage        string
	Description  string
	Token        TokenFacts
	Workspace    WorkspaceFacts
	ExpectLegacy Decision
	ExpectDual   Decision
	ExpectTenant Decision
}

// Expect returns the expected decision for mode.
func (s Scenario) Expect(mode Mode) Decision {
	switch mode {
	case ModeDual:
		return s.ExpectDual
	case ModeTenant:
		return s.ExpectTenant
	default:
		return s.ExpectLegacy
	}
}

// Mismatch reports a scenario whose actual decision differed from expectation.
type Mismatch struct {
	ScenarioID string
	Mode       Mode
	Want       Decision
	Got        Decision
}

func (m Mismatch) String() string {
	return fmt.Sprintf("%s/%s: want %+v, got %+v", m.ScenarioID, m.Mode, m.Want, m.Got)
}

const (
	stageToken     = "token"
	stageWorkspace = "workspace"
)

// RevocationSet returns the tenant revocation and forged-header comparison
// set. Every scenario states the expected outcome in legacy, dual and tenant
// mode: legacy keeps its pre-multi-tenant behavior, while dual and tenant
// reject forged tenant headers and revoked credentials.
func RevocationSet() []Scenario {
	forgedHeader := Deny(403, "forbidden", "tenant does not match workspace")
	tenantMismatch := Deny(401, "token_revoked", "task token is bound to a different tenant")
	tenantSuspended := Deny(403, "tenant_suspended", "tenant is suspended")
	tenantNotFound := Deny(404, "not_found", "workspace not found")
	memberNotFound := Deny(404, "", "workspace not found")
	tokenRevoked := Deny(401, "token_revoked", "token revoked")
	invalidToken := Deny(401, "", "invalid token")
	lookupUnavailable := Deny(503, "", "task token lookup unavailable")
	canceledRequest := Deny(499, "", "")

	activeWorkspace := func() WorkspaceFacts {
		return WorkspaceFacts{
			MemberFound:        true,
			TenantContextFound: true,
			WorkspaceTenantID:  "tenant-a",
			TenantHint:         "",
			ActorSource:        "member",
			TenantStatus:       "active",
			MemberRole:         "member",
			MembershipStatus:   "active",
		}
	}

	return []Scenario{
		// Task-token auth stage.
		{
			ID: "token_active", Stage: stageToken,
			Description:  "active task token at the current epoch",
			Token:        TokenFacts{State: TokenActive, TokenEpoch: 1, CurrentEpoch: 1, EpochFound: true},
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "token_revoked", Stage: stageToken,
			Description:  "explicitly revoked task token is rejected in every mode",
			Token:        TokenFacts{State: TokenActive, Revoked: true, TokenEpoch: 1, CurrentEpoch: 1, EpochFound: true},
			ExpectLegacy: tokenRevoked, ExpectDual: tokenRevoked, ExpectTenant: tokenRevoked,
		},
		{
			ID: "token_expired", Stage: stageToken,
			Description:  "expired task token yields no row and is rejected in every mode",
			Token:        TokenFacts{State: TokenNotFound},
			ExpectLegacy: invalidToken, ExpectDual: invalidToken, ExpectTenant: invalidToken,
		},
		{
			ID: "token_epoch_bumped", Stage: stageToken,
			Description:  "user authorization epoch bumped after token minting",
			Token:        TokenFacts{State: TokenActive, TokenEpoch: 1, CurrentEpoch: 2, EpochFound: true},
			ExpectLegacy: Allow, ExpectDual: tokenRevoked, ExpectTenant: tokenRevoked,
		},
		{
			ID: "token_epoch_lookup_error", Stage: stageToken,
			Description:  "epoch lookup failure fails closed in dual and tenant mode",
			Token:        TokenFacts{State: TokenActive, TokenEpoch: 1, EpochLookupErr: true},
			ExpectLegacy: Allow, ExpectDual: tokenRevoked, ExpectTenant: tokenRevoked,
		},
		{
			ID: "token_epoch_default_missing_row", Stage: stageToken,
			Description:  "missing epoch row means the default epoch and a default-epoch token is accepted",
			Token:        TokenFacts{State: TokenActive, TokenEpoch: 1, EpochFound: false},
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "token_epoch_default_missing_row_nondefault", Stage: stageToken,
			Description:  "missing epoch row means the default epoch and a non-default-epoch token is rejected",
			Token:        TokenFacts{State: TokenActive, TokenEpoch: 0, EpochFound: false},
			ExpectLegacy: Allow, ExpectDual: tokenRevoked, ExpectTenant: tokenRevoked,
		},
		{
			ID: "token_lookup_unavailable", Stage: stageToken,
			Description:  "task token store failure is reported as unavailable in every mode",
			Token:        TokenFacts{State: TokenLookupUnavailable},
			ExpectLegacy: lookupUnavailable, ExpectDual: lookupUnavailable, ExpectTenant: lookupUnavailable,
		},
		{
			ID: "token_request_canceled", Stage: stageToken,
			Description:  "canceled task token request is reported as client closed request in every mode",
			Token:        TokenFacts{State: TokenRequestCanceled},
			ExpectLegacy: canceledRequest, ExpectDual: canceledRequest, ExpectTenant: canceledRequest,
		},

		// Workspace membership and tenant-context stage.
		{
			ID: "workspace_member_removed", Stage: stageWorkspace,
			Description: "removed workspace member is rejected in every mode",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.MemberFound = false
				return f
			}(),
			ExpectLegacy: memberNotFound, ExpectDual: memberNotFound, ExpectTenant: memberNotFound,
		},
		{
			ID: "workspace_tenant_context_missing", Stage: stageWorkspace,
			Description: "workspace tenant lookup failure is hidden as not found",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantContextFound = false
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "request_tenant_header_mismatch", Stage: stageWorkspace,
			Description: "client X-Tenant-ID naming another tenant is rejected",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantHint = "tenant-b"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: forgedHeader, ExpectTenant: forgedHeader,
		},
		{
			ID: "request_tenant_header_match", Stage: stageWorkspace,
			Description: "client X-Tenant-ID naming the workspace tenant is accepted",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantHint = "tenant-a"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "task_token_tenant_mismatch", Stage: stageWorkspace,
			Description: "task token stamped for another tenant is rejected as revoked",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.ActorSource = "task_token"
				f.TaskTenantBinding = "tenant-b"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantMismatch, ExpectTenant: tenantMismatch,
		},
		{
			ID: "task_token_tenant_match", Stage: stageWorkspace,
			Description: "task token stamped for the workspace tenant is accepted",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.ActorSource = "task_token"
				f.TaskTenantBinding = "tenant-a"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "tenant_membership_removed_human", Stage: stageWorkspace,
			Description: "human whose tenant membership was removed loses workspace access",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.MembershipStatus = "removed"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "tenant_membership_left_human", Stage: stageWorkspace,
			Description: "human who left the tenant loses workspace access",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.MembershipStatus = "left"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "tenant_membership_removed_task_token", Stage: stageWorkspace,
			Description: "task token does not consult tenant membership; revocation uses epoch and workspace/tenant binding",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.ActorSource = "task_token"
				f.TaskTenantBinding = "tenant-a"
				f.MembershipStatus = "removed"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "tenant_restricted_guest_non_guest_role", Stage: stageWorkspace,
			Description: "restricted guest tenant membership with a non-guest workspace role is rejected",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.MembershipStatus = "restricted"
				f.RestrictedGuest = true
				f.MemberRole = "member"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "tenant_restricted_guest_guest_role", Stage: stageWorkspace,
			Description: "restricted guest tenant membership with a guest workspace role keeps guest access",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.MembershipStatus = "restricted"
				f.RestrictedGuest = true
				f.MemberRole = "guest"
				f.ActorSource = "task_token"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
		{
			ID: "tenant_suspended", Stage: stageWorkspace,
			Description: "suspended tenant blocks workspace access",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantStatus = "suspended"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantSuspended, ExpectTenant: tenantSuspended,
		},
		{
			ID: "tenant_pending_review", Stage: stageWorkspace,
			Description: "non-active tenant state is hidden as not found",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantStatus = "pending_review"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "tenant_status_unknown", Stage: stageWorkspace,
			Description: "unrecognized tenant state is hidden as not found",
			Workspace: func() WorkspaceFacts {
				f := activeWorkspace()
				f.TenantStatus = "archived"
				return f
			}(),
			ExpectLegacy: Allow, ExpectDual: tenantNotFound, ExpectTenant: tenantNotFound,
		},
		{
			ID: "workspace_active_member", Stage: stageWorkspace,
			Description:  "active workspace member in an active tenant is accepted",
			Workspace:    activeWorkspace(),
			ExpectLegacy: Allow, ExpectDual: Allow, ExpectTenant: Allow,
		},
	}
}

// CheckRevocationSet runs every scenario in every mode against port and
// returns mismatches. An empty result means the port matches the comparison
// set.
func CheckRevocationSet(ctx context.Context, port ScopePort) []Mismatch {
	var mismatches []Mismatch
	modes := []Mode{ModeLegacy, ModeDual, ModeTenant}
	for _, sc := range RevocationSet() {
		for _, mode := range modes {
			var got Decision
			if sc.Stage == stageToken {
				got = port.AuthorizeToken(ctx, mode, sc.Token)
			} else {
				got = port.AuthorizeWorkspace(ctx, mode, sc.Workspace)
			}
			want := sc.Expect(mode)
			if got != want {
				mismatches = append(mismatches, Mismatch{ScenarioID: sc.ID, Mode: mode, Want: want, Got: got})
			}
		}
	}
	return mismatches
}
