"use client";

import { useMemo } from "react";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useQuery } from "@tanstack/react-query";
import {
  findInFlightHandoverForSubject,
  sameSubject,
  handoverListQueryOptions,
  type Handover,
  type HandoverScope,
  type SubjectRef,
} from "@multica/core/collab";

/**
 * Handover requests are workspace-scoped by default. The tenant id comes from
 * the workspace record (or the active tenant context when the workspace has
 * not loaded yet), because the v0.1 contract requires a concrete tenant scope
 * when creating a handover.
 */
export function useHandoverScope(
  projectId?: string | null,
): HandoverScope | null {
  const workspace = useCurrentWorkspace();
  const tenantContextId = useCurrentTenantId();
  const workspaceId = workspace?.id ?? null;
  const tenantId = workspace?.tenant_id ?? tenantContextId ?? null;
  return useMemo(() => {
    if (!workspaceId) return null;
    return {
      tenantId,
      workspaceId,
      projectId: projectId ?? null,
      kind: projectId ? "project" : "workspace",
    } satisfies HandoverScope;
  }, [workspaceId, tenantId, projectId]);
}

export function useHandoverActorId(): string | null {
  return useAuthStore((state) => state.user?.id ?? null);
}

export interface SubjectHandoverLock {
  handovers: Handover[];
  inFlight: Handover | null;
  isLocked: boolean;
  isLoading: boolean;
  isError: boolean;
  refetch: () => void;
}

/**
 * Reads the first handover list page and finds an in-flight handover for the
 * subject. Contract v0.1 has no server-side subject filter, so this scans the
 * loaded page (up to 100 records) and documents the limit in the delivery
 * report. Host pages use `isLocked` to disable state transitions, baseline
 * edits and receiver removal (P2-HO-02).
 */
export function useSubjectHandoverLock(
  scope: HandoverScope | null,
  subject: SubjectRef | null,
  options: { enabled?: boolean } = {},
): SubjectHandoverLock {
  const enabled = Boolean(scope && subject && (options.enabled ?? true));
  const fallbackScope: HandoverScope = {
    tenantId: scope?.tenantId ?? null,
    workspaceId: scope?.workspaceId ?? "__none__",
    projectId: scope?.projectId ?? null,
    kind: scope?.kind ?? "workspace",
  };
  const query = useQuery({
    ...handoverListQueryOptions(scope ?? fallbackScope, { limit: 100 }),
    enabled,
  });
  const handovers = useMemo(() => {
    const items = query.data?.items ?? [];
    return subject ? items.filter((item) => sameSubject(item, subject)) : [];
  }, [query.data, subject]);
  const inFlight = useMemo(() => {
    if (!subject || !scope) return null;
    return findInFlightHandoverForSubject(query.data?.items ?? [], subject);
  }, [query.data, subject, scope]);
  return {
    handovers,
    inFlight,
    isLocked: inFlight !== null,
    isLoading: enabled && query.isLoading,
    isError: enabled && query.isError,
    refetch: () => {
      void query.refetch();
    },
  };
}
