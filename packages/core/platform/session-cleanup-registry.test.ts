// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { StorageAdapter } from "../types/storage";
import {
  __clearSessionCleanupRegistryForTest,
  getRegisteredSessionCleanupNames,
  registerSessionCleanup,
  runSessionCleanupHandlers,
} from "./session-cleanup-registry";

function makeStorage(): StorageAdapter {
  return {
    getItem: () => null,
    setItem: () => {},
    removeItem: () => {},
    keys: () => [],
  };
}

beforeEach(() => {
  __clearSessionCleanupRegistryForTest();
});

describe("session cleanup registry", () => {
  it("runs registered handlers with the cleanup context in registration order", () => {
    const calls: string[] = [];
    const storage = makeStorage();
    const queryClient = new QueryClient();
    registerSessionCleanup("first", (ctx) => {
      expect(ctx.queryClient).toBe(queryClient);
      expect(ctx.storage).toBe(storage);
      calls.push("first");
    });
    registerSessionCleanup("second", () => {
      calls.push("second");
    });

    expect(getRegisteredSessionCleanupNames()).toEqual(["first", "second"]);
    runSessionCleanupHandlers({ queryClient, storage });
    expect(calls).toEqual(["first", "second"]);
  });

  it("replaces a handler registered under the same name", () => {
    const oldHandler = vi.fn();
    const newHandler = vi.fn();
    registerSessionCleanup("tenant", oldHandler);
    registerSessionCleanup("tenant", newHandler);

    expect(getRegisteredSessionCleanupNames()).toEqual(["tenant"]);
    runSessionCleanupHandlers({ queryClient: new QueryClient(), storage: makeStorage() });
    expect(oldHandler).not.toHaveBeenCalled();
    expect(newHandler).toHaveBeenCalledOnce();
  });

  it("clears handlers for tests", () => {
    registerSessionCleanup("temp", vi.fn());
    __clearSessionCleanupRegistryForTest();
    expect(getRegisteredSessionCleanupNames()).toEqual([]);
  });
});
