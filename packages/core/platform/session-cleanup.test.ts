/**
 * @vitest-environment jsdom
 */
// jsdom rather than node: the cleanup writes an expiring `document.cookie`,
// and under node it would take the `typeof document === "undefined"` branch
// and pass without ever exercising that line.
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  registerDraftCleanup,
  __clearDraftCleanupRegistryForTest,
} from "../drafts/cleanup-registry";
import {
  __clearSessionCleanupRegistryForTest,
  getRegisteredSessionCleanupNames,
} from "./session-cleanup-registry";
import { registerTenantSessionCleanup } from "../tenant/session-cleanup";
import {
  TENANT_CONTEXT_STORAGE_KEY,
  getCurrentTenantId,
  resetTenantContextForTests,
  setCurrentTenantId,
} from "../tenant/store";
import { useSessionPromptStore } from "../session-prompt";
import { useGithubStarLocalStore } from "../star-prompt";
import type { StorageAdapter, Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { splitKeys } from "../collab/split/queries";
import { clearClientSessionData } from "./session-cleanup";

function makeStorage(
  initial: Record<string, string> = {},
): StorageAdapter & { snapshot: () => Record<string, string> } {
  const values = { ...initial };
  return {
    getItem: (key) => values[key] ?? null,
    setItem: (key, value) => {
      values[key] = value;
    },
    removeItem: (key) => {
      delete values[key];
    },
    keys: () => Object.keys(values),
    snapshot: () => ({ ...values }),
  };
}

beforeEach(() => {
  __clearDraftCleanupRegistryForTest();
  __clearSessionCleanupRegistryForTest();
  resetTenantContextForTests();
  registerTenantSessionCleanup();
  useSessionPromptStore.setState({ prompted: false, deckDealt: false, surveyPending: false, corner: null });
  document.cookie = "last_workspace_slug=acme; path=/";
});

describe("clearClientSessionData", () => {
  // The scenario this exists for: user A's session dies, the login form the
  // expiry lands on is used by B, and A and B share a workspace — so the
  // stale-tab validator that runs after login finds nothing to prune and
  // every one of these keys would otherwise still be A's.
  it("leaves nothing of the previous session for the next user to find", () => {
    const shared = "acme";
    const storage = makeStorage({
      // A workspace-scoped draft, through the registry.
      "multica_comment_drafts:acme": '{"issue-1":"A private draft"}',
      // A non-draft workspace-scoped key.
      "multica:chat:activeSessionId:acme": "session-1",
      // Desktop tab layout, whose paths carry slugs and issue ids.
      multica_tabs: '[{"path":"/acme/issues/secret-issue"}]',
      // Untouched: not owned by the session.
      multica_locale: "zh-Hans",
    });
    const resetInMemory = vi.fn();
    registerDraftCleanup({
      storageKey: "multica_comment_drafts",
      workspaceScoped: true,
      resetInMemory,
    });

    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.list(), [
      { id: "ws-1", slug: shared },
    ] as Workspace[]);
    queryClient.setQueryData(["issues", "ws-1"], [{ id: "issue-1" }]);
    useSessionPromptStore.setState({ prompted: true, deckDealt: true });
    useGithubStarLocalStore.getState().setStatus("starred");

    clearClientSessionData(queryClient, storage);

    // Persisted layer.
    expect(storage.snapshot()).toEqual({ multica_locale: "zh-Hans" });
    // Memory layer — a client-side login does not reload the page, so the
    // Zustand singleton would otherwise still hold A's draft.
    expect(resetInMemory).toHaveBeenCalledOnce();
    expect(useSessionPromptStore.getState()).toMatchObject({
      prompted: false,
      deckDealt: false,
    });
    expect(useGithubStarLocalStore.getState().status).toBeNull();
    // Server-state layer. Every query has staleTime: Infinity, so anything
    // left here would render for B and never refetch away.
    expect(queryClient.getQueryData(["issues", "ws-1"])).toBeUndefined();
    expect(queryClient.getQueryData(workspaceKeys.list())).toBeUndefined();
    expect(document.cookie).not.toContain("last_workspace_slug=acme");
  });

  it("clears every split query cache before the blanket cache wipe", () => {
    const storage = makeStorage();
    const queryClient = new QueryClient();
    const ctxA = { tenantId: "t1", workspaceId: "ws-1", projectId: null, userId: "u1", version: 1 };
    const ctxB = { tenantId: "t2", workspaceId: "ws-2", projectId: "p2", userId: "u2", version: 1 };
    queryClient.setQueryData(splitKeys.options(ctxA, "requirement", "req-1"), { allowed: true });
    queryClient.setQueryData(splitKeys.batch(ctxA, "batch-1"), { id: "batch-1", nodes: [] });
    queryClient.setQueryData(splitKeys.trace(ctxB, "story", "story-1"), { nodes: [] });
    queryClient.setQueryData(splitKeys.policy(ctxB, "tpl-1"), { rev: 1 });
    queryClient.setQueryData(splitKeys.trace(ctxB, "issue", "issue-1"), { nodes: [] });
    queryClient.setQueryData(splitKeys.options(ctxB, "story", "story-1", "issue-1"), { allowed: true });
    const removeSpy = vi.spyOn(queryClient, "removeQueries");

    clearClientSessionData(queryClient, storage);

    expect(removeSpy).toHaveBeenCalledWith({ queryKey: splitKeys.root });
    expect(queryClient.getQueryCache().findAll({ queryKey: splitKeys.root })).toHaveLength(0);
  });

  it("clears the active tenant context and persisted tenant id through the registered hook", () => {
    const storage = makeStorage({ [TENANT_CONTEXT_STORAGE_KEY]: "tenant-old" });
    setCurrentTenantId("tenant-old");
    expect(getCurrentTenantId()).toBe("tenant-old");
    expect(getRegisteredSessionCleanupNames()).toEqual(["tenant"]);
    const queryClient = new QueryClient();

    clearClientSessionData(queryClient, storage);

    expect(getCurrentTenantId()).toBeNull();
    expect(storage.snapshot()[TENANT_CONTEXT_STORAGE_KEY]).toBeUndefined();
  });

  it("clears every workspace the session had, not just the active one", () => {
    const storage = makeStorage({
      "multica_navigation:acme": "1",
      "multica_navigation:globex": "2",
    });
    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.list(), [
      { id: "ws-1", slug: "acme" },
      { id: "ws-2", slug: "globex" },
    ] as Workspace[]);

    clearClientSessionData(queryClient, storage);

    expect(storage.snapshot()).toEqual({});
  });

  // Each in-memory reset is a Zustand setState, and persist middleware writes
  // the reset state straight back to storage under the still-active workspace
  // slug. Resetting AFTER the per-slug removal therefore resurrects the keys
  // just deleted — for the issue draft store, with the previous user's
  // lastAssignee inside.
  it("resets in-memory drafts before removing their persisted keys", () => {
    const storage = makeStorage({ "multica_issue_draft:acme": "A's draft" });
    registerDraftCleanup({
      storageKey: "multica_issue_draft",
      workspaceScoped: true,
      // Stands in for persist middleware writing the emptied store back out.
      resetInMemory: () =>
        storage.setItem("multica_issue_draft:acme", '{"lastAssignee":"A"}'),
    });
    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.list(), [
      { id: "ws-1", slug: "acme" },
    ] as Workspace[]);

    clearClientSessionData(queryClient, storage);

    expect(storage.snapshot()["multica_issue_draft:acme"]).toBeUndefined();
  });

  // A cold start rejected at the identity probe has an empty Query cache, so
  // there is no workspace list to read slugs from. Asserting only the global
  // `multica_tabs` here would pass while every per-workspace key survived —
  // the exact hole that let a stale-token launch leak A's drafts to B.
  it("clears workspace-scoped keys even with no workspace list to enumerate", () => {
    const storage = makeStorage({
      "multica_comment_drafts:acme": '{"issue-1":"A private draft"}',
      "multica:chat:activeSessionId:acme": "session-1",
      multica_tabs: "[]",
    });
    registerDraftCleanup({
      storageKey: "multica_comment_drafts",
      workspaceScoped: true,
      resetInMemory: vi.fn(),
    });
    const queryClient = new QueryClient();
    expect(queryClient.getQueryData(workspaceKeys.list())).toBeUndefined();

    clearClientSessionData(queryClient, storage);

    expect(storage.snapshot()).toEqual({});
  });
});
