"use client";

import { useQuery } from "@tanstack/react-query";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { projectListOptions } from "@multica/core/projects/queries";
import type { Workspace } from "@multica/core/types";
import type { CollabScopeKind } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import type { ScopeDraft } from "../context";
import { PermissionHint } from "./common";

/**
 * Explicit scope picker used on list and create pages. Creation always starts
 * from an explicit tenant/workspace/project choice; nothing is inferred from
 * the page route without showing it here.
 */
export function ScopeSelector({
  draft,
  onChange,
  tenantId,
  workspaces,
  disabled,
  locked,
  showCreateHint,
  children,
}: {
  draft: ScopeDraft;
  onChange: (next: ScopeDraft) => void;
  tenantId: string;
  workspaces: Workspace[];
  disabled?: boolean;
  locked?: boolean;
  showCreateHint?: boolean;
  children?: React.ReactNode;
}) {
  const { t } = useT("collab_t07");
  const { data: projects = [] } = useQuery({
    ...projectListOptions(draft.workspaceId),
    enabled: !!draft.workspaceId && !disabled,
  });

  const kindItems = [
    { value: "tenant", label: t(($) => $.scope.kind_tenant) },
    { value: "workspace", label: t(($) => $.scope.kind_workspace) },
    { value: "project", label: t(($) => $.scope.kind_project) },
  ];
  const workspaceItems = workspaces.map((w) => ({
    value: w.id,
    label: w.name ? `${w.name} (${w.slug})` : w.slug,
  }));
  const projectItems = projects.map((p) => ({ value: p.id, label: p.title || p.id }));
  const effectiveKind: CollabScopeKind = draft.kind;

  if (!tenantId) {
    return (
      <Alert>
        <AlertDescription>{t(($) => $.shell.tenant_required)}</AlertDescription>
      </Alert>
    );
  }

  return (
    <section className="flex flex-col gap-3 rounded-lg border border-border p-3" aria-label={t(($) => $.scope.title)}>
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex min-w-44 flex-col gap-1">
          <span className="text-caption text-muted-foreground">{t(($) => $.scope.kind)}</span>
          <Select
            items={kindItems}
            value={effectiveKind}
            disabled={disabled || locked}
            onValueChange={(value) => {
              const kind = String(value) as CollabScopeKind;
              if (kind === draft.kind) return;
              onChange({
                ...draft,
                kind,
                workspaceId: kind === "tenant" ? "" : draft.workspaceId,
                projectId: kind === "project" ? draft.projectId : "",
              });
            }}
          >
            <SelectTrigger className="w-48" aria-label={t(($) => $.scope.kind)} data-testid="scope-kind-select">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {kindItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        {effectiveKind !== "tenant" ? (
          <div className="flex min-w-52 flex-col gap-1">
            <span className="text-caption text-muted-foreground">{t(($) => $.scope.workspace)}</span>
            <Select
              items={workspaceItems}
              value={draft.workspaceId}
              disabled={disabled || locked || workspaceItems.length === 0}
              onValueChange={(value) =>
                onChange({ ...draft, workspaceId: String(value ?? ""), projectId: "" })
              }
            >
              <SelectTrigger className="w-60" aria-label={t(($) => $.scope.workspace)} data-testid="scope-workspace-select">
                <SelectValue placeholder={t(($) => $.scope.workspace_select)} />
              </SelectTrigger>
              <SelectContent>
                {workspaceItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        ) : null}

        {effectiveKind === "project" ? (
          <div className="flex min-w-52 flex-col gap-1">
            <span className="text-caption text-muted-foreground">{t(($) => $.scope.project)}</span>
            <Select
              items={projectItems}
              value={draft.projectId}
              disabled={disabled || locked || !draft.workspaceId || projectItems.length === 0}
              onValueChange={(value) => onChange({ ...draft, projectId: String(value ?? "") })}
            >
              <SelectTrigger className="w-60" aria-label={t(($) => $.scope.project)} data-testid="scope-project-select">
                <SelectValue placeholder={t(($) => $.scope.project_select)} />
              </SelectTrigger>
              <SelectContent>
                {projectItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        ) : null}

        {children ? <div className="ml-auto flex items-end gap-2">{children}</div> : null}
      </div>

      {locked ? (
        <Alert>
          <AlertDescription>{t(($) => $.scope.locked)}</AlertDescription>
        </Alert>
      ) : null}
      {showCreateHint ? <PermissionHint>{t(($) => $.permission.create_hint)}</PermissionHint> : null}
      {locked ? <PermissionHint>{t(($) => $.permission.scope_change_hint)}</PermissionHint> : null}
    </section>
  );
}
