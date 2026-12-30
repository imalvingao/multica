import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabApi, collabExecutionApi, collabStoriesApi } from "./api";
import { isPermissionError } from "./errors";
import { collabKeys, type CollabQueryContext } from "./queries";
import type {
  CollabEnvelope,
  Iteration,
  IterationCreateInput,
  IterationTransitionInput,
  IterationUpdateInput,
  Release,
  ReleaseCreateInput,
  ReleaseMergeInput,
  ReleaseMergeResult,
  ReleaseTransitionInput,
  ReleaseUpdateInput,
} from "./types";
import type {
  StoryDispatchInput,
  StoryEnvelope,
  StoryInput,
  StoryLinkInput,
  StoryPatchInput,
} from "./schema";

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
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: [...collabKeys.iterations(tenantId), "list"] }),
        queryClient.invalidateQueries({ queryKey: collabKeys.executionIterations(tenantId) }),
      ]);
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
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: [...collabKeys.iterations(tenantId), "list"] }),
        queryClient.invalidateQueries({ queryKey: collabKeys.executionIterations(tenantId) }),
      ]);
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
        queryClient.invalidateQueries({ queryKey: collabKeys.executionReleases(tenantId) }),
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
        queryClient.invalidateQueries({ queryKey: collabKeys.executionReleases(tenantId) }),
      ]);
    },
  });
}

export function useMergeRelease(tenantId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (vars: { id: string; rev: number; input: ReleaseMergeInput }) =>
      collabExecutionApi.mergeRelease(vars.id, vars.input, vars.rev),
    onSuccess: (envelope, vars) => {
      // The merge endpoint updates the execution projection; refresh both the
      // execution lists and the release master views so gate hints stay true.
      queryClient.setQueryData<CollabEnvelope<ReleaseMergeResult>>(
        ["collab", tenantId, "execution", "release-merge", vars.id],
        envelope,
      );
      return Promise.all([
        queryClient.invalidateQueries({ queryKey: collabKeys.executionReleases(tenantId) }),
        queryClient.invalidateQueries({ queryKey: collabKeys.executionIterations(tenantId) }),
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "list"] }),
        queryClient.invalidateQueries({ queryKey: [...collabKeys.releases(tenantId), "parents"] }),
      ]);
    },
  });
}

function useStoryCacheSync(ctx: CollabQueryContext, id?: string) {
  const qc = useQueryClient();
  const applyEnvelope = (envelope: StoryEnvelope, targetId?: string) => {
    const storyId = envelope.story.id || targetId;
    if (storyId) {
      qc.setQueryData(collabKeys.story(ctx, storyId), envelope);
    }
    void qc.invalidateQueries({ queryKey: collabKeys.stories(ctx) });
  };
  const invalidate = () => {
    if (id) void qc.invalidateQueries({ queryKey: collabKeys.story(ctx, id) });
    void qc.invalidateQueries({ queryKey: collabKeys.stories(ctx) });
  };
  const refreshOnDenied = (error: unknown) => {
    if (isPermissionError(error)) invalidate();
  };
  return { qc, applyEnvelope, invalidate, refreshOnDenied };
}

export function useCreateStory(ctx: CollabQueryContext) {
  const { applyEnvelope, invalidate, refreshOnDenied, qc } = useStoryCacheSync(ctx);
  return useMutation({
    mutationFn: (input: StoryInput) => collabStoriesApi.create(input),
    onSuccess: (envelope) => {
      applyEnvelope(envelope);
      void qc.invalidateQueries({ queryKey: collabKeys.all(ctx) });
    },
    onError: (error) => {
      refreshOnDenied(error);
      invalidate();
    },
  });
}

export function useUpdateStory(ctx: CollabQueryContext, id: string) {
  const { applyEnvelope, invalidate, refreshOnDenied } = useStoryCacheSync(ctx, id);
  return useMutation({
    mutationFn: (variables: { input: StoryPatchInput; rev: number }) =>
      collabStoriesApi.update(id, variables.input, variables.rev),
    onSuccess: (envelope) => applyEnvelope(envelope, id),
    onError: (error) => {
      refreshOnDenied(error);
      invalidate();
    },
  });
}

export function useArchiveStory(ctx: CollabQueryContext, id: string) {
  const { qc, invalidate, refreshOnDenied } = useStoryCacheSync(ctx, id);
  return useMutation({
    mutationFn: (variables: { rev: number }) => collabStoriesApi.archive(id, variables.rev),
    onSuccess: () => {
      qc.removeQueries({ queryKey: collabKeys.story(ctx, id) });
      void qc.invalidateQueries({ queryKey: collabKeys.stories(ctx) });
    },
    onError: (error) => {
      refreshOnDenied(error);
      invalidate();
    },
  });
}

export function useLinkStory(ctx: CollabQueryContext, id: string) {
  const { applyEnvelope, invalidate, refreshOnDenied } = useStoryCacheSync(ctx, id);
  return useMutation({
    mutationFn: (variables: { input: StoryLinkInput; rev: number }) =>
      collabStoriesApi.link(id, variables.input, variables.rev),
    onSuccess: (envelope) => applyEnvelope(envelope, id),
    onError: (error) => {
      refreshOnDenied(error);
      invalidate();
    },
  });
}

export function useDispatchStory(ctx: CollabQueryContext, id: string) {
  const { applyEnvelope, invalidate, refreshOnDenied } = useStoryCacheSync(ctx, id);
  return useMutation({
    mutationFn: (variables: { input: StoryDispatchInput; rev: number }) =>
      collabStoriesApi.dispatch(id, variables.input, variables.rev),
    onSuccess: (envelope) => applyEnvelope(envelope, id),
    onError: (error) => {
      refreshOnDenied(error);
      invalidate();
    },
  });
}
