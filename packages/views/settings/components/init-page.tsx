"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { SlidersHorizontal } from "@multica/ui/icons";
import { prefersReducedMotion } from "@multica/core/appearance";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useAppShell } from "../../layout/app-shell-context";
import { ListColumn } from "../../layout/list-column";
import { useRestoredScrollRef } from "../../platform/scroll-restoration";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsHeaderContext,
  SettingsLoadError,
  SettingsTab,
  type SettingsHeaderSlots,
} from "./settings-layout";
import {
  renderSettingsTabContent,
  type ExtraSettingsTab,
} from "./settings-tab-content";
import { InitNavPanel, useInitMenuNavigation } from "./init-nav-panel";
import { ModelApiScopeProvider } from "./model-api-scope";
import { PageHeader } from "../../layout/page-header";
import { useT } from "../../i18n";

export interface InitPageProps {
  /** Device settings supplied by the desktop platform. */
  extraDeviceTabs?: ExtraSettingsTab[];
}

const FLASH_MS = 1600;
const ANCHOR_WAIT_MS = 1500;

export function InitPage({ extraDeviceTabs }: InitPageProps = {}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const {
    role,
    isLoading: roleLoading,
    isError: roleLoadError = false,
    isFetching: roleFetching = false,
    refetch: refetchRole,
  } = useCurrentMember(workspace?.id ?? "");
  const [roleRetrying, setRoleRetrying] = useState(false);
  const isGuest = role === "guest";
  const shell = useAppShell();
  const showOwnNav = !shell || shell.v1Enabled;
  const { active, location, href, modelApiAccess } = useInitMenuNavigation({
    isGuest,
    extraDeviceTabs,
  });

  // --- header & sticky mini-title on scroll ---------------------------------
  const [headerTrail, setHeaderTrail] = useState<HTMLElement | null>(null);
  const [headerMeta, setHeaderMeta] = useState<HTMLElement | null>(null);
  const [headerActions, setHeaderActions] = useState<HTMLElement | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
  const [scrolled, setScrolled] = useState(false);
  const headerSlots = useMemo<SettingsHeaderSlots>(
    () => ({
      trail: headerTrail,
      meta: headerMeta,
      actions: headerActions,
      onDetailChange: setDetailOpen,
    }),
    [headerTrail, headerMeta, headerActions],
  );

  // --- anchors & scroll restoration ----------------------------------------
  const contentRef = useRef<HTMLDivElement>(null);
  const contentKey = `${active.value}:${location.integration ?? ""}`;
  const restoreScrollRef = useRestoredScrollRef(`init:${contentKey}`);
  const attachContent = useCallback(
    (el: HTMLDivElement | null) => {
      contentRef.current = el;
      restoreScrollRef(el);
      setScrolled((el?.scrollTop ?? 0) > 28);
    },
    [restoreScrollRef],
  );
  useEffect(() => {
    const anchor = location.section;
    if (!anchor) return;
    let cancelled = false;
    let flashTimer: ReturnType<typeof setTimeout> | undefined;
    const startedAt = Date.now();
    const find = () => {
      if (cancelled) return;
      const target = contentRef.current?.querySelector<HTMLElement>(
        `[${SETTINGS_ANCHOR_ATTR}="${CSS.escape(anchor)}"]`,
      );
      if (!target) {
        if (Date.now() - startedAt < ANCHOR_WAIT_MS) {
          requestAnimationFrame(find);
        }
        return;
      }
      target.scrollIntoView?.({
        block: "center",
        behavior: prefersReducedMotion() ? "auto" : "smooth",
      });
      target.setAttribute("data-flash", "true");
      flashTimer = setTimeout(() => target.removeAttribute("data-flash"), FLASH_MS);
    };
    requestAnimationFrame(find);
    return () => {
      cancelled = true;
      if (flashTimer) clearTimeout(flashTimer);
    };
  }, [active.value, location.section]);

  const showTopChromeTitle = detailOpen || scrolled;

  return (
    <ModelApiScopeProvider
      surface="workspace"
      tenantId={null}
      access={modelApiAccess}
    >
    <div
      data-mc="init-page"
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background min-[901px]:flex-row"
    >
      {showOwnNav ? (
        <ListColumn
          width="nav"
          onToggle={null}
          className="hidden min-[901px]:flex"
        >
          <InitNavPanel extraDeviceTabs={extraDeviceTabs} />
        </ListColumn>
      ) : null}
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      <PageHeader
        className={cn(
          "transition-[border-color] duration-150 ease-ui-out motion-reduce:transition-none",
          showTopChromeTitle ? "border-surface-border" : "border-transparent",
        )}
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <SlidersHorizontal
            className="size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <h1 className="shrink-0 truncate text-body font-medium tracking-[-0.005em]">
            {t(($) => $.page.init.title)}
          </h1>
          <div className="flex min-w-0 flex-1 items-center gap-1.5 text-body font-medium">
            {detailOpen ? (
              <>
                <span aria-hidden="true" className="text-faint-foreground">
                  ›
                </span>
                <AppLink
                  href={href(active.value)}
                  className="truncate text-muted-foreground transition-colors duration-100 ease-ui-out hover:text-foreground motion-reduce:transition-none"
                >
                  {active.label}
                </AppLink>
                <span ref={setHeaderTrail} className="contents" />
              </>
            ) : (
              <span ref={setHeaderTrail} className="contents" />
            )}
          </div>
          <span ref={setHeaderMeta} className="contents" />
        </div>
        <div ref={setHeaderActions} className="flex shrink-0 items-center gap-2 empty:hidden" />
      </PageHeader>
      <div
        className="flex min-h-0 min-w-0 flex-1 flex-col bg-page-canvas"
        style={{ "--settings-column": active.wide ? "60rem" : "47.5rem" } as React.CSSProperties}
      >
        <SettingsHeaderContext.Provider value={headerSlots}>
          <div
            ref={attachContent}
            key={contentKey}
            data-tab-scroll-root={`init:${contentKey}`}
            onScroll={(event) => {
              const nextScrolled = event.currentTarget.scrollTop > 28;
              if (nextScrolled !== scrolled) setScrolled(nextScrolled);
            }}
            className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain [scrollbar-gutter:stable_both_edges]"
          >
            <div className="mx-auto w-full max-w-(--settings-column) px-4 pb-12 pt-3 sm:px-6 md:px-10 md:pb-14 md:pt-4">
              {active.scopeKey === "workspace" &&
              (roleLoadError || roleRetrying) ? (
                <SettingsTab title={active.label} scope="workspace">
                  <SettingsLoadError
                    message={t(($) => $.members.members_load_failed)}
                    retryLabel={t(($) => $.members.retry)}
                    retrying={roleFetching || roleRetrying}
                    onRetry={() => {
                      if (!refetchRole) return;
                      setRoleRetrying(true);
                      void refetchRole().finally(() => setRoleRetrying(false));
                    }}
                  />
                </SettingsTab>
              ) : roleLoading && active.scopeKey === "workspace" ? null : (
                renderSettingsTabContent(active.value, extraDeviceTabs)
              )}
            </div>
          </div>
        </SettingsHeaderContext.Provider>
      </div>
      </div>
    </div>
    </ModelApiScopeProvider>
  );
}
