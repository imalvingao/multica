import { queryOptions } from "@tanstack/react-query";
import type { CollabClient } from "./client";
import type {
  Baseline,
  ChangeRequest,
  CollabEvent,
  CollabRequirement,
  CollabScope,
  CollabTemplate,
  ReviewRecord,
} from "./types";

export interface CollabQueryContext {
  workspaceId: string;
  scope: CollabScope;
  /** Permission revision/version so permission changes invalidate caches. */
  permissionVersion?: string | number;
}

export function scopeKey(scope: CollabScope): string {
  return [scope.kind, scope.tenant_id, scope.workspace_id ?? "", scope.project_id ?? ""].join(":");
}

export const collabKeys = {
  all: (ctx: CollabQueryContext) => ["collab", ctx.workspaceId, scopeKey(ctx.scope), ctx.permissionVersion ?? 0] as const,
  requirement: (ctx: CollabQueryContext, requirementId: string) =>
    [...collabKeys.all(ctx), "requirement", requirementId] as const,
  reviews: (ctx: CollabQueryContext, requirementId: string) =>
    [...collabKeys.all(ctx), "reviews", requirementId] as const,
  baselines: (ctx: CollabQueryContext, requirementId?: string) =>
    [...collabKeys.all(ctx), "baselines", requirementId ?? "__all__"] as const,
  baseline: (ctx: CollabQueryContext, baselineId: string) =>
    [...collabKeys.all(ctx), "baseline", baselineId] as const,
  changes: (ctx: CollabQueryContext, requirementId?: string) =>
    [...collabKeys.all(ctx), "changes", requirementId ?? "__all__"] as const,
  change: (ctx: CollabQueryContext, changeId: string) =>
    [...collabKeys.all(ctx), "change", changeId] as const,
  events: (ctx: CollabQueryContext, requirementId?: string) =>
    [...collabKeys.all(ctx), "events", requirementId ?? "__all__"] as const,
  template: (ctx: CollabQueryContext, templateId: string) =>
    [...collabKeys.all(ctx), "template", templateId] as const,
};

export function collabRequirementOptions(client: CollabClient, ctx: CollabQueryContext, requirementId: string) {
  return queryOptions({
    queryKey: collabKeys.requirement(ctx, requirementId),
    queryFn: async (): Promise<CollabRequirement> => (await client.getRequirement(requirementId)).data,
    enabled: !!requirementId,
  });
}

export function collabTemplateOptions(client: CollabClient, ctx: CollabQueryContext, templateId: string) {
  return queryOptions({
    queryKey: collabKeys.template(ctx, templateId),
    queryFn: async (): Promise<CollabTemplate> => (await client.getTemplate(templateId)).data,
    enabled: !!templateId,
  });
}

export function collabReviewsOptions(client: CollabClient, ctx: CollabQueryContext, requirementId: string) {
  return queryOptions({
    queryKey: collabKeys.reviews(ctx, requirementId),
    queryFn: async (): Promise<ReviewRecord[]> => (await client.listReviews(requirementId)).items,
    enabled: !!requirementId,
  });
}

export function collabBaselinesOptions(
  client: CollabClient,
  ctx: CollabQueryContext,
  requirementId?: string,
  scopeOverride?: CollabScope,
) {
  const scopedCtx = scopeOverride ? { ...ctx, scope: scopeOverride } : ctx;
  return queryOptions({
    queryKey: collabKeys.baselines(scopedCtx, requirementId),
    queryFn: async (): Promise<Baseline[]> =>
      (await client.listBaselines({ requirementId, scope: scopedCtx.scope })).items,
  });
}

export function collabBaselineOptions(client: CollabClient, ctx: CollabQueryContext, baselineId: string) {
  return queryOptions({
    queryKey: collabKeys.baseline(ctx, baselineId),
    queryFn: async (): Promise<Baseline> => (await client.getBaseline(baselineId)).data,
    enabled: !!baselineId,
  });
}

export function collabChangesOptions(
  client: CollabClient,
  ctx: CollabQueryContext,
  requirementId?: string,
  scopeOverride?: CollabScope,
) {
  const scopedCtx = scopeOverride ? { ...ctx, scope: scopeOverride } : ctx;
  return queryOptions({
    queryKey: collabKeys.changes(scopedCtx, requirementId),
    queryFn: async (): Promise<ChangeRequest[]> =>
      (await client.listChanges({ requirementId, scope: scopedCtx.scope })).items,
  });
}

export function collabChangeOptions(client: CollabClient, ctx: CollabQueryContext, changeId: string) {
  return queryOptions({
    queryKey: collabKeys.change(ctx, changeId),
    queryFn: async (): Promise<ChangeRequest> => (await client.getChange(changeId)).data,
    enabled: !!changeId,
  });
}

export function collabEventsOptions(
  client: CollabClient,
  ctx: CollabQueryContext,
  requirementId?: string,
  scopeOverride?: CollabScope,
) {
  const scopedCtx = scopeOverride ? { ...ctx, scope: scopeOverride } : ctx;
  const entity = requirementId ? `requirement:${requirementId}` : undefined;
  return queryOptions({
    queryKey: collabKeys.events(scopedCtx, requirementId),
    queryFn: async (): Promise<CollabEvent[]> =>
      (await client.listEvents({ entity, scope: scopedCtx.scope })).items,
  });
}

export interface BaselineGate {
  blocked: boolean;
  current: Baseline | null;
  confirmed: Baseline[];
  latestDraft: Baseline | null;
}

/**
 * The R&D gate is derived from the baseline records: only a confirmed baseline
 * that is still current (not superseded) allows entering R&D. A draft or a
 * rejected change never opens the gate.
 */
export function deriveBaselineGate(baselines: Baseline[]): BaselineGate {
  const confirmed = baselines
    .filter((baseline) => baseline.state === "confirmed")
    .sort((a, b) => b.no - a.no);
  const current = confirmed[0] ?? null;
  const drafts = baselines.filter((baseline) => baseline.state === "draft").sort((a, b) => a.no - b.no);
  return {
    blocked: !current,
    current,
    confirmed,
    latestDraft: drafts[0] ?? null,
  };
}
