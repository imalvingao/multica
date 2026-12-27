import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabStoriesApi } from "./api";
import { isPermissionError } from "./errors";
import { collabKeys, type CollabQueryContext } from "./queries";
import type {
  StoryDispatchInput,
  StoryEnvelope,
  StoryInput,
  StoryLinkInput,
  StoryPatchInput,
} from "./schema";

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
