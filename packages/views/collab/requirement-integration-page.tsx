"use client";

import * as React from "react";
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@multica/ui/components/ui/alert-dialog";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { RequirementWorkbenchPage } from "./t03/pages";
import { CollabRequirementRolesPage } from "./t04/requirement-roles-page";
import { CollabRequirementDetailPage } from "./t10/requirement-detail-page";
import {
  RequirementDraftGuardProvider,
  useRequirementDraftGuardRegistry,
  type RequirementDraftSlot,
} from "./requirement-draft-guard";

type RequirementTab = RequirementDraftSlot;

const TABS: readonly RequirementTab[] = ["detail", "workbench", "roles"];

function RequirementIntegration({ requirementId }: { requirementId: string }) {
  const { t } = useT("collab");
  const registry = useRequirementDraftGuardRegistry();
  const [tab, setTab] = React.useState<RequirementTab>("detail");
  const [pendingTab, setPendingTab] = React.useState<RequirementTab | null>(null);
  const [, refresh] = React.useState(0);

  React.useEffect(() => {
    if (!registry) return;
    return registry.subscribe(() => refresh((value) => value + 1));
  }, [registry]);

  const busy = registry?.isBusy(tab) ?? false;

  function requestTab(next: RequirementTab) {
    if (next === tab) return;
    if (registry?.isBusy(tab)) return;
    if (registry?.isDirty(tab)) {
      setPendingTab(next);
      return;
    }
    setTab(next);
  }

  function confirmDiscardAndSwitch() {
    const next = pendingTab;
    if (!next) return;
    registry?.discard(tab);
    setPendingTab(null);
    setTab(next);
  }

  return (
    <div data-testid="collab-requirement-integration" className="flex flex-col gap-4">
      <div
        role="tablist"
        aria-label={t(($) => $.requirementDetailTabs.detail)}
        className="flex flex-wrap items-center gap-1 border-b border-border px-6 py-2"
      >
        {TABS.map((key) => {
          const active = tab === key;
          return (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={active}
              disabled={busy && !active}
              data-tab={key}
              onClick={() => requestTab(key)}
              className={cn(
                "inline-flex h-8 items-center rounded-nav-item px-2.5 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-50",
                active
                  ? "bg-nav-item-active font-medium text-nav-item-active-foreground"
                  : "text-muted-foreground hover:bg-nav-item-hover hover:text-nav-item-hover-foreground",
              )}
            >
              {t(($) => $.requirementDetailTabs[key])}
            </button>
          );
        })}
      </div>
      {tab === "detail" ? (
        <CollabRequirementDetailPage key={requirementId} requirementId={requirementId} />
      ) : null}
      {tab === "workbench" ? (
        <RequirementWorkbenchPage key={requirementId} requirementId={requirementId} />
      ) : null}
      {tab === "roles" ? (
        <CollabRequirementRolesPage key={requirementId} requirementId={requirementId} />
      ) : null}
      <AlertDialog
        open={pendingTab !== null}
        onOpenChange={(open) => {
          if (!open) setPendingTab(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.requirementDetailTabs.unsavedSwitchTitle)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.requirementDetailTabs.unsavedSwitchDescription)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>
              {t(($) => $.requirementDetailTabs.keepEditing)}
            </AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={confirmDiscardAndSwitch}>
              {t(($) => $.requirementDetailTabs.discardAndSwitch)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/**
 * Unified requirement detail route: T-02b/T-10b detail (requirements, notes,
 * reviews, attachments, handover), T-03b workbench (baselines, changes,
 * reviews) and T-04b role assignees share the same `/collab/requirements/:id`
 * address. Keying by requirement id resets tab and drafts when navigating to
 * another requirement so input never leaks across objects.
 */
export function CollabRequirementIntegrationPage({
  requirementId,
}: {
  requirementId: string;
}) {
  return (
    <RequirementDraftGuardProvider>
      <RequirementIntegration key={requirementId} requirementId={requirementId} />
    </RequirementDraftGuardProvider>
  );
}
