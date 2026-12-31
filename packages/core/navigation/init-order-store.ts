"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";

/** Categories in the Setup (初始化) navigation. */
export type InitMenuGroupKey = "integrations" | "device" | "enterprise";

/** Default order of the Setup menu categories (new groups append last). */
export const INIT_MENU_GROUP_ORDER: readonly InitMenuGroupKey[] = [
  "integrations",
  "device",
  "enterprise",
];

/**
 * Environment configuration tabs aggregated under the Setup primary menu.
 * The default order groups integrations/access first and this-device tabs
 * second (voice input sits right after Daemon when both are available).
 */
export const INIT_MENU_INTEGRATION_TABS = [
  "code",
  "channels",
  "mcp",
  "plugins",
  "access",
] as const;

export const INIT_MENU_DEVICE_TABS = [
  "daemon",
  "voice-input",
  "storage",
  "updates",
] as const;

/** Enterprise-governance entries appended after the workspace/device groups. */
export const INIT_MENU_ENTERPRISE_TABS = ["model-api"] as const;

export const INIT_MENU_GROUP_TABS: Record<InitMenuGroupKey, readonly string[]> = {
  integrations: INIT_MENU_INTEGRATION_TABS,
  device: INIT_MENU_DEVICE_TABS,
  enterprise: INIT_MENU_ENTERPRISE_TABS,
};

const INIT_MENU_GROUP_KEYS = new Set<string>(INIT_MENU_GROUP_ORDER);

/** Every tab value that belongs to the Setup menu rather than Settings. */
export const INIT_SETTINGS_TAB_VALUES: ReadonlySet<string> = new Set([
  ...INIT_MENU_INTEGRATION_TABS,
  ...INIT_MENU_DEVICE_TABS,
  ...INIT_MENU_ENTERPRISE_TABS,
]);

export function isInitSettingsTab(value: string | null | undefined): boolean {
  return typeof value === "string" && INIT_SETTINGS_TAB_VALUES.has(value);
}

export function isInitMenuGroupKey(value: unknown): value is InitMenuGroupKey {
  return typeof value === "string" && INIT_MENU_GROUP_KEYS.has(value);
}

/**
 * The tabs of one category in the user's order. Unknown and repeated ids are
 * dropped; a tab missing from a saved order (for example one just shipped) is
 * placed right after the tab it follows by default.
 */
export function resolveInitGroupOrder(
  group: InitMenuGroupKey,
  saved: readonly unknown[] | null | undefined,
): string[] {
  const defaults = INIT_MENU_GROUP_TABS[group];
  if (!Array.isArray(saved)) return [...defaults];
  const valid = new Set(defaults);
  const order = [...new Set(saved)].filter(
    (id): id is string => typeof id === "string" && valid.has(id),
  );
  defaults.forEach((id, i) => {
    if (order.includes(id)) return;
    const previous = i === 0 ? -1 : order.indexOf(defaults[i - 1]!);
    order.splice(previous + 1, 0, id);
  });
  return order;
}

export interface InitMenuOrder {
  integrations: string[] | null;
  device: string[] | null;
}

const EMPTY_ORDER: InitMenuOrder = { integrations: null, device: null };

/** Concrete order for both categories, applying any saved user order. */
export function resolveInitMenuOrder(
  saved: InitMenuOrder | null | undefined,
): Record<InitMenuGroupKey, string[]> {
  return {
    integrations: resolveInitGroupOrder("integrations", saved?.integrations),
    device: resolveInitGroupOrder("device", saved?.device),
    enterprise: resolveInitGroupOrder("enterprise", null),
  };
}

/** Whether the user saved a custom order for at least one category. */
export function hasCustomInitMenuOrder(
  order: InitMenuOrder | null | undefined,
): boolean {
  return order?.integrations != null || order?.device != null;
}

function isDefaultGroupOrder(group: InitMenuGroupKey, order: readonly string[]): boolean {
  const defaults = INIT_MENU_GROUP_TABS[group];
  return order.length === defaults.length && order.every((id, i) => id === defaults[i]);
}

/**
 * Reorder the visible tabs while keeping hidden tabs (feature-flagged or
 * platform-specific ones) in their saved slots.
 */
export function mergeVisibleInitOrder(
  currentOrder: readonly string[],
  visibleIds: readonly string[],
  nextVisibleOrder: readonly string[],
): string[] {
  if (nextVisibleOrder.length !== visibleIds.length) return [...currentOrder];
  const visible = new Set(visibleIds);
  let index = 0;
  return currentOrder.map((id) => (visible.has(id) ? nextVisibleOrder[index++]! : id));
}

interface InitMenuOrderState {
  /** Each category stays null until the user reorders, so defaults can evolve. */
  order: InitMenuOrder;
  setGroupOrder: (group: InitMenuGroupKey, ids: readonly string[]) => void;
  resetOrder: () => void;
}

/** This device's Setup menu order, shared by every workspace. */
export const useInitMenuOrderStore = create<InitMenuOrderState>()(
  persist(
    (set) => ({
      order: EMPTY_ORDER,
      setGroupOrder: (group, ids) => {
        if (group === "enterprise") return;
        const order = resolveInitGroupOrder(group, ids);
        set((state) => ({
          order: {
            ...state.order,
            [group]: isDefaultGroupOrder(group, order) ? null : order,
          },
        }));
      },
      resetOrder: () => set({ order: EMPTY_ORDER }),
    }),
    {
      name: "multica_init_menu_order",
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({ order: state.order }),
      merge: (persisted, current) => {
        const saved = (persisted as { order?: Partial<InitMenuOrder> } | undefined)?.order;
        const normalize = (group: InitMenuGroupKey, value: unknown): string[] | null => {
          if (!Array.isArray(value)) return null;
          const order = resolveInitGroupOrder(group, value);
          return isDefaultGroupOrder(group, order) ? null : order;
        };
        return {
          ...current,
          order: {
            integrations: normalize("integrations", saved?.integrations),
            device: normalize("device", saved?.device),
          },
        };
      },
    },
  ),
);
