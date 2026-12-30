package tenantgov

// Flow names for the governance replay set.
const (
	FlowRegistrationReview    = "registration_review"
	FlowInvitation            = "invitation"
	FlowPlatformReadOnlyAudit = "platform_readonly_audit"
	FlowTenantSuspend         = "tenant_suspend"
	FlowMemberExit            = "member_exit"
	FlowAgentOwnership        = "agent_ownership"
)

// ReplayScenario is one named governance replay case. It records the decision
// every rollout mode must produce and a mode-aware evaluator backed by the
// package rules so the fixed set can be replayed without a database.
type ReplayScenario struct {
	ID          string
	Flow        string
	Description string

	legacy Decision
	dual   Decision
	tenant Decision
	run    func(Mode) Decision
}

// Expect returns the expected decision for mode.
func (s ReplayScenario) Expect(mode Mode) Decision {
	switch mode {
	case ModeDual:
		return s.dual
	case ModeTenant:
		return s.tenant
	default:
		return s.legacy
	}
}

// Run evaluates the scenario's mode-aware decision from the package rules.
func (s ReplayScenario) Run(mode Mode) Decision {
	return s.run(mode)
}

// Mismatch records an expected/actual difference in the replay set.
type Mismatch struct {
	ScenarioID string
	Mode       Mode
	Want       Decision
	Got        Decision
}

