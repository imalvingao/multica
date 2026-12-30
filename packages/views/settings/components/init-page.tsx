"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import { restrictToHorizontalAxis } from "@dnd-kit/modifiers";
import {
  SortableContext,
  arrayMove,
  horizontalListSortingStrategy,
  sortableKeyboardCoordinates,
} from "@dnd-kit/sortable";
import { CSS as DndCSS } from "@dnd-kit/utilities";
import { GripVertical, Lock, RotateCcw, SlidersHorizontal } from "@multica/ui/icons";
import { prefersReducedMotion, useReducedMotion } from "@multica/core/appearance";
import {
  hasCustomInitMenuOrder,
  isInitSettingsTab,
  mergeVisibleInitOrder,
  resolveInitMenuOrder,
  useInitMenuOrderStore,
  type InitMenuGroupKey,
} from "@multica/core/navigation";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { cn } from "@multica/ui/lib/utils";
import {
  initHref,
  resolveSettingsLocation,
  type SettingsLocation,
} from "./settings-navigation";
import { AppLink, useNavigation } from "../../navigation";
import { useSortableRow } from "../../layout/use-sortable-list";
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
import {
  useVisibleSettingsTabs,
  type InitSettingsGroupMeta,
  type VisibleSettingsTab,
} from "./use-settings-tabs";
import { PageHeader } from "../../layout/page-header";
import { useT } from "../../i18n";

export interface InitPageProps {
  /** Device settings supplied by the desktop platform. */
  extraDeviceTabs?: ExtraSettingsTab[];
}

const FLASH_MS = 1600;
const ANCHOR_WAIT_MS = 1500;

