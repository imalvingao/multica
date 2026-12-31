"use client";

import { useCallback, useMemo } from "react";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import { restrictToVerticalAxis } from "@dnd-kit/modifiers";
import {
  SortableContext,
  arrayMove,
  sortableKeyboardCoordinates,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS as DndCSS } from "@dnd-kit/utilities";
import { GripVertical, Lock, RotateCcw } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import {
  hasCustomInitMenuOrder,
  isInitSettingsTab,
  mergeVisibleInitOrder,
  resolveInitMenuOrder,
  useInitMenuOrderStore,
  type InitMenuGroupKey,
} from "@multica/core/navigation";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import {
  initHref,
  resolveSettingsLocation,
  type SettingsLocation,
} from "./settings-navigation";
import { AppLink, useNavigation } from "../../navigation";
import { PanelHeader } from "../../layout/panel-nav";
import { useSortableRow } from "../../layout/use-sortable-list";
import { useT } from "../../i18n";
import type { ModelApiAccess } from "./model-api-access";
import {
  useVisibleSettingsTabs,
  type InitSettingsGroupMeta,
  type SettingsTabMeta,
  type VisibleSettingsTab,
} from "./use-settings-tabs";

export interface InitMenuNavigationModel {
  orderedGroups: InitSettingsGroupMeta[];
  active: VisibleSettingsTab;
  location: SettingsLocation;
  href: (value: string) => string;
  modelApiAccess: ModelApiAccess;
}

/**
 * Shared Setup navigation state for the page content and its vertical panel:
 * visible tabs (role/flag/platform rules), saved drag order, active tab from
 * legacy-aware URL params, and href builder.
 */
export function useInitMenuNavigation({
  isGuest,
  extraDeviceTabs,
}: {
  isGuest: boolean;
  extraDeviceTabs?: readonly SettingsTabMeta[];
}): InitMenuNavigationModel {
  const navigation = useNavigation();
  const { initGroups, initTabs, initTabByValue, modelApiTab, modelApiAccess } =
    useVisibleSettingsTabs({
      isGuest,
      extraDeviceTabs,
    });
  const savedOrder = useInitMenuOrderStore((s) => s.order);
  const resolvedOrder = useMemo(
    () => resolveInitMenuOrder(savedOrder),
    [savedOrder],
  );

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
  // While capabilities are undecided the model API entry stays hidden from the
  // navigation, but a direct deep link keeps its pending shell mounted (the
  // panel renders a skeleton and sends no request). Resolved-but-denied deep
  // links fall back to the first visible tab.
  const pendingModelApi =
    hasInitLocation &&
    urlLocation.tab === "model-api" &&
    modelApiAccess.status === "loading";
  const active = pendingModelApi
    ? modelApiTab
    : (initTabByValue.get(candidate) ?? initTabs[0]!);
  const keepsLocation =
    hasInitLocation &&
    (urlLocation.tab !== "model-api" || active.value === "model-api");
  const location: SettingsLocation = keepsLocation
    ? urlLocation
    : { tab: active.value, section: null, integration: null };
  const href = (value: string) =>
    initHref(navigation.pathname, navigation.searchParams, value);

  return { orderedGroups, active, location, href, modelApiAccess };
}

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
        "flex items-center rounded-nav-item",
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
          "flex min-h-7 min-w-0 flex-1 items-center gap-2 rounded-nav-item px-2 py-1.5 text-label transition-colors duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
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
        <span className="min-w-0 flex-1 break-words">{item.label}</span>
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

/**
 * Vertical first-level Setup navigation: groups with their visible entries,
 * drag-to-reorder within each group, and reset to the default order.
 * Rendered in the classic space panel and in the V1 in-page column.
 */
export function InitNavPanel({
  extraDeviceTabs,
}: {
  extraDeviceTabs?: readonly SettingsTabMeta[];
}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const { role } = useCurrentMember(workspace?.id ?? "");
  const isMember = role === "member";
  const isGuest = role === "guest";
  const { orderedGroups, active, href } = useInitMenuNavigation({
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

  return (
    <>
      <PanelHeader title={t(($) => $.page.init.title)} />
      <nav
        aria-label={t(($) => $.page.init.title)}
        data-slot="init-nav"
        className="flex min-h-0 flex-1 flex-col"
      >
        <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain px-2 pt-1 pb-3">
          {orderedGroups.map((group) => {
            const headingId = `init-group-${group.key}`;
            const visibleIds = group.entries.map((entry) => entry.value);
            return (
              <section
                key={group.key}
                data-init-group={group.key}
                aria-labelledby={headingId}
                className="mb-4 last:mb-0"
              >
                <h2
                  id={headingId}
                  className="px-2 pt-1 pb-1 text-caption font-medium text-muted-foreground"
                >
                  {group.label}
                </h2>
                <DndContext
                  sensors={sensors}
                  collisionDetection={closestCenter}
                  modifiers={[restrictToVerticalAxis]}
                  onDragEnd={(event) => onDragEnd(group, event)}
                >
                  <SortableContext
                    items={visibleIds}
                    strategy={verticalListSortingStrategy}
                  >
                    <ul className="space-y-px">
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
        </div>
        <div className="shrink-0 border-t border-border px-2 py-2">
          <button
            type="button"
            data-slot="init-reset-order"
            disabled={!customOrder}
            onClick={resetOrder}
            className="flex h-8 w-full items-center gap-1.5 rounded-nav-item px-2.5 text-label text-muted-foreground transition-colors duration-150 ease-ui-out outline-none hover:bg-nav-item-hover hover:text-nav-item-hover-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40 motion-reduce:transition-none"
          >
            <RotateCcw className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="min-w-0 flex-1 break-words text-left">
              {t(($) => $.page.init.reset_order)}
            </span>
          </button>
        </div>
      </nav>
    </>
  );
}
