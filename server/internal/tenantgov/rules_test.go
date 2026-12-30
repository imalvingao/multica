package tenantgov

import (
	"net/http"
	"testing"
)

func TestDecideApplicationApprove(t *testing.T) {
	valid := ApplicationFacts{
		Exists: true, Source: "self_service", Status: "pending_review",
		EmailVerified: true, PhoneVerified: true, ApplicantFound: true,
	}
	cases := []struct {
		name string
		mod  func(*ApplicationFacts)
		want Decision
	}{
		{"valid", func(f *ApplicationFacts) {}, Allow},
		{"missing", func(f *ApplicationFacts) { f.Exists = false }, denyNotFound},
		{"platform source", func(f *ApplicationFacts) { f.Source = "platform" }, denyConflict},
		{"wrong status", func(f *ApplicationFacts) { f.Status = "pending_admin" }, denyConflict},
		{"email unverified", func(f *ApplicationFacts) { f.EmailVerified = false }, denyValidation},
		{"phone unverified", func(f *ApplicationFacts) { f.PhoneVerified = false }, denyValidation},
		{"missing applicant", func(f *ApplicationFacts) { f.ApplicantFound = false }, denyTenantAdminReq},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := valid
			tc.mod(&f)
			if got := DecideApplicationApprove(f); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDecideApplicationReject(t *testing.T) {
	cases := []struct {
		name         string
		exists       bool
		source       string
		status       string
		reason       string
		wantReason   string
		wantDecision Decision
	}{
		{"valid trimmed", true, "self_service", "pending_review", "  incomplete profile ", "incomplete profile", Allow},
		{"empty reason", true, "self_service", "pending_review", "   ", "", denyValidation},
		{"empty reason before missing row", false, "self_service", "pending_review", "", "", denyValidation},
		{"missing", false, "self_service", "pending_review", "no", "no", denyNotFound},
		{"wrong source", true, "platform", "pending_review", "no", "no", denyConflict},
		{"wrong status", true, "self_service", "active", "no", "no", denyConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason, got := DecideApplicationReject(tc.exists, tc.source, tc.status, tc.reason)
			if reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", reason, tc.wantReason)
			}
			if got != tc.wantDecision {
				t.Fatalf("decision = %+v, want %+v", got, tc.wantDecision)
			}
		})
	}
}

func TestDecideTenantLifecycle(t *testing.T) {
	t.Run("activate", func(t *testing.T) {
		d, noop := DecideTenantActivate("active", 0)
		if !d.Allow || !noop {
			t.Fatalf("active tenant should no-op allow, got %+v noop=%v", d, noop)
		}
		d, noop = DecideTenantActivate("pending_admin", 1)
		if !d.Allow || noop {
			t.Fatalf("pending_admin with admin should allow, got %+v noop=%v", d, noop)
		}
		d, noop = DecideTenantActivate("pending_review", 1)
		if !d.Allow || noop {
			t.Fatalf("pending_review with admin should allow, got %+v noop=%v", d, noop)
		}
		d, noop = DecideTenantActivate("pending_admin", 0)
		if d != denyTenantAdminReq || noop {
			t.Fatalf("pending_admin without admin = %+v noop=%v, want tenant_admin_required", d, noop)
		}
		for _, status := range []string{"pending_verification", "rejected", "suspended"} {
			if d, noop := DecideTenantActivate(status, 2); d != denyConflict || noop {
				t.Errorf("activate %q = %+v noop=%v, want conflict", status, d, noop)
			}
		}
	})
	t.Run("reason", func(t *testing.T) {
		reason, d := RequireReason("  \t ")
		if d != denyValidation || reason != "" {
			t.Fatalf("blank reason = %q %+v, want validation", reason, d)
		}
		reason, d = RequireReason(" policy ")
		if d != Allow || reason != "policy" {
			t.Fatalf("trimmed reason = %q %+v", reason, d)
		}
	})
	t.Run("suspend", func(t *testing.T) {
		if d := DecideTenantSuspend("active"); d != Allow {
			t.Fatalf("suspend active = %+v, want allow", d)
		}
		for _, status := range []string{"pending_admin", "suspended", "rejected"} {
			if d := DecideTenantSuspend(status); d != denyConflict {
				t.Errorf("suspend %q = %+v, want conflict", status, d)
			}
		}
	})
	t.Run("resume", func(t *testing.T) {
		if d := DecideTenantResume("suspended", 1); d != Allow {
			t.Fatalf("resume suspended = %+v, want allow", d)
		}
		if d := DecideTenantResume("suspended", 0); d != denyTenantAdminReq {
			t.Fatalf("resume without admin = %+v, want tenant_admin_required", d)
		}
		if d := DecideTenantResume("active", 1); d != denyConflict {
			t.Fatalf("resume active = %+v, want conflict", d)
		}
	})
}

