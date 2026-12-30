"use client";

import { useQuery } from "@tanstack/react-query";
import { Label } from "@multica/ui/components/ui/label";
import { cn } from "@multica/ui/lib/utils";
import {
  PICKER_DEFAULT_LIMIT,
  pickerPageQueryOptions,
  type PickerScopeKind,
} from "@multica/core/collab/pickers";
import { useT } from "../../i18n";
import { EntityPicker } from "./EntityPicker";

export interface ScopePickerValue {
  kind: PickerScopeKind;
  tenantId: string;
  workspaceId?: string;
  projectId?: string;
}

export interface ScopePickerProps {
  value: ScopePickerValue;
  onChange: (next: {
    kind: PickerScopeKind;
    tenantId: string;
    workspaceId: string;
    projectId: string;
  }) => void;
  disabled?: boolean;
  locked?: boolean;
  issues?: Partial<Record<"tenant" | "workspace" | "project", string>>;
  idPrefix?: string;
  /** Hide the tenant/workspace/project kind selector when the caller owns it. */
  showKind?: boolean;
  /** Accessible/visible label for the scope kind selector. */
  kindLabel?: string;
  className?: string;
}

const SELECT_CLASS =
  "h-8 w-full min-w-0 rounded-input border border-input bg-transparent px-2.5 py-1 text-title-sm outline-none transition-colors duration-150 ease-ui-out hover:border-ring/70 focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:bg-input/50 disabled:opacity-50 aria-invalid:border-destructive md:text-body dark:bg-input/30";

function ScopeFieldError({ message }: { message?: string }) {
  if (!message) return null;
  return (
    <p className="text-caption text-destructive" role="alert">
      {message}
    </p>
  );
}

/**
 * Cascading tenant → workspace → project picker. Every level is a searchable
 * picker over the caller's authorized directory; changing an upper level
 * resets the levels below it so no cross-scope combination can be submitted.
 */
export function ScopePicker({
  value,
  onChange,
  disabled = false,
  locked = false,
  issues,
  idPrefix = "collab-scope",
  showKind = true,
  kindLabel,
  className,
}: ScopePickerProps) {
  const { t } = useT("collab");
  const blocked = disabled || locked;
  const tenantId = value.tenantId ?? "";
  const workspaceId = value.workspaceId ?? "";
  const projectId = value.projectId ?? "";

  const tenantsQuery = useQuery({
    ...pickerPageQueryOptions({
      kind: "tenant",
      q: "",
      limit: PICKER_DEFAULT_LIMIT,
    }),
    enabled: !blocked,
    retry: false,
  });
  const tenantItems = tenantsQuery.data?.items ?? [];
  const lockedTenant = tenantItems.length === 1 ? tenantItems[0] : undefined;
  const tenantLocked = !!lockedTenant && lockedTenant.id === tenantId;

  const update = (patch: Partial<ScopePickerValue>) => {
    const nextKind = patch.kind ?? value.kind;
    const nextTenant = patch.tenantId ?? tenantId;
    const nextWorkspace =
      patch.workspaceId ?? (nextKind === "tenant" ? "" : workspaceId);
    const nextProject =
      patch.projectId ?? (nextKind === "project" ? projectId : "");
    onChange({
      kind: nextKind,
      tenantId: nextTenant,
      workspaceId: nextWorkspace,
      projectId: nextProject,
    });
  };

  return (
    <div className={cn("grid gap-3 md:grid-cols-2", className)}>
      {showKind ? (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-kind`}>
            {kindLabel ?? t(($) => $.pickers.scopeLabel)}
          </Label>
          <select
            id={`${idPrefix}-kind`}
            data-testid={`${idPrefix}-kind-select`}
            aria-label={kindLabel ?? t(($) => $.pickers.scopeLabel)}
            value={value.kind}
            disabled={blocked}
            className={SELECT_CLASS}
            onChange={(event) => {
              const kind = event.target.value as PickerScopeKind;
              if (kind === value.kind) return;
              update({
                kind,
                workspaceId: kind === "tenant" ? "" : workspaceId,
                projectId: kind === "project" ? projectId : "",
              });
            }}
          >
            <option value="tenant">{t(($) => $.pickers.tenant)}</option>
            <option value="workspace">{t(($) => $.pickers.workspace)}</option>
            <option value="project">{t(($) => $.pickers.project)}</option>
          </select>
        </div>
      ) : null}

      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-tenant`}>{t(($) => $.pickers.tenant)}</Label>
        {tenantLocked ? (
          <div
            id={`${idPrefix}-tenant`}
            aria-readonly="true"
            className={cn(SELECT_CLASS, "flex cursor-default items-center")}
          >
            {lockedTenant?.label}
          </div>
        ) : (
          <EntityPicker
            id={`${idPrefix}-tenant`}
            idPrefix={`${idPrefix}-tenant-picker`}
            kind="tenant"
            data-testid={`${idPrefix}-tenant-select`}
            value={tenantId ? { kind: "tenant", id: tenantId } : null}
            disabled={blocked}
            aria-invalid={issues?.tenant ? true : undefined}
            aria-label={t(($) => $.pickers.tenant)}
            placeholder={t(($) => $.pickers.tenantPlaceholder)}
            onChange={(next) => {
              const id = Array.isArray(next) ? next[0]?.id : next?.id;
              update({ tenantId: id ?? "", workspaceId: "", projectId: "" });
            }}
          />
        )}
        <ScopeFieldError message={issues?.tenant} />
      </div>

      {value.kind !== "tenant" ? (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-workspace`}>{t(($) => $.pickers.workspace)}</Label>
          <EntityPicker
            id={`${idPrefix}-workspace`}
            idPrefix={`${idPrefix}-workspace-picker`}
            kind="workspace"
            data-testid={`${idPrefix}-workspace-select`}
            scope={
              tenantId
                ? { kind: "workspace", tenantId }
                : null
            }
            value={workspaceId ? { kind: "workspace", id: workspaceId } : null}
            disabled={blocked || !tenantId}
            required
            aria-invalid={issues?.workspace ? true : undefined}
            aria-label={t(($) => $.pickers.workspace)}
            placeholder={t(($) => $.pickers.workspacePlaceholder)}
            onChange={(next) => {
              const id = Array.isArray(next) ? next[0]?.id : next?.id;
              update({ workspaceId: id ?? "", projectId: "" });
            }}
          />
          <ScopeFieldError message={issues?.workspace} />
        </div>
      ) : null}

      {value.kind === "project" ? (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-project`}>{t(($) => $.pickers.project)}</Label>
          <EntityPicker
            id={`${idPrefix}-project`}
            idPrefix={`${idPrefix}-project-picker`}
            kind="project"
            data-testid={`${idPrefix}-project-select`}
            scope={
              tenantId && workspaceId
                ? { kind: "workspace", tenantId, workspaceId }
                : null
            }
            workspaceId={workspaceId || null}
            value={projectId ? { kind: "project", id: projectId } : null}
            disabled={blocked || !tenantId || !workspaceId}
            required
            aria-invalid={issues?.project ? true : undefined}
            aria-label={t(($) => $.pickers.project)}
            placeholder={t(($) => $.pickers.projectPlaceholder)}
            onChange={(next) => {
              const id = Array.isArray(next) ? next[0]?.id : next?.id;
              update({ projectId: id ?? "" });
            }}
          />
          <ScopeFieldError message={issues?.project} />
        </div>
      ) : null}
    </div>
  );
}
