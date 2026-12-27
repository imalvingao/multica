import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabApi } from "./api";
import { collabKeys } from "./queries";
import type {
  CollabEnvelope,
  Iteration,
  IterationCreateInput,
  IterationTransitionInput,
  IterationUpdateInput,
  Release,
  ReleaseCreateInput,
  ReleaseTransitionInput,
  ReleaseUpdateInput,
} from "./types";

export function useCreateIteration(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: IterationCreateInput) => collabApi.createIteration(input),
    onSuccess: (envelope) => {
      queryClient.setQueryData(collabKeys.iterationDetail(tenantId, envelope.data.id), envelope);
      return queryClient.invalidateQueries({ queryKey: [...collabKeys.iterations(tenantId), "list"] });
    },
  });
}

export function useUpdateIteration(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; input: IterationUpdateInput }) =>
      collabApi.updateIteration(vars.id, vars.input, vars.rev),
    onSuccess: (envelope, vars) => {
      queryClient.setQueryData<CollabEnvelope<Iteration>>(
        collabKeys.iterationDetail(tenantId, vars.id),
        envelope,
      );
      return queryClient.invalidateQueries({ queryKey: [...collabKeys.iterations(tenantId), "list"] });
    },
  });
}

export function useTransitionIteration(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; input: IterationTransitionInput }) =>
      collabApi.transitionIteration(vars.id, vars.input, vars.rev),
    onSuccess: (envelope, vars) => {
      queryClient.setQueryData<CollabEnvelope<Iteration>>(
        collabKeys.iterationDetail(tenantId, vars.id),
        envelope,
      );
      return queryClient.invalidateQueries({ queryKey: [...collabKeys.iterations(tenantId), "list"] });
    },
  });
}

export function useCreateRelease(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: ReleaseCreateInput) => collabApi.createRelease(input),
    onSuccess: (envelope) => {
      queryClient.setQueryData(collabKeys.releaseDetail(tenantId, envelope.data.id), envelope);
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "parents"] }),
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "list"] }),
      ]);
    },
  });
}

export function useUpdateRelease(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; input: ReleaseUpdateInput }) =>
      collabApi.updateRelease(vars.id, vars.input, vars.rev),
    onSuccess: (envelope, vars) => {
      queryClient.setQueryData<CollabEnvelope<Release>>(
        collabKeys.releaseDetail(tenantId, vars.id),
        envelope,
      );
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "parents"] }),
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "list"] }),
      ]);
    },
  });
}

export function useTransitionRelease(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; input: ReleaseTransitionInput }) =>
      collabApi.transitionRelease(vars.id, vars.input, vars.rev),
    onSuccess: (envelope, vars) => {
      queryClient.setQueryData<CollabEnvelope<Release>>(
        collabKeys.releaseDetail(tenantId, vars.id),
        envelope,
      );
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "parents"] }),
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "list"] }),
      ]);
    },
  });
}