function SortableInitTab({
  item,
  href,
  active,
  isMember,
  adminOnlyLabel,
  reorderLabel,
}: {
  item: VisibleSettingsTab;
  href: string;
  active: boolean;
  isMember: boolean;
  adminOnlyLabel: string;
  reorderLabel: string;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortableRow(item.value);
  const reduceMotion = useReducedMotion();
  return (
    <li
      ref={setNodeRef}
      data-init-tab={item.value}
      style={{
        transform: DndCSS.Translate.toString(transform),
        transition: reduceMotion ? undefined : transition,
      }}
      className={cn(
        "inline-flex items-center rounded-nav-item",
        isDragging && "z-10 bg-surface shadow-menu",
      )}
    >
      <button
        ref={setActivatorNodeRef}
        type="button"
        {...attributes}
        {...listeners}
        aria-label={reorderLabel}
        className="flex size-6 shrink-0 cursor-grab items-center justify-center rounded-nav-item text-faint-foreground outline-none hover:bg-nav-item-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring active:cursor-grabbing"
      >
        <GripVertical className="size-3.5" aria-hidden="true" />
      </button>
      <AppLink
        href={href}
        data-mc="nav-item"
        data-active={active ? "true" : "false"}
        aria-current={active ? "page" : undefined}
        className={cn(
          "inline-flex h-8 items-center gap-2 rounded-nav-item px-2.5 text-label transition-colors duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
          active
            ? "bg-nav-item-active font-medium text-nav-item-active-foreground"
            : "text-muted-foreground hover:bg-nav-item-hover hover:text-nav-item-hover-foreground",
        )}
      >
        <item.icon
          className={cn(
            "size-4 shrink-0",
            active ? "text-foreground" : "text-muted-foreground",
          )}
          aria-hidden="true"
        />
        <span className="min-w-0 truncate">{item.label}</span>
        {isMember && item.adminOnly ? (
          <Lock
            className="size-3 shrink-0 text-faint-foreground"
            aria-label={adminOnlyLabel}
          />
        ) : null}
      </AppLink>
    </li>
  );
}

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
  const isMember = role === "member";
  const isGuest = role === "guest";
  const navigation = useNavigation();
  const { initGroups, initTabs, initTabByValue } = useVisibleSettingsTabs({
    isGuest,
    extraDeviceTabs,
  });
  const savedOrder = useInitMenuOrderStore((s) => s.order);
  const setGroupOrder = useInitMenuOrderStore((s) => s.setGroupOrder);
  const resetOrder = useInitMenuOrderStore((s) => s.resetOrder);
  const resolvedOrder = useMemo(
    () => resolveInitMenuOrder(savedOrder),
    [savedOrder],
  );
  const customOrder = hasCustomInitMenuOrder(savedOrder);

  const orderedGroups = useMemo<InitSettingsGroupMeta[]>(
    () =>
      initGroups.map((group) => {
        const byValue = new Map(group.entries.map((entry) => [entry.value, entry]));
        return {
          ...group,
          entries: resolvedOrder[group.key]
            .map((value) => byValue.get(value))
            .filter((entry): entry is VisibleSettingsTab => entry !== undefined),
        };
      }),
    [initGroups, resolvedOrder],
  );

  const urlLocation = resolveSettingsLocation(navigation.searchParams);
  const hasInitLocation = isInitSettingsTab(urlLocation.tab);
  const fallbackTab = orderedGroups[0]?.entries[0]?.value ?? initTabs[0]?.value ?? "";
  const candidate = hasInitLocation ? urlLocation.tab : fallbackTab;
  const active = initTabByValue.get(candidate) ?? initTabs[0]!;
  const location: SettingsLocation = hasInitLocation
    ? urlLocation
    : { tab: active.value, section: null, integration: null };
  const href = (value: string) =>
    initHref(navigation.pathname, navigation.searchParams, value);

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  const onDragEnd = useCallback(
    (group: InitSettingsGroupMeta, { active: dragActive, over }: DragEndEvent) => {
      if (!over || dragActive.id === over.id) return;
      const visibleIds = group.entries.map((entry) => entry.value);
      const from = visibleIds.indexOf(String(dragActive.id));
      const to = visibleIds.indexOf(String(over.id));
      if (from === -1 || to === -1) return;
      const nextVisible = arrayMove(visibleIds, from, to);
      const merged = mergeVisibleInitOrder(
        resolvedOrder[group.key as InitMenuGroupKey],
        visibleIds,
        nextVisible,
      );
      setGroupOrder(group.key, merged);
    },
    [resolvedOrder, setGroupOrder],
  );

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
    <div
      data-mc="init-page"
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background"
    >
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
      <nav
        aria-label={t(($) => $.page.init.title)}
        data-slot="init-nav"
        className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b border-border bg-background px-4 py-2 sm:px-6"
      >
        {orderedGroups.map((group) => {
          const headingId = `init-group-${group.key}`;
          const visibleIds = group.entries.map((entry) => entry.value);
          return (
            <section
              key={group.key}
              data-init-group={group.key}
              aria-labelledby={headingId}
              className="flex min-w-0 flex-wrap items-center gap-2"
            >
              <h2
                id={headingId}
                className="shrink-0 text-caption font-medium text-muted-foreground"
              >
                {group.label}
              </h2>
              <DndContext
                sensors={sensors}
                collisionDetection={closestCenter}
                modifiers={[restrictToHorizontalAxis]}
                onDragEnd={(event) => onDragEnd(group, event)}
              >
                <SortableContext
                  items={visibleIds}
                  strategy={horizontalListSortingStrategy}
                >
                  <ul className="flex flex-wrap items-center gap-1">
                    {group.entries.map((item) => (
                      <SortableInitTab
                        key={item.value}
                        item={item}
                        href={href(item.value)}
                        active={active.value === item.value}
                        isMember={isMember}
                        adminOnlyLabel={t(($) => $.page.admin_only)}
                        reorderLabel={t(($) => $.page.init.reorder_item, {
                          name: item.label,
                        })}
                      />
                    ))}
                  </ul>
                </SortableContext>
              </DndContext>
            </section>
          );
        })}
        <button
          type="button"
          data-slot="init-reset-order"
          disabled={!customOrder}
          onClick={resetOrder}
          className="ms-auto inline-flex h-8 shrink-0 items-center gap-1.5 rounded-nav-item px-2.5 text-label text-muted-foreground transition-colors duration-150 ease-ui-out outline-none hover:bg-nav-item-hover hover:text-nav-item-hover-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40 motion-reduce:transition-none"
        >
          <RotateCcw className="size-3.5" aria-hidden="true" />
          <span>{t(($) => $.page.init.reset_order)}</span>
        </button>
      </nav>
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
  );
}