func TestPlatformRules(t *testing.T) {
	if d := DecidePlatformAdmin(true, true); d != Allow {
		t.Fatalf("platform admin allow = %+v", d)
	}
	for _, tc := range []struct{ user, admin bool }{{false, true}, {true, false}, {false, false}} {
		if d := DecidePlatformAdmin(tc.user, tc.admin); d != denyPlatformRequired {
			t.Errorf("DecidePlatformAdmin(%v,%v) = %+v, want platform_required", tc.user, tc.admin, d)
		}
	}
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		if d := DecideContentRead(m); d != Allow {
			t.Errorf("content %s = %+v, want allow", m, d)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if d := DecideContentRead(m); d != denyContentReadOnly {
			t.Errorf("content %s = %+v, want read-only rejection", m, d)
		}
	}
	if d := DecidePlatformReadAudit(false); d != Allow {
		t.Fatalf("audit ok = %+v", d)
	}
	if d := DecidePlatformReadAudit(true); d != denyAuditUnavailable {
		t.Fatalf("audit failure = %+v, want audit_unavailable", d)
	}
}

func TestDecideInvitationAccept(t *testing.T) {
	valid := InvitationFacts{
		SameInvitee:      true,
		InvitationStatus: "pending",
		TenantStatus:     "active",
		InvitationRole:   "member",
	}
	cases := []struct {
		name        string
		mod         func(*InvitationFacts)
		want        Decision
		idempotent  bool
		expiredSave bool
		activate    bool
	}{
		{"valid", func(f *InvitationFacts) {}, Allow, false, false, false},
		{"first admin activates pending_admin", func(f *InvitationFacts) {
			f.TenantStatus = "pending_admin"
			f.InvitationRole = "admin"
		}, Allow, false, false, true},
		{"member in pending_admin does not activate", func(f *InvitationFacts) {
			f.TenantStatus = "pending_admin"
		}, Allow, false, false, false},
		{"wrong account", func(f *InvitationFacts) { f.SameInvitee = false }, denyInvitationAccount, false, false, false},
		{"accepted idempotent", func(f *InvitationFacts) {
			f.InvitationStatus = "accepted"
			f.MembershipExists = true
		}, Allow, true, false, false},
		{"accepted without membership", func(f *InvitationFacts) {
			f.InvitationStatus = "accepted"
		}, denyInvitationPending, false, false, false},
		{"revoked", func(f *InvitationFacts) { f.InvitationStatus = "revoked" }, denyInvitationPending, false, false, false},
		{"expired", func(f *InvitationFacts) { f.Expired = true }, denyInvitationExpired, false, true, false},
		{"suspended tenant", func(f *InvitationFacts) { f.TenantStatus = "suspended" }, denyTenantSuspended, false, false, false},
		{"pending verification", func(f *InvitationFacts) { f.TenantStatus = "pending_verification" }, denyTenantNotReady, false, false, false},
		{"rejected tenant", func(f *InvitationFacts) { f.TenantStatus = "rejected" }, denyTenantNotReady, false, false, false},
		{"restricted guest", func(f *InvitationFacts) {
			f.MembershipFound = true
			f.MembershipRole = "guest"
			f.MembershipStatus = "restricted"
		}, denyGuestConfirm, false, false, false},
		{"active guest may accept promotion", func(f *InvitationFacts) {
			f.MembershipFound = true
			f.MembershipRole = "guest"
			f.MembershipStatus = "active"
		}, Allow, false, false, false},
		{"wrong account wins over expiry", func(f *InvitationFacts) {
			f.SameInvitee = false
			f.Expired = true
		}, denyInvitationAccount, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := valid
			tc.mod(&f)
			got := DecideInvitationAccept(f)
			if got.Decision != tc.want || got.Idempotent != tc.idempotent || got.PersistExpired != tc.expiredSave || got.ActivateTenant != tc.activate {
				t.Fatalf("got %+v, want decision=%+v idempotent=%v expired=%v activate=%v", got, tc.want, tc.idempotent, tc.expiredSave, tc.activate)
			}
		})
	}
	if d := DecideInvitationDecline(true); d != Allow {
		t.Fatalf("decline own invite = %+v", d)
	}
	if d := DecideInvitationDecline(false); d != denyInvitationAccount {
		t.Fatalf("decline other invite = %+v", d)
	}
}

