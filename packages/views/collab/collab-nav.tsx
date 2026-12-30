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
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { useT } from "../i18n";
import { AppLink, useOptionalNavigation } from "../navigation";
import { useAppShell } from "../layout/app-shell-context";
import { ListColumn } from "../layout/list-column";
import { CollapsedNavTrigger } from "../layout/page-header";
import { CollapsedNavTriggerProvidedContext } from "../layout/collapsed-nav-trigger-context";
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
 * rail, the V1 sidebar and the collab first-level menu. Entries never depend
 * on the member's role: each destination carries the permission key its slice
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
      <span className="min-w-0 flex-1 break-words leading-snug">{label}</span>
    </AppLink>
  );
}

/**
 * Vertical first-level collaboration menu. It is the only collab destination
 * list: the shell renders it in the classic space panel, and in the V1 layout
 * as an in-page column (or the compact sheet's panel view).
 */
export function CollabNavPanel() {
  const { t } = useT("collab");
  const label = useCollabLabel();
  const slug = useCollabSlug();
  const activeKey = useActiveCollabKey();
  if (!slug) return null;
  return (
    <>
      <PanelHeader title={t(($) => $.nav.label)} />
      <PanelBody>
        <nav aria-label={t(($) => $.nav.label)} data-slot="collab-nav-panel">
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
        </nav>
      </PanelBody>
    </>
  );
}

/**
 * Frame shared by every collab subroute. The destination menu lives on the
 * left only; no duplicate horizontal list is rendered above the page.
 */
export function CollabShell({ children }: { children: React.ReactNode }) {
  const shell = useAppShell();
  const sidebar = useSidebarSafe();
  // In the classic shell the route's SpacePanel hosts CollabNavPanel outside
  // this frame. Under V1 (or standalone renders/tests) the shell owns the
  // in-page column so every destination stays reachable.
  const showOwnPanel = !shell || shell.v1Enabled;
  const showTrigger =
    !!sidebar &&
    !sidebar.hasExternalTrigger &&
    (sidebar.isCompact ||
      (!shell?.v1Enabled && !!shell?.hasPanel && sidebar.state === "collapsed"));
  const compactWrapperHidden = shell?.v1Enabled
    ? "min-[901px]:hidden"
    : sidebar?.isCompact
      ? "md:hidden"
      : undefined;
  return (
    <div
      data-testid="collab-shell"
      className="flex h-full min-h-0 overflow-hidden bg-background"
    >
      {showOwnPanel ? (
        <ListColumn
          width="nav"
          onToggle={null}
          className="hidden min-[901px]:flex"
        >
          <CollabNavPanel />
        </ListColumn>
      ) : null}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
        {showTrigger ? (
          <div
            data-slot="collab-compact-nav"
            className={cn("flex h-10 shrink-0 items-center px-3", compactWrapperHidden)}
          >
            <CollapsedNavTrigger />
          </div>
        ) : null}
        <div data-slot="collab-content" className="min-h-0 flex-1 overflow-y-auto">
          <CollapsedNavTriggerProvidedContext.Provider value={showTrigger}>
            {children}
          </CollapsedNavTriggerProvidedContext.Provider>
        </div>
      </div>
    </div>
  );
}
