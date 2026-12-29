"use client";

import * as React from "react";
import { Layers } from "@multica/ui/icons";
import {
  COLLAB_NAV_DESTINATIONS,
  activeCollabDestination,
  type CollabNavDestination,
} from "@multica/core/collab/nav";
import { useWorkspaceSlug } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink, useOptionalNavigation } from "../navigation";
import { CollapsedNavTrigger } from "../layout/page-header";
import {
  PANEL_ROW_CLASS,
  PanelBody,
  PanelHeader,
  panelRowAnchor,
  panelRowStateClass,
} from "../layout/panel-nav";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function useCollabLabel() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (key: string) => {
      const lang = i18n as unknown as LooseI18n;
      const value = lang.t(key, { ns: "collab" });
      return typeof value === "string" && value.length > 0 && value !== key ? value : key;
    },
    [i18n],
  );
}

/**
 * Shared collab navigation entry and shell frame for Web and Desktop.
 *
 * Collaboration destinations are registered here once and shared by the app
 * rail, the V1 sidebar and the collab sub-navigation. Entries never depend on
 * the member's role: each destination carries the permission key its slice
 * evaluates from authoritative API metadata, and the slice page owns the
 * resulting allow/deny state.
 */

function useCollabSlug(): string {
  const contextSlug = useWorkspaceSlug();
  const pathname = useOptionalNavigation()?.pathname ?? "";
  const pathSlug = pathname.split("/").filter(Boolean)[0] ?? "";
  return contextSlug || pathSlug;
}

function useActiveCollabKey(): string | null {
  const pathname = useOptionalNavigation()?.pathname ?? "";
  return activeCollabDestination(pathname)?.key ?? null;
}

/**
 * Destination row inside the collab area. `data-permission` lives only on
 * these slice links; the top-level AppRail/V1Sidebar space entry represents
 * the whole area and intentionally carries no permission metadata.
 */
function CollabDestinationLink({
  destination,
  slug,
  active,
  label,
  icon,
  className,
}: {
  destination: CollabNavDestination;
  slug: string;
  active: boolean;
  label: string;
  icon?: React.ReactNode;
  className: string;
}) {
  return (
    <AppLink
      href={destination.href(slug)}
      newTabTitle={label}
      data-collab-destination={destination.key}
      data-permission={destination.permissionKey}
      aria-current={active ? "page" : undefined}
      {...panelRowAnchor(active)}
      className={className}
    >
      {icon}
      <span className="min-w-0 flex-1 truncate">{label}</span>
    </AppLink>
  );
}

/** In-page tab strip shared by every collab route. */
export function CollabNav() {
  const { t } = useT("collab_t06");
  const label = useCollabLabel();
  const slug = useCollabSlug();
  const activeKey = useActiveCollabKey();
  if (!slug) return null;
  return (
    <nav
      aria-label={t(($) => $.nav.label)}
      data-slot="collab-nav"
      className="flex flex-wrap items-center gap-1 border-b border-border px-6 py-2"
    >
      {/* Collab pages draw their own top chrome instead of PageHeader, so they
          own the compact-layout nav trigger the shell would otherwise supply. */}
      <CollapsedNavTrigger />
      {COLLAB_NAV_DESTINATIONS.map((destination) => {
        const active = destination.key === activeKey;
        const destinationLabel = label(destination.labelKey);
        return (
          <CollabDestinationLink
            key={destination.key}
            destination={destination}
            slug={slug}
            active={active}
            label={destinationLabel}
            className={cn(
              "inline-flex h-8 items-center gap-2 rounded-nav-item px-2.5 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              active
                ? "bg-nav-item-active font-medium text-nav-item-active-foreground"
                : "text-muted-foreground hover:bg-nav-item-hover hover:text-nav-item-hover-foreground",
            )}
          />
        );
      })}
    </nav>
  );
}

/** The collab space panel shown in the classic app shell. */
export function CollabNavPanel() {
  const { t } = useT("collab_t06");
  const label = useCollabLabel();
  const slug = useCollabSlug();
  const activeKey = useActiveCollabKey();
  return (
    <>
      <PanelHeader title={t(($) => $.nav.label)} />
      <PanelBody>
        <ul className="space-y-px px-2 pt-1">
          {COLLAB_NAV_DESTINATIONS.map((destination) => {
            const active = destination.key === activeKey;
            return (
              <li key={destination.key}>
                <CollabDestinationLink
                  destination={destination}
                  slug={slug}
                  active={active}
                  label={label(destination.labelKey)}
                  icon={
                    <Layers
                      aria-hidden="true"
                      className={cn(
                        "size-[15px] shrink-0",
                        active ? "text-foreground" : "text-muted-foreground",
                      )}
                    />
                  }
                  className={cn(PANEL_ROW_CLASS, panelRowStateClass(active))}
                />
              </li>
            );
          })}
        </ul>
      </PanelBody>
    </>
  );
}

/** Frame shared by every collab subroute: collab sub-navigation over the page. */
export function CollabShell({ children }: { children: React.ReactNode }) {
  return (
    <div
      data-testid="collab-shell"
      className="flex h-full min-h-0 flex-col overflow-hidden bg-background"
    >
      <CollabNav />
      <div data-slot="collab-content" className="min-h-0 flex-1 overflow-y-auto">
        {children}
      </div>
    </div>
  );
}
