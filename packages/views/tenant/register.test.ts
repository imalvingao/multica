import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  __clearSessionCleanupRegistryForTest,
  getRegisteredSessionCleanupNames,
  runSessionCleanupHandlers,
} from "@multica/core/platform/session-cleanup-registry";
import {
  TENANT_CONTEXT_STORAGE_KEY,
  getCurrentTenantId,
  resetTenantContextForTests,
  setCurrentTenantId,
} from "@multica/core/tenant/store";
import { getTenantMenuExtension, registerTenantMenuExtension } from "../extensions";
import { registerTenantViews } from "./register";
import { tenantMenuExtension } from "./menu";

beforeEach(() => {
  __clearSessionCleanupRegistryForTest();
  registerTenantMenuExtension(null);
  resetTenantContextForTests();
});

afterEach(() => {
  __clearSessionCleanupRegistryForTest();
  registerTenantMenuExtension(null);
  resetTenantContextForTests();
});

describe("registerTenantViews", () => {
  it("registers the tenant menu slots and the tenant session cleanup hook", () => {
    registerTenantViews();
    expect(getTenantMenuExtension()).toBe(tenantMenuExtension);
    expect(getRegisteredSessionCleanupNames()).toEqual(["tenant"]);
  });

  it("clears the tenant context when the registered hook runs", () => {
    const values: Record<string, string> = { [TENANT_CONTEXT_STORAGE_KEY]: "tenant-1" };
    const storage = {
      getItem: (key: string) => values[key] ?? null,
      setItem: (key: string, value: string) => {
        values[key] = value;
      },
      removeItem: (key: string) => {
        delete values[key];
      },
      keys: () => Object.keys(values),
    };
    setCurrentTenantId("tenant-1");
    registerTenantViews();

    runSessionCleanupHandlers({ queryClient: new QueryClient(), storage });

    expect(getCurrentTenantId()).toBeNull();
    expect(values[TENANT_CONTEXT_STORAGE_KEY]).toBeUndefined();
  });
});
