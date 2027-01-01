// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import {
  INIT_MENU_DEVICE_TABS,
  INIT_MENU_ENTERPRISE_TABS,
  INIT_MENU_INTEGRATION_TABS,
  hasCustomInitMenuOrder,
  mergeVisibleInitOrder,
  resolveInitGroupOrder,
  resolveInitMenuOrder,
  useInitMenuOrderStore,
} from "./init-order-store";

const STORAGE_KEY = "multica_init_menu_order";

beforeEach(() => {
  localStorage.clear();
  useInitMenuOrderStore.setState({
    order: { integrations: null, device: null },
  });
});

describe("resolveInitGroupOrder", () => {
  it("uses the default order until reordered", () => {
    expect(resolveInitGroupOrder("integrations", null)).toEqual([
      ...INIT_MENU_INTEGRATION_TABS,
    ]);
    expect(resolveInitGroupOrder("device", undefined)).toEqual([
      ...INIT_MENU_DEVICE_TABS,
    ]);
  });

  it("keeps a valid custom order, dropping unknown and repeated ids", () => {
    expect(
      resolveInitGroupOrder("integrations", [
        "access",
        "settings",
        "access",
        "code",
        3,
        "mcp",
      ]),
    ).toEqual(["access", "code", "channels", "mcp", "plugins"]);
  });

  it("inserts tabs missing from a saved order after their default neighbour", () => {
    expect(resolveInitGroupOrder("device", ["storage", "updates"])).toEqual([
      "daemon",
      "voice-input",
      "storage",
      "updates",
    ]);
  });

  it("resolves both groups from a saved menu order", () => {
    expect(resolveInitMenuOrder(null)).toEqual({
      integrations: [...INIT_MENU_INTEGRATION_TABS],
      device: [...INIT_MENU_DEVICE_TABS],
      enterprise: [...INIT_MENU_ENTERPRISE_TABS],
    });
  });
});

describe("mergeVisibleInitOrder", () => {
  it("reorders visible tabs while keeping hidden tabs in their saved slots", () => {
    expect(
      mergeVisibleInitOrder(
        ["code", "channels", "mcp", "plugins", "access"],
        ["code", "channels", "access"],
        ["access", "code", "channels"],
      ),
    ).toEqual(["access", "code", "mcp", "plugins", "channels"]);
  });

  it("ignores mismatched visible lists", () => {
    expect(
      mergeVisibleInitOrder(["code", "channels"], ["code", "channels"], ["code"]),
    ).toEqual(["code", "channels"]);
  });
});

describe("useInitMenuOrderStore", () => {
  it("persists a custom order and forgets it once back to default", async () => {
    useInitMenuOrderStore
      .getState()
      .setGroupOrder("integrations", ["code", "channels", "access", "mcp", "plugins"]);
    expect(useInitMenuOrderStore.getState().order.integrations).toEqual([
      "code",
      "channels",
      "access",
      "mcp",
      "plugins",
    ]);
    expect(hasCustomInitMenuOrder(useInitMenuOrderStore.getState().order)).toBe(true);
    const persisted = localStorage.getItem(STORAGE_KEY);
    expect(persisted).toContain("access");

    // A simulated reload rehydrates the saved order. Keep the stored snapshot
    // aside because persist writes the cleared in-memory state too.
    useInitMenuOrderStore.setState({
      order: { integrations: null, device: null },
    });
    localStorage.setItem(STORAGE_KEY, persisted!);
    await useInitMenuOrderStore.persist.rehydrate();
    expect(useInitMenuOrderStore.getState().order.integrations).toEqual([
      "code",
      "channels",
      "access",
      "mcp",
      "plugins",
    ]);

    // Returning to the default clears the stored custom order.
    useInitMenuOrderStore
      .getState()
      .setGroupOrder("integrations", [...INIT_MENU_INTEGRATION_TABS]);
    expect(useInitMenuOrderStore.getState().order.integrations).toBeNull();
  });

  it("normalizes persisted data and resets both groups", async () => {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        state: {
          order: {
            integrations: ["access", "code", "access", "nope"],
            device: "bad",
          },
        },
        version: 0,
      }),
    );
    await useInitMenuOrderStore.persist.rehydrate();
    expect(useInitMenuOrderStore.getState().order).toEqual({
      integrations: ["access", "code", "channels", "mcp", "plugins"],
      device: null,
    });

    useInitMenuOrderStore.getState().resetOrder();
    expect(useInitMenuOrderStore.getState().order).toEqual({
      integrations: null,
      device: null,
    });
  });
});
