import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  onboardingApi,
  platformApi,
  tenantAgentApi,
  tenantApi,
  tenantWorkspaceApi,
  type OnboardingApplicationInput,
  type TenantInvitationInput,
} from "./api";
import type { ConflictResolutionItem } from "./schema";
import {
  joinRequestKeys,
  onboardingKeys,
  platformKeys,
  tenantKeys,
} from "./queries";
import { workspaceKeys } from "../workspace/queries";

// ---------------------------------------------------------------------------
// Onboarding
// ---------------------------------------------------------------------------

export function useCreateOnboardingApplication() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: OnboardingApplicationInput) => onboardingApi.createApplication(input),
    onSuccess: (app) => {
      qc.setQueryData(onboardingKeys.mine(), app);
      qc.setQueryData(onboardingKeys.application(app.id), app);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: onboardingKeys.mine() });
    },
  });
}

export function useUpdateOnboardingApplication(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: Partial<OnboardingApplicationInput>) =>
      onboardingApi.updateApplication(id, input),
    onSuccess: (app) => {
      qc.setQueryData(onboardingKeys.mine(), app);
      qc.setQueryData(onboardingKeys.application(id), app);
    },
  });
}

export function useSendOnboardingVerification(id: string) {
  return useMutation({
    mutationFn: (channel: "email" | "phone") => onboardingApi.sendVerification(id, channel),
  });
}

export function useVerifyOnboardingCode(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { channel: "email" | "phone"; code: string }) =>
      onboardingApi.verifyCode(id, input.channel, input.code),
    onSuccess: (app) => {
      qc.setQueryData(onboardingKeys.mine(), app);
      qc.setQueryData(onboardingKeys.application(id), app);
    },
  });
}

export function useSubmitOnboardingApplication(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => onboardingApi.submit(id),
    onSuccess: (app) => {
      qc.setQueryData(onboardingKeys.mine(), app);
      qc.setQueryData(onboardingKeys.application(id), app);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: onboardingKeys.mine() });
    },
  });
}

// ---------------------------------------------------------------------------
// Tenant console
// ---------------------------------------------------------------------------

export function useUpdateTenant(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { name?: string }) => tenantApi.updateTenant(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.detail(tid) });
      qc.invalidateQueries({ queryKey: tenantKeys.mine() });
    },
  });
}

export function useUpdateTenantMember(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      userId: string;
      role?: "admin" | "member";
      department?: string;
      title?: string;
    }) => {
      const { userId, ...rest } = input;
      return tenantApi.updateMember(tid, userId, rest);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["tenant", tid, "members"] });
      qc.invalidateQueries({ queryKey: tenantKeys.directory(tid) });
      qc.invalidateQueries({ queryKey: tenantKeys.audit(tid) });
    },
  });
}

export function useRemoveTenantMember(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => tenantApi.removeMember(tid, userId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["tenant", tid, "members"] });
      qc.invalidateQueries({ queryKey: tenantKeys.directory(tid) });
      qc.invalidateQueries({ queryKey: tenantKeys.audit(tid) });
    },
  });
}

export function useLeaveTenant(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => tenantApi.leave(tid),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.mine() });
      qc.invalidateQueries({ queryKey: workspaceKeys.list() });
    },
  });
}

export function useAdminTransfer(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { user_id: string; demote_self?: boolean }) =>
      tenantApi.adminTransfer(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["tenant", tid] });
      qc.invalidateQueries({ queryKey: tenantKeys.mine() });
    },
  });
}

export function useCreateTenantInvitation(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: TenantInvitationInput) => tenantApi.createInvitation(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.invitations(tid) });
      qc.invalidateQueries({ queryKey: tenantKeys.audit(tid) });
    },
  });
}

export function useRevokeTenantInvitation(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (invitationId: string) => tenantApi.revokeInvitation(tid, invitationId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.invitations(tid) });
    },
  });
}

export function useAcceptTenantInvitation() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (invitationId: string) => tenantApi.acceptInvitation(invitationId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.mine() });
      qc.invalidateQueries({ queryKey: ["invitations"] });
      qc.invalidateQueries({ queryKey: ["tenant", "my-invitations"] });
      qc.invalidateQueries({ queryKey: workspaceKeys.list() });
    },
  });
}

export function useDeclineTenantInvitation() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (invitationId: string) => tenantApi.declineInvitation(invitationId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["invitations"] });
      qc.invalidateQueries({ queryKey: ["tenant", "my-invitations"] });
    },
  });
}

export function useCreateTenantWorkspace(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; slug?: string }) => tenantApi.createWorkspace(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.workspaces(tid) });
      qc.invalidateQueries({ queryKey: workspaceKeys.list() });
      qc.invalidateQueries({ queryKey: tenantKeys.mine() });
    },
  });
}

export function useResolveMigrationConflicts(tid: string, platform = false) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (items: ConflictResolutionItem[]) =>
      platform
        ? platformApi.resolveMigrationConflicts(tid, items)
        : tenantApi.resolveMigrationConflicts(tid, items),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.migration(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.migration(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.tenant(tid) });
    },
  });
}

