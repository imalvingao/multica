import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabApi } from "./api";
import { collabKeys, type CollabQueryContext } from "./queries";
import type {
  CollabBindingInput,
  CollabBindingPatch,
  CollabNomination,
  CollabOrgInput,
  CollabOrgMemberInput,
  CollabOrgMemberPatch,
  CollabOrgPatch,
  CollabResolveInput,
} from "./schema";

function useInvalidateCollab(ctx: CollabQueryContext) {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: collabKeys.all(ctx) });
}

export function useCreateOrgMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (input: CollabOrgInput) => collabApi.createOrg(input),
    onSuccess: () => invalidate(),
  });
}

export function useUpdateOrgMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; patch: CollabOrgPatch }) =>
      collabApi.updateOrg(vars.id, vars.rev, vars.patch),
    onSuccess: () => invalidate(),
  });
}

export function useArchiveOrgMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { id: string; rev: number }) => collabApi.archiveOrg(vars.id, vars.rev),
    onSuccess: () => invalidate(),
  });
}

export function useAddOrgMemberMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { orgId: string; rev: number; input: CollabOrgMemberInput }) =>
      collabApi.addMember(vars.orgId, vars.rev, vars.input),
    onSuccess: () => invalidate(),
  });
}

export function useUpdateOrgMemberMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: {
      orgId: string;
      userId: string;
      rev: number;
      patch: CollabOrgMemberPatch;
    }) => collabApi.updateMember(vars.orgId, vars.userId, vars.rev, vars.patch),
    onSuccess: () => invalidate(),
  });
}

export function useRemoveOrgMemberMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { orgId: string; userId: string; rev: number; role?: string }) =>
      collabApi.removeMember(vars.orgId, vars.userId, vars.rev, vars.role),
    onSuccess: () => invalidate(),
  });
}

export function useCreateBindingMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (input: CollabBindingInput) => collabApi.createBinding(input),
    onSuccess: () => invalidate(),
  });
}

export function useUpdateBindingMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; patch: CollabBindingPatch }) =>
      collabApi.updateBinding(vars.id, vars.rev, vars.patch),
    onSuccess: () => invalidate(),
  });
}

export function useArchiveBindingMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: (vars: { id: string; rev: number }) => collabApi.archiveBinding(vars.id, vars.rev),
    onSuccess: () => invalidate(),
  });
}

export interface CollabNominationWrite {
  role: string;
  rev: number;
  users: string[];
}

export function useSaveRequirementNominationsMutation(ctx: CollabQueryContext) {
  const invalidate = useInvalidateCollab(ctx);
  return useMutation({
    mutationFn: async (vars: {
      requirementId: string;
      sets: CollabNominationWrite[];
    }): Promise<CollabNomination[]> => {
      const saved: CollabNomination[] = [];
      for (const set of vars.sets) {
        const response = await collabApi.putNomination(
          vars.requirementId,
          set.role,
          set.rev,
          set.users,
        );
        saved.push(response.data);
      }
      return saved;
    },
    onSettled: () => invalidate(),
  });
}

export function useResolveRoleMutation() {
  return useMutation({
    mutationFn: (input: CollabResolveInput) => collabApi.resolveRole(input),
  });
}