// ReplaySet returns the fixed governance replay matrix covering application
// review, invitation acceptance, superadmin read-only audit, tenant suspension,
// member exit and agent ownership transfer.
//
// Route guards run before business rules, matching middleware order. Invitation
// accept/decline carry their SaaS-enabled check inside the invite handlers, so
// legacy reports 404 without a machine code there.
func ReplaySet() []ReplayScenario {
	notFound := denyNotFound
	unavail := denyModeUnavailable
	inviteLegacy := Deny(404, "", "invitation not found")

	platformGuard := func(method, path string, f func() Decision) func(Mode) Decision {
		return func(mode Mode) Decision {
			if d := RouteGuard(mode, GuardPlatformSaaS, method, path); !d.Allow {
				return d
			}
			return f()
		}
	}
	fullGuard := func(method, path string, f func() Decision) func(Mode) Decision {
		return func(mode Mode) Decision {
			if d := RouteGuard(mode, GuardTenantModeFull, method, path); !d.Allow {
				return d
			}
			return f()
		}
	}
	controlGuard := func(method, path string, f func() Decision) func(Mode) Decision {
		return func(mode Mode) Decision {
			if d := RouteGuard(mode, GuardTenantControlPlane, method, path); !d.Allow {
				return d
			}
			return f()
		}
	}
	contentGuard := func(method, path string, f func() Decision) func(Mode) Decision {
		return func(mode Mode) Decision {
			if d := RouteGuard(mode, GuardPlatformContentRead, method, path); !d.Allow {
				return d
			}
			return f()
		}
	}
	invitation := func(f func() Decision) func(Mode) Decision {
		return func(mode Mode) Decision {
			if !mode.SaaSEnabled() {
				return inviteLegacy
			}
			return f()
		}
	}
	allow := func() Decision { return Allow }

	newScenario := func(id, flow, desc string, legacy, dual, tenant Decision, run func(Mode) Decision) ReplayScenario {
		return ReplayScenario{ID: id, Flow: flow, Description: desc, legacy: legacy, dual: dual, tenant: tenant, run: run}
	}

	validApplication := func() Decision {
		return DecideApplicationApprove(ApplicationFacts{
			Exists: true, Source: "self_service", Status: "pending_review",
			EmailVerified: true, PhoneVerified: true, ApplicantFound: true,
		})
	}

	validInvitation := func(role, tenantStatus string) InvitationFacts {
		return InvitationFacts{
			SameInvitee: true, InvitationStatus: "pending", Expired: false,
			TenantStatus: tenantStatus, InvitationRole: role,
		}
	}
	inviteDecision := func(f InvitationFacts) func() Decision {
		return func() Decision { return DecideInvitationAccept(f).Decision }
	}

	validTransferCreate := func() Decision {
		return DecideTransferCreate(TransferCreateFacts{
			ToUserID: "user-2", ActorUserID: "user-1", ToUserValid: true,
			WorkspaceRole: "member", TenantStatus: "active", TenantRole: "member",
			MembershipStatus: "active", AgentScopeType: "workspace", RecipientOK: true,
		})
	}
	validTransferDecision := func() Decision {
		return DecideTransferDecision(TransferDecisionFacts{
			Status: "pending", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: true,
		})
	}

	return []ReplayScenario{
		// Registration review.
		newScenario("registration_approve_ok", FlowRegistrationReview,
			"platform admin approves a verified self-service application",
			notFound, Allow, Allow,
			platformGuard("POST", "/api/platform/applications/app-1/approve", validApplication)),
		newScenario("registration_approve_unverified", FlowRegistrationReview,
			"application without verified email/phone is rejected with validation_failed",
			notFound, denyValidation, denyValidation,
			platformGuard("POST", "/api/platform/applications/app-1/approve", func() Decision {
				return DecideApplicationApprove(ApplicationFacts{Exists: true, Source: "self_service", Status: "pending_review", ApplicantFound: true})
			})),
		newScenario("registration_approve_wrong_state", FlowRegistrationReview,
			"application not in pending_review or not self_service conflicts",
			notFound, denyConflict, denyConflict,
			platformGuard("POST", "/api/platform/applications/app-1/approve", func() Decision {
				return DecideApplicationApprove(ApplicationFacts{Exists: true, Source: "self_service", Status: "active", EmailVerified: true, PhoneVerified: true, ApplicantFound: true})
			})),
		newScenario("registration_approve_missing_applicant", FlowRegistrationReview,
			"application without an applicant cannot be approved",
			notFound, denyTenantAdminReq, denyTenantAdminReq,
			platformGuard("POST", "/api/platform/applications/app-1/approve", func() Decision {
				return DecideApplicationApprove(ApplicationFacts{Exists: true, Source: "self_service", Status: "pending_review", EmailVerified: true, PhoneVerified: true})
			})),
		newScenario("registration_reject_reason_required", FlowRegistrationReview,
			"rejecting an application requires a non-empty reason",
			notFound, denyValidation, denyValidation,
			platformGuard("POST", "/api/platform/applications/app-1/reject", func() Decision {
				_, d := DecideApplicationReject(true, "self_service", "pending_review", "   ")
				return d
			})),
		newScenario("registration_reject_ok", FlowRegistrationReview,
			"platform admin rejects a pending self-service application",
			notFound, Allow, Allow,
			platformGuard("POST", "/api/platform/applications/app-1/reject", func() Decision {
				_, d := DecideApplicationReject(true, "self_service", "pending_review", "incomplete profile")
				return d
			})),
		newScenario("registration_activate_requires_admin", FlowRegistrationReview,
			"activating a pending tenant without an active admin is refused",
			notFound, denyTenantAdminReq, denyTenantAdminReq,
			platformGuard("POST", "/api/platform/tenants/tenant-1/activate", func() Decision {
				d, _ := DecideTenantActivate("pending_admin", 0)
				return d
			})),
		newScenario("onboarding_dual_forbidden", FlowRegistrationReview,
			"self-service onboarding is unavailable in dual mode",
			notFound, unavail, Allow,
			func(mode Mode) Decision {
				if d := RouteGuard(mode, GuardOnboarding, "POST", "/api/onboarding/applications"); !d.Allow {
					return d
				}
				return Allow
			}),

		// Invitation acceptance.
		newScenario("invitation_accept_ok", FlowInvitation,
			"invitee accepts a pending invitation to an active tenant",
			inviteLegacy, Allow, Allow,
			invitation(inviteDecision(validInvitation("member", "active")))),
		newScenario("invitation_accept_wrong_account", FlowInvitation,
			"invitation for another account is rejected",
			inviteLegacy, denyInvitationAccount, denyInvitationAccount,
			invitation(inviteDecision(func() InvitationFacts {
				f := validInvitation("member", "active")
				f.SameInvitee = false
				return f
			}()))),
		newScenario("invitation_accept_already_accepted", FlowInvitation,
			"re-accepting an accepted invitation with existing membership is idempotent",
			inviteLegacy, Allow, Allow,
			invitation(inviteDecision(func() InvitationFacts {
				f := validInvitation("member", "active")
				f.InvitationStatus = "accepted"
				f.MembershipExists = true
				return f
			}()))),
		newScenario("invitation_accept_not_pending", FlowInvitation,
			"revoked invitation is not pending",
			inviteLegacy, denyInvitationPending, denyInvitationPending,
			invitation(inviteDecision(func() InvitationFacts {
				f := validInvitation("member", "active")
				f.InvitationStatus = "revoked"
				return f
			}()))),
		newScenario("invitation_accept_expired", FlowInvitation,
			"expired invitation is marked expired and reports gone",
			inviteLegacy, denyInvitationExpired, denyInvitationExpired,
			invitation(inviteDecision(func() InvitationFacts {
				f := validInvitation("member", "active")
				f.Expired = true
				return f
			}()))),
		newScenario("invitation_accept_tenant_suspended", FlowInvitation,
			"invitation into a suspended tenant is refused",
			inviteLegacy, denyTenantSuspended, denyTenantSuspended,
			invitation(inviteDecision(validInvitation("member", "suspended")))),
		newScenario("invitation_accept_tenant_not_ready", FlowInvitation,
			"invitation into a tenant pending verification is refused",
			inviteLegacy, denyTenantNotReady, denyTenantNotReady,
			invitation(inviteDecision(validInvitation("member", "pending_verification")))),
		newScenario("invitation_accept_restricted_guest", FlowInvitation,
			"restricted guest cannot self-promote through invitation acceptance",
			inviteLegacy, denyGuestConfirm, denyGuestConfirm,
			invitation(inviteDecision(func() InvitationFacts {
				f := validInvitation("member", "active")
				f.MembershipFound = true
				f.MembershipRole = "guest"
				f.MembershipStatus = "restricted"
				return f
			}()))),
		newScenario("invitation_decline_wrong_account", FlowInvitation,
			"declining another account's invitation is rejected",
			inviteLegacy, denyInvitationAccount, denyInvitationAccount,
			invitation(func() Decision { return DecideInvitationDecline(false) })),

		// Superadmin read-only audit.
		newScenario("platform_read_get_allowed", FlowPlatformReadOnlyAudit,
			"platform admin GET under the content namespace is allowed",
			notFound, Allow, Allow,
			contentGuard("GET", "/api/platform/tenants/tenant-1/content/workspaces", allow)),
		newScenario("platform_content_post_rejected", FlowPlatformReadOnlyAudit,
			"non-GET method under the content namespace is rejected",
			notFound, denyContentReadOnly, denyContentReadOnly,
			contentGuard("POST", "/api/platform/tenants/tenant-1/content/workspaces", allow)),
		newScenario("platform_read_audit_failure_closed", FlowPlatformReadOnlyAudit,
			"failed audit write refuses to serve content",
			notFound, denyAuditUnavailable, denyAuditUnavailable,
			contentGuard("GET", "/api/platform/tenants/tenant-1/content/issues", func() Decision {
				return DecidePlatformReadAudit(true)
			})),
		newScenario("platform_non_admin_denied", FlowPlatformReadOnlyAudit,
			"non-platform-admin user is denied platform routes",
			notFound, denyPlatformRequired, denyPlatformRequired,
			platformGuard("GET", "/api/platform/me", func() Decision {
				return DecidePlatformAdmin(true, false)
			})),
		newScenario("platform_agent_actor_denied", FlowPlatformReadOnlyAudit,
			"task-token actor is denied platform routes",
			notFound, denyPlatformRequired, denyPlatformRequired,
			platformGuard("GET", "/api/platform/me", func() Decision {
				return DecidePlatformAdmin(false, true)
			})),

		// Tenant suspension.
		newScenario("tenant_suspend_requires_reason", FlowTenantSuspend,
			"suspending a tenant requires a non-empty reason",
			notFound, denyValidation, denyValidation,
			platformGuard("POST", "/api/platform/tenants/tenant-1/suspend", func() Decision {
				_, d := RequireReason("  ")
				return d
			})),
		newScenario("tenant_suspend_ok", FlowTenantSuspend,
			"active tenant with a reason can be suspended",
			notFound, Allow, Allow,
			platformGuard("POST", "/api/platform/tenants/tenant-1/suspend", func() Decision {
				if _, d := RequireReason("policy review"); !d.Allow {
					return d
				}
				return DecideTenantSuspend("active")
			})),
		newScenario("tenant_suspend_wrong_state", FlowTenantSuspend,
			"suspending a non-active tenant conflicts",
			notFound, denyConflict, denyConflict,
			platformGuard("POST", "/api/platform/tenants/tenant-1/suspend", func() Decision {
				return DecideTenantSuspend("suspended")
			})),
		newScenario("tenant_console_patch_dual_denied", FlowTenantSuspend,
			"tenant console writes are unavailable in dual mode",
			notFound, unavail, Allow,
			controlGuard("PATCH", "/api/tenants/tenant-1", allow)),
		newScenario("tenant_console_get_dual_allowed", FlowTenantSuspend,
			"tenant console reads stay open in dual mode",
			notFound, Allow, Allow,
			controlGuard("GET", "/api/tenants/tenant-1", allow)),
		newScenario("tenant_console_migration_dual_allowed", FlowTenantSuspend,
			"migration conflict confirmation stays open in dual mode",
			notFound, Allow, Allow,
			controlGuard("POST", "/api/tenants/tenant-1/migration/conflicts/resolve", allow)),
		newScenario("tenant_resume_requires_admin", FlowTenantSuspend,
			"resuming a suspended tenant requires an active admin",
			notFound, denyTenantAdminReq, denyTenantAdminReq,
			platformGuard("POST", "/api/platform/tenants/tenant-1/resume", func() Decision {
				return DecideTenantResume("suspended", 0)
			})),

		// Member exit.
		newScenario("member_remove_last_admin_denied", FlowMemberExit,
			"removing the last active tenant admin is refused",
			notFound, unavail, denyLastTenantAdmin,
			controlGuard("DELETE", "/api/tenants/tenant-1/members/user-1", func() Decision {
				return DecideMemberRemove(true, "admin", "active", "active", 1).Decision
			})),
		newScenario("member_remove_ok", FlowMemberExit,
			"removing a member with another active admin succeeds",
			notFound, unavail, Allow,
			controlGuard("DELETE", "/api/tenants/tenant-1/members/user-2", func() Decision {
				return DecideMemberRemove(true, "member", "active", "active", 2).Decision
			})),
		newScenario("member_remove_restricted_guest", FlowMemberExit,
			"removing a restricted guest only drops the restricted relationship",
			notFound, unavail, Allow,
			controlGuard("DELETE", "/api/tenants/tenant-1/members/user-3", func() Decision {
				return DecideMemberRemove(true, "guest", "restricted", "active", 1).Decision
			})),
		newScenario("member_leave_last_admin_denied", FlowMemberExit,
			"last active admin cannot leave the tenant",
			notFound, unavail, denyLastTenantAdmin,
			controlGuard("POST", "/api/tenants/tenant-1/leave", func() Decision {
				return DecideMemberLeave("admin", "active", 1)
			})),
		newScenario("member_leave_ok", FlowMemberExit,
			"regular member can leave the tenant",
			notFound, unavail, Allow,
			controlGuard("POST", "/api/tenants/tenant-1/leave", func() Decision {
				return DecideMemberLeave("member", "active", 1)
			})),
		newScenario("member_leave_admin_with_other_admin", FlowMemberExit,
			"admin may leave when another active admin remains",
			notFound, unavail, Allow,
			controlGuard("POST", "/api/tenants/tenant-1/leave", func() Decision {
				return DecideMemberLeave("admin", "active", 2)
			})),

		// Agent ownership transfer.
		newScenario("agent_transfer_create_ok", FlowAgentOwnership,
			"workspace member proposes transferring an agent to an eligible recipient",
			notFound, unavail, Allow,
			fullGuard("POST", "/api/agents/agent-1/transfers", validTransferCreate)),
		newScenario("agent_transfer_create_self", FlowAgentOwnership,
			"transferring an agent to oneself is a validation error",
			notFound, unavail, denyValidation,
			fullGuard("POST", "/api/agents/agent-1/transfers", func() Decision {
				return DecideTransferCreate(TransferCreateFacts{
					ToUserID: "user-1", ActorUserID: "user-1", ToUserValid: true,
					WorkspaceRole: "member", TenantStatus: "active", TenantRole: "member",
					MembershipStatus: "active", AgentScopeType: "workspace", RecipientOK: true,
				})
			})),
		newScenario("agent_transfer_create_archived", FlowAgentOwnership,
			"archived agent cannot be transferred",
			notFound, unavail, denyAgentArchived,
			fullGuard("POST", "/api/agents/agent-1/transfers", func() Decision {
				return DecideTransferCreate(TransferCreateFacts{
					Archived: true, ToUserID: "user-2", ActorUserID: "user-1", ToUserValid: true,
					WorkspaceRole: "member", TenantStatus: "active", TenantRole: "member",
					MembershipStatus: "active", AgentScopeType: "workspace", RecipientOK: true,
				})
			})),
		newScenario("agent_transfer_accept_ok", FlowAgentOwnership,
			"recipient accepts a pending transfer addressed to them",
			notFound, unavail, Allow,
			fullGuard("POST", "/api/agents/agent-1/transfers/tr-1/accept", validTransferDecision)),
		newScenario("agent_transfer_accept_wrong_user", FlowAgentOwnership,
			"non-recipient cannot decide a pending transfer",
			notFound, unavail, denyForbidden,
			fullGuard("POST", "/api/agents/agent-1/transfers/tr-1/accept", func() Decision {
				return DecideTransferDecision(TransferDecisionFacts{
					Status: "pending", ToUserID: "user-2", ActorUserID: "user-3", RecipientOK: true,
				})
			})),
		newScenario("agent_transfer_decide_not_pending", FlowAgentOwnership,
			"deciding an already-settled transfer conflicts",
			notFound, unavail, denyConflict,
			fullGuard("POST", "/api/agents/agent-1/transfers/tr-1/accept", func() Decision {
				return DecideTransferDecision(TransferDecisionFacts{
					Status: "accepted", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: true,
				})
			})),
		newScenario("agent_transfer_accept_removed_recipient", FlowAgentOwnership,
			"removed recipient can neither accept nor reject a transfer",
			notFound, unavail, denyForbidden,
			fullGuard("POST", "/api/agents/agent-1/transfers/tr-1/accept", func() Decision {
				return DecideTransferDecision(TransferDecisionFacts{
					Status: "pending", ToUserID: "user-2", ActorUserID: "user-2", RecipientOK: false,
				})
			})),
		newScenario("agent_transfer_reject_ok", FlowAgentOwnership,
			"recipient rejects a pending transfer and the agent resumes",
			notFound, unavail, Allow,
			fullGuard("POST", "/api/agents/agent-1/transfers/tr-1/reject", validTransferDecision)),
	}
}
