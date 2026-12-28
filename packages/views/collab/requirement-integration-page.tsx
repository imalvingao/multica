"use client";

import * as React from "react";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { RequirementWorkbenchPage } from "./t03/pages";
import { CollabRequirementRolesPage } from "./t04/requirement-roles-page";
import { CollabRequirementDetailPage } from "./t10/requirement-detail-page";

type RequirementTab = "detail" | "workbench" | "roles";

const TABS: readonly RequirementTab[] = ["detail", "workbench", "roles"];

/**
 * Unified requirement detail route: T-02b/T-10b detail (requirements, notes,
 * reviews, attachments, handover), T-03b workbench (baselines, changes,
 * reviews) and T-04b role assignees share the same `/collab/requirements/:id`
 * address.
 */
export function CollabRequirementIntegrationPage({
  requirementId,
}: {
  requirementId: string;
}) {
  const { t } = useT("collab");
  const [tab, setTab] = React.useState<RequirementTab>("detail");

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
              data-tab={key}
              onClick={() => setTab(key)}
              className={cn(
                "inline-flex h-8 items-center rounded-nav-item px-2.5 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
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
        <CollabRequirementDetailPage requirementId={requirementId} />
      ) : null}
      {tab === "workbench" ? (
        <RequirementWorkbenchPage requirementId={requirementId} />
      ) : null}
      {tab === "roles" ? (
        <CollabRequirementRolesPage requirementId={requirementId} />
      ) : null}
    </div>
  );
}