export function useBatchConvertProjectAccess(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (items: { workspace_id: string; project_id: string; expected_hash: string }[]) =>
      tenantApi.batchConvertProjectAccess(tid, items),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.migration(tid) });
      qc.invalidateQueries({ queryKey: tenantKeys.audit(tid) });
    },
  });
}

// ---------------------------------------------------------------------------
// Platform console mutations
// ---------------------------------------------------------------------------

export function useCreatePlatformTenant() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; admin_email?: string; activate?: boolean }) =>
      platformApi.createTenant(input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.all() });
    },
  });
}

export function useUpdatePlatformTenant(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { name?: string }) => platformApi.updateTenant(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.tenant(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.tenants() });
    },
  });
}

export function useAssignPlatformAdmin(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { user_id?: string; email?: string; activate?: boolean }) =>
      platformApi.assignAdmin(tid, input),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.tenant(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.tenants() });
    },
  });
}

export function useRevokePlatformAdmin(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => platformApi.revokeAdmin(tid, userId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.tenant(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.tenants() });
    },
  });
}

export function usePlatformTenantStatusAction(tid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { action: "activate" | "suspend" | "resume"; reason?: string }) => {
      switch (input.action) {
        case "activate":
          return platformApi.activateTenant(tid);
        case "suspend":
          return platformApi.suspendTenant(tid, input.reason ?? "");
        case "resume":
          return platformApi.resumeTenant(tid);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.tenant(tid) });
      qc.invalidateQueries({ queryKey: platformKeys.tenants() });
    },
  });
}

export function useApprovePlatformApplication() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { id: string; note?: string }) =>
      platformApi.approveApplication(input.id, input.note),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.all() });
    },
  });
}

export function useRejectPlatformApplication() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { id: string; reason: string }) =>
      platformApi.rejectApplication(input.id, input.reason),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: platformKeys.all() });
    },
  });
}

// ---------------------------------------------------------------------------
// Workspace join requests
// ---------------------------------------------------------------------------

export function useCreateJoinRequest(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (message?: string) => tenantWorkspaceApi.createJoinRequest(wsId, { message }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: joinRequestKeys.list(wsId) });
      // Workspace rows render their join_state ("pending") from the tenant
      // workspace list, so refetch it after creating a request.
      qc.invalidateQueries({ queryKey: ["tenant"] });
    },
  });
}

export function useApproveJoinRequest(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (requestId: string) => tenantWorkspaceApi.approveJoinRequest(wsId, requestId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: joinRequestKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: workspaceKeys.members(wsId) });
      qc.invalidateQueries({ queryKey: ["tenant"] });
    },
  });
}

export function useRejectJoinRequest(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (requestId: string) => tenantWorkspaceApi.rejectJoinRequest(wsId, requestId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: joinRequestKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: ["tenant"] });
    },
  });
}

// ---------------------------------------------------------------------------
// Agent governance: scope changes, transfers, pause/resume
// ---------------------------------------------------------------------------

export function useCreateScopeChangeRequest() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      agentId: string;
      to_scope_type: string;
      to_scope_id: string;
      reason?: string;
    }) => {
      const { agentId, ...rest } = input;
      return tenantAgentApi.createScopeChangeRequest(agentId, rest);
    },
    onSettled: (_data, _err, vars) => {
      qc.invalidateQueries({ queryKey: ["tenant"] });
      qc.invalidateQueries({ queryKey: workspaceKeys.agent("", vars.agentId).slice(0, 4) });
    },
  });
}

export function useDecideScopeChangeRequest(tenantId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      agentId: string;
      requestId: string;
      approve: boolean;
      reason?: string;
    }) =>
      input.approve
        ? tenantAgentApi.approveScopeChangeRequest(input.agentId, input.requestId)
        : tenantAgentApi.rejectScopeChangeRequest(input.agentId, input.requestId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: tenantKeys.scopeChangeRequests(tenantId) });
      qc.invalidateQueries({ queryKey: tenantKeys.agents(tenantId) });
      qc.invalidateQueries({ queryKey: ["workspaces"] });
    },
  });
}

export function useAgentTransferAction() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input:
      | { action: "create"; agentId: string; to_user_id: string; reason?: string }
      | { action: "accept" | "reject"; agentId: string; transferId: string }) => {
      if (input.action === "create") {
        return tenantAgentApi.createTransfer(input.agentId, {
          to_user_id: input.to_user_id,
          reason: input.reason,
        });
      }
      return input.action === "accept"
        ? tenantAgentApi.acceptTransfer(input.agentId, input.transferId)
        : tenantAgentApi.rejectTransfer(input.agentId, input.transferId);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["tenant"] });
      qc.invalidateQueries({ queryKey: ["workspaces"] });
    },
  });
}

export function usePauseAgent() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { agentId: string; reason?: string }) =>
      tenantAgentApi.pause(input.agentId, { reason: input.reason }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["workspaces"] });
      qc.invalidateQueries({ queryKey: ["tenant"] });
    },
  });
}

export function useResumeAgent() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (agentId: string) => tenantAgentApi.resume(agentId),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["workspaces"] });
      qc.invalidateQueries({ queryKey: ["tenant"] });
    },
  });
}