func TestDecideMemberExit(t *testing.T) {
	rm := []struct {
		name     string
		exists   bool
		role     string
		status   string
		tenant   string
		admins   int
		want     Decision
		guestOne bool
	}{
		{"missing member", false, "member", "active", "active", 2, denyNotFound, false},
		{"last admin", true, "admin", "active", "active", 1, denyLastTenantAdmin, false},
		{"admin with backup", true, "admin", "active", "active", 2, Allow, false},
		{"admin in suspended tenant", true, "admin", "active", "suspended", 1, Allow, false},
		{"member", true, "member", "active", "active", 1, Allow, false},
		{"restricted guest", true, "guest", "restricted", "active", 1, Allow, true},
		{"active guest", true, "guest", "active", "active", 1, Allow, false},
	}
	for _, tc := range rm {
		t.Run("remove "+tc.name, func(t *testing.T) {
			got := DecideMemberRemove(tc.exists, tc.role, tc.status, tc.tenant, tc.admins)
			if got.Decision != tc.want || got.RestrictedGuestOnly != tc.guestOne {
				t.Fatalf("got %+v, want decision=%+v restrictedOnly=%v", got, tc.want, tc.guestOne)
			}
		})
	}
	leave := []struct {
		role   string
		tenant string
		admins int
		want   Decision
	}{
		{"admin", "active", 1, denyLastTenantAdmin},
		{"admin", "active", 2, Allow},
		{"admin", "suspended", 1, Allow},
		{"member", "active", 1, Allow},
		{"guest", "active", 1, Allow},
	}
	for _, tc := range leave {
		if got := DecideMemberLeave(tc.role, tc.tenant, tc.admins); got != tc.want {
			t.Errorf("DecideMemberLeave(%q,%q,%d) = %+v, want %+v", tc.role, tc.tenant, tc.admins, got, tc.want)
		}
	}
}

