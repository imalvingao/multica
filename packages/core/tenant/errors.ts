// Machine error codes from the multi-tenant contract (§4.4) mapped to
// localization keys in the `tenant` i18n namespace. Views use this so a
// server error code renders a stable sentence instead of the raw English
// message; unknown codes fall back to the server message.

export const TENANT_ERROR_KEYS: Record<string, string> = {
  tenant_suspended: "errors.tenant_suspended",
  tenant_not_active: "errors.tenant_not_active",
  tenant_admin_required: "errors.tenant_admin_required",
  tenant_not_ready: "errors.tenant_not_ready",
  last_tenant_admin: "errors.last_tenant_admin",
  self_grant_forbidden: "errors.self_grant_forbidden",
  self_approval_forbidden: "errors.self_approval_forbidden",
  use_transfer_flow: "errors.use_transfer_flow",
  guest_confirmation_required: "errors.guest_confirmation_required",
  invitation_wrong_account: "errors.invitation_wrong_account",
  invitation_not_pending: "errors.invitation_not_pending",
  verification_invalid: "errors.verification_invalid",
  verification_expired: "errors.verification_expired",
  verification_used: "errors.verification_used",
  verification_locked: "errors.verification_locked",
  rate_limited: "errors.rate_limited",
  cross_tenant_scope_change_forbidden: "errors.cross_tenant_scope_change_forbidden",
  agent_paused: "errors.agent_paused",
  scope_change_pending: "errors.scope_change_pending",
  agent_archived: "errors.agent_archived",
  platform_required: "errors.platform_required",
  tenant_mode_unavailable: "errors.tenant_mode_unavailable",
  token_revoked: "errors.token_revoked",
  not_found: "errors.not_found",
  forbidden: "errors.forbidden",
  validation_failed: "errors.validation_failed",
  conflict: "errors.conflict",
  tenant_required: "errors.tenant_required",
  method_not_allowed: "errors.method_not_allowed",
};

export function tenantErrorKey(code: string | undefined): string | undefined {
  return code ? TENANT_ERROR_KEYS[code] : undefined;
}

/** Error codes that mean "this governance action targets yourself". */
export function isSelfGrantCode(code: string | undefined): boolean {
  return code === "self_grant_forbidden" || code === "self_approval_forbidden";
}

/** Error codes that mean the actor cannot see the object (no existence leak). */
export function isNotFoundCode(code: string | undefined): boolean {
  return code === "not_found";
}
