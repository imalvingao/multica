import { queryOptions } from "@tanstack/react-query";
import { collabStoriesApi } from "./api";
import type { StoryListParams } from "./schema";

/**
 * Collab cache scope: tenant, workspace, and project ids are part of every
 * query key so switching tenant/workspace never shows another context's
 * stories and late responses land under the context that requested them.
 */
export interface CollabQueryContext {
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
}

export function collabContextKey(ctx: CollabQueryContext = {}): string {
  return [ctx.tenantId ?? "", ctx.workspaceId ?? "", ctx.projectId ?? ""].join(":");
}

export const collabKeys = {
  all: (ctx: CollabQueryContext = {}) => ["collab", collabContextKey(ctx)] as const,
  stories: (ctx: CollabQueryContext = {}, params: StoryListParams = {}) =>
    ["collab", collabContextKey(ctx), "stories", params] as const,
  story: (ctx: CollabQueryContext = {}, id = "") =>
    ["collab", collabContextKey(ctx), "story", id] as const,
};

export function collabStoriesOptions(ctx: CollabQueryContext, params: StoryListParams) {
  return queryOptions({
    queryKey: collabKeys.stories(ctx, params),
    queryFn: () => collabStoriesApi.list(params),
    retry: false,
  });
}

export function collabStoryOptions(ctx: CollabQueryContext, id: string) {
  return queryOptions({
    queryKey: collabKeys.story(ctx, id),
    queryFn: () => collabStoriesApi.get(id),
    enabled: id.length > 0,
    retry: false,
  });
}