func TestAgentTransferRules(t *testing.T) {
	if !ActiveTransferWorkspaceMember("owner") || !ActiveTransferWorkspaceMember("admin") || !ActiveTransferWorkspaceMember("member") {
		t.Fatal("owner/admin/member should be active transfer workspace members")
	}
	if ActiveTransferWorkspaceMember("guest") || ActiveTransferWorkspaceMember("") {
		t.Fatal("guest/empty must not be active transfer workspace members")
	}
	if !ActiveTransferTenantMember("admin", "active") || !ActiveTransferTenantMember("member", "active") {
		t.Fatal("active admin/member should be active transfer tenant members")
	}
	if ActiveTransferTenantMember("admin", "restricted") || ActiveTransferTenantMember("guest", "active") {
		t.Fatal("restricted/guest must not be active transfer tenant members")
	}
	if TransferScopeType("") != "workspace" || TransferScopeType("tenant") != "tenant" {
		t.Fatal("scope normalization mismatch")
	}
	for _, tc := range []struct {
		scope string
		in    bool
		want  bool
	}{
		{"project", true, true},
		{"project", false, false},
		{"workspace", true, true},
		{"workspace", false, false},
		{"", true, true},
		{"personal", false, true},
		{"tenant", false, true},
		{"weird", true, false},
	} {
		if got := TransferRecipientScopeAllowed(tc.scope, tc.in); got != tc.want {
			t.Errorf("TransferRecipientScopeAllowed(%q,%v) = %v, want %v", tc.scope, tc.in, got, tc.want)
		}
	}

	validCreate := TransferCreateFacts{
		ToUserID: "user-2", ActorUserID: "user-1", ToUserValid: true,
		WorkspaceRole: "member", TenantStatus: "active", TenantRole: "member",
		MembershipStatus: "active", AgentScopeType: "workspace", RecipientOK: true,
	}
	createCases := []struct {
		name string
		mod  func(*TransferCreateFacts)
		want Decision
	}{
		{"valid", func(f *TransferCreateFacts) {}, Allow},
		{"tenant admin on tenant agent", func(f *TransferCreateFacts) {
			f.WorkspaceRole = "guest"
			f.TenantRole = "admin"
			f.AgentScopeType = "tenant"
		}, Allow},
		{"tenant admin on workspace agent", func(f *TransferCreateFacts) {
			f.WorkspaceRole = "guest"
			f.TenantRole = "admin"
			f.AgentScopeType = "workspace"
		}, denyForbidden},
		{"archived", func(f *TransferCreateFacts) { f.Archived = true }, denyAgentArchived},
		{"archived wins over empty recipient", func(f *TransferCreateFacts) { f.Archived = true; f.ToUserID = "" }, denyAgentArchived},
		{"empty recipient", func(f *TransferCreateFacts) { f.ToUserID = "" }, denyValidation},
		{"self", func(f *TransferCreateFacts) { f.ToUserID = "user-1" }, denyValidation},
		{"invalid uuid", func(f *TransferCreateFacts) { f.ToUserValid = false }, denyValidation},
		{"guest actor", func(f *TransferCreateFacts) { f.WorkspaceRole = "guest" }, denyForbidden},
		{"inactive tenant admin", func(f *TransferCreateFacts) {
			f.WorkspaceRole = "guest"
			f.TenantRole = "admin"
			f.MembershipStatus = "restricted"
			f.AgentScopeType = "tenant"
		}, denyForbidden},
		{"bad recipient", func(f *TransferCreateFacts) { f.RecipientOK = false }, denyValidation},
	}
	for _, tc := range createCases {
		t.Run("create "+tc.name, func(t *testing.T) {
			f := validCreate
			tc.mod(&f)
			if got := DecideTransferCreate(f); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	decideCases := []struct {
		name string
		f    TransferDecisionFacts
		want Decision
	}{
		{"valid accept", TransferDecisionFacts{Status: "pending", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: true}, Allow},
		{"not pending", TransferDecisionFacts{Status: "accepted", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: true}, denyConflict},
		{"no recipient", TransferDecisionFacts{Status: "pending", ToUserID: "", ActorUserID: "user-2", RecipientOK: true}, denyForbidden},
		{"wrong user", TransferDecisionFacts{Status: "pending", ToUserID: "user-2", ActorUserID: "user-3", RecipientOK: true}, denyForbidden},
		{"removed recipient", TransferDecisionFacts{Status: "pending", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: false}, denyForbidden},
	}
	for _, tc := range decideCases {
		t.Run("decide "+tc.name, func(t *testing.T) {
			if got := DecideTransferDecision(tc.f); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
