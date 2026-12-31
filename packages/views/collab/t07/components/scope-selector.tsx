"use client";

import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import type { Workspace } from "@multica/core/types";
import type { CollabScopeKind } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import { ScopePicker } from "../../pickers";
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
  void workspaces;

  if (!tenantId) {
    return (
      <Alert>
        <AlertDescription>{t(($) => $.shell.tenant_required)}</AlertDescription>
      </Alert>
    );
  }

  return (
    <section
      className="flex flex-col gap-3 rounded-lg border border-border p-3"
      aria-label={t(($) => $.scope.title)}
    >
      <div className="flex flex-col gap-3">
        <ScopePicker
          idPrefix="scope"
          value={{
            kind: draft.kind,
            tenantId: draft.tenantId || tenantId,
            workspaceId: draft.workspaceId,
            projectId: draft.projectId,
          }}
          onChange={(next) => {
            const kind = next.kind as CollabScopeKind;
            onChange({
              kind,
              tenantId: next.tenantId || tenantId,
              workspaceId: kind === "tenant" ? "" : next.workspaceId || "",
              projectId: kind === "project" ? next.projectId || "" : "",
            });
          }}
          disabled={disabled}
          locked={locked}
          showKind
        />
        {children ? <div className="flex flex-wrap items-end gap-2">{children}</div> : null}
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
