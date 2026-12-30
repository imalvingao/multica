"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { CollabQueryContext } from "@multica/core/collab/t04/queries";
import {
  buildCollabScope,
  type CollabScope,
  type CollabScopeKind,
} from "@multica/core/collab/t04/schema";

export interface CollabPerson {
  id: string;
  name: string;
  email: string;
}

export interface CollabProjectOption {
  id: string;
  title: string;
  workspaceId: string;
}

export interface CollabViewContext {
  tenantId: string | null;
  workspaceId: string | null;
  workspaceName: string;
  workspaceSlug: string | null;
  people: CollabPerson[];
  peopleLoading: boolean;
  projects: CollabProjectOption[];
  queryContext: CollabQueryContext;
  personName: (id: string) => string;
  projectTitle: (id: string | null | undefined) => string | null;
  buildScope: (
    kind: CollabScopeKind,
    projectId?: string | null,
    workspaceId?: string | null,
  ) => CollabScope | null;
}

/**
 * Shared tenant / workspace / people / project context for the collab views.
 * The tenant comes from the active tenant store and the workspace from the
 * route slug, mirroring the rest of the workspace dashboard.
 */
export function useCollabViewContext(): CollabViewContext {
  const tenantId = useCurrentTenantId();
  const workspaceSlug = useWorkspaceSlug();
  const workspace = useCurrentWorkspace();
  const workspaceId = workspace?.id ?? null;

  const { data: members = [], isLoading: peopleLoading } = useQuery({
    ...memberListOptions(workspaceId ?? ""),
    enabled: Boolean(workspaceId),
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(workspaceId ?? ""),
    enabled: Boolean(workspaceId),
  });

  const people = React.useMemo<CollabPerson[]>(
    () =>
      members.map((member) => ({
        id: member.user_id,
        name: member.name || member.email || member.user_id,
        email: member.email || "",
      })),
    [members],
  );

  const projectsForWorkspace = React.useMemo<CollabProjectOption[]>(
    () =>
      projects
        .filter((project) => !workspaceId || project.workspace_id === workspaceId)
        .map((project) => ({
          id: project.id,
          title: project.title || project.id,
          workspaceId: project.workspace_id,
        })),
    [projects, workspaceId],
  );

  const personById = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const person of people) map.set(person.id, person.name);
    return map;
  }, [people]);

  const projectById = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const project of projectsForWorkspace) map.set(project.id, project.title);
    return map;
  }, [projectsForWorkspace]);

  const personName = React.useCallback(
    (id: string) => personById.get(id) ?? id,
    [personById],
  );

  const projectTitle = React.useCallback(
    (id: string | null | undefined) => (id ? (projectById.get(id) ?? null) : null),
    [projectById],
  );

  const buildScope = React.useCallback(
    (kind: CollabScopeKind, projectId?: string | null, selectedWorkspaceId?: string | null): CollabScope | null => {
      if (!tenantId) return null;
      if (kind === "tenant") {
        return buildCollabScope({ kind: "tenant", tenant_id: tenantId });
      }
      const targetWorkspaceId = selectedWorkspaceId || workspaceId;
      if (!targetWorkspaceId) return null;
      if (kind === "workspace") {
        return buildCollabScope({
          kind: "workspace",
          tenant_id: tenantId,
          workspace_id: targetWorkspaceId,
        });
      }
      if (!projectId) return null;
      const project = projectsForWorkspace.find((entry) => entry.id === projectId);
      if (!project && targetWorkspaceId === workspaceId) return null;
      return buildCollabScope({
        kind: "project",
        tenant_id: tenantId,
        workspace_id: targetWorkspaceId,
        project_id: projectId,
      });
    },
    [tenantId, workspaceId, projectsForWorkspace],
  );

  const queryContext = React.useMemo<CollabQueryContext>(
    () => ({ tenantId, workspaceId }),
    [tenantId, workspaceId],
  );

  return React.useMemo(
    () => ({
      tenantId,
      workspaceId,
      workspaceName: workspace?.name ?? "",
      workspaceSlug,
      people,
      peopleLoading,
      projects: projectsForWorkspace,
      queryContext,
      personName,
      projectTitle,
      buildScope,
    }),
    [
      tenantId,
      workspaceId,
      workspace,
      workspaceSlug,
      people,
      peopleLoading,
      projectsForWorkspace,
      queryContext,
      personName,
      projectTitle,
      buildScope,
    ],
  );
}
