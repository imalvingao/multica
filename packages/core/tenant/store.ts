import { createStore } from "zustand/vanilla";
import { useStore } from "zustand";
import type { QueryClient } from "@tanstack/react-query";
import { getApi } from "../api";
import { defaultStorage } from "../platform/storage";

/**
 * The active tenant (enterprise) context. Mirrors the workspace singleton in
 * `packages/core/platform/workspace-storage.ts`: the API client reads it to
 * stamp `X-Tenant-ID` on tenant-scoped requests, and switching it clears
 * every tenant-scoped query so the previous tenant's data never flashes.
 *
 * This is client state only (the durable "last used tenant" preference);
 * server data stays in TanStack Query, keyed by tenant id.
 */

const STORAGE_KEY = "multica_current_tenant_id";

function readPersistedTenantId(): string | null {
  if (typeof window === "undefined") return null;
  try {
    return defaultStorage.getItem(STORAGE_KEY);
  } catch {
    return null;
  }
}

function persistTenantId(tenantId: string | null) {
  if (typeof window === "undefined") return;
  try {
    if (tenantId) defaultStorage.setItem(STORAGE_KEY, tenantId);
    else defaultStorage.removeItem(STORAGE_KEY);
  } catch {
    // Storage can be unavailable (private mode / desktop sandbox). The in-memory
    // context still works for the current session.
  }
}

interface TenantContextState {
  currentTenantId: string | null;
  /** Bumped on every context switch; consumers can key effects on it. */
  generation: number;
  setCurrentTenantId: (tenantId: string | null) => void;
}

const initialTenantId = readPersistedTenantId();

export const tenantContextStore = createStore<TenantContextState>((set) => ({
  currentTenantId: initialTenantId,
  generation: 0,
  setCurrentTenantId: (tenantId) => {
    persistTenantId(tenantId);
    // Keep the API client's X-Tenant-ID header in lockstep with the store.
    // During tests / SSR boot the singleton may not be initialised yet.
    try {
      getApi().setTenantId(tenantId);
    } catch {
      // ApiClient not initialised yet; CoreProvider hydrates it on boot.
    }
    set((state) => ({
      currentTenantId: tenantId,
      generation: state.generation + 1,
    }));
  },
}));

export function getCurrentTenantId(): string | null {
  return tenantContextStore.getState().currentTenantId;
}

export function setCurrentTenantId(tenantId: string | null) {
  tenantContextStore.getState().setCurrentTenantId(tenantId);
}

export function useCurrentTenantId(): string | null {
  return useStore(tenantContextStore, (state) => state.currentTenantId);
}

export function useTenantGeneration(): number {
  return useStore(tenantContextStore, (state) => state.generation);
}

/** Query key prefix for every tenant-scoped cache entry. */
export function tenantQueryKey(tenantId: string | null | undefined) {
  return ["tenant", tenantId ?? "__none__"] as const;
}

/**
 * Switches the active tenant and reconciles the query cache.
 *
 * Tenant-scoped data from the previous tenant is removed (not merely
 * invalidated) so it can never render under the new tenant while refetching.
 * Workspace lists are tenant-filtered too, so they are dropped; the caller's
 * account-level caches stay. The server enforces access per request from
 * `X-Tenant-ID`; this only prevents cross-tenant client cache bleed.
 */
export function switchTenant(
  queryClient: QueryClient | undefined,
  tenantId: string | null,
) {
  const previous = getCurrentTenantId();
  if (previous === tenantId) return false;
  setCurrentTenantId(tenantId);
  if (queryClient) {
    queryClient.removeQueries({ queryKey: ["tenant"] });
    queryClient.removeQueries({ queryKey: ["workspaces"] });
    queryClient.removeQueries({ queryKey: ["invitations"] });
    // Search results and inbox summaries are tenant/workspace scoped.
    queryClient.removeQueries({ queryKey: ["search"] });
    queryClient.removeQueries({ queryKey: ["inbox"] });
  }
  return true;
}

/** Clears the tenant context (logout / session expiry). */
export function clearTenantContext() {
  tenantContextStore.getState().setCurrentTenantId(null);
}

/** Test-only reset. */
export function resetTenantContextForTests() {
  tenantContextStore.setState({ currentTenantId: null, generation: 0 });
  persistTenantId(null);
  try {
    getApi().setTenantId(null);
  } catch {
    // ApiClient not initialised.
  }
}
