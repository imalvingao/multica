// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_STEPS,
  createSplitMockServer,
  hashSplitTree,
  loadSplitOfflineDraft,
  saveSplitOfflineDraft,
  setSplitDraftStorage,
  splitFixtureNodes,
  splitKeys,
  toEditableNodes,
  type MockSplitServer,
  type SplitQueryContext,
} from "@multica/core/collab/split";
import type { StorageAdapter } from "@multica/core/types/storage";
import type { Agent, MemberWithUser } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { SplitSidebarPanel, type SplitSidebarProps } from "./split-sidebar";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

const CONTEXT: SplitQueryContext = {
  tenantId: SPLIT_FIXTURE_IDS.tenant,
  workspaceId: SPLIT_FIXTURE_IDS.workspace,
  projectId: SPLIT_FIXTURE_IDS.project,
  userId: SPLIT_FIXTURE_IDS.user,
};

const SOURCE: SplitSidebarProps["source"] = {
  kind: "requirement",
  id: SPLIT_FIXTURE_IDS.requirement,
  title: "Project filtering requirement",
  code: "REQ-1",
};

const MEMBERS: MemberWithUser[] = [
  {
    id: "member-1",
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    user_id: SPLIT_FIXTURE_IDS.user,
    role: "member",
    created_at: "2026-01-01T00:00:00Z",
    name: "Ada Lovelace",
    email: "ada@example.test",
    avatar_url: null,
  },
];

function makeAgent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    name,
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent;
}

const AGENTS: Agent[] = [
  makeAgent(SPLIT_FIXTURE_IDS.agentEpic, "Epic Bot"),
  makeAgent(SPLIT_FIXTURE_IDS.agentStory, "Story Bot"),
  makeAgent(SPLIT_FIXTURE_IDS.agentIssue, "Issue Bot"),
];

function makeStorage(): StorageAdapter & { store: Map<string, string> } {
  const store = new Map<string, string>();
  return {
    store,
    getItem: (key) => store.get(key) ?? null,
    setItem: (key, value) => {
      store.set(key, value);
    },
    removeItem: (key) => {
      store.delete(key);
    },
    keys: () => [...store.keys()],
  };
}

function cloneNodes(nodes = splitFixtureNodes()) {
  return JSON.parse(JSON.stringify(nodes)) as ReturnType<typeof splitFixtureNodes>;
}

function installApi(server: MockSplitServer) {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
    listWorkspaces: async () => [
      {
        id: SPLIT_FIXTURE_IDS.workspace,
        slug: "acme",
        name: "Acme",
        tenant_id: SPLIT_FIXTURE_IDS.tenant,
        issue_prefix: "REQ",
      },
    ],
    listMembers: async () => MEMBERS,
    listAgents: async () => AGENTS,
  } as unknown as ApiClient);
}

function renderPanel(
  server: MockSplitServer,
  props: Partial<SplitSidebarProps> = {},
) {
  installApi(server);
  const onCommitted = vi.fn();
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">
        <SplitSidebarPanel
          open
          onOpenChange={() => {}}
          source={SOURCE}
          context={CONTEXT}
          retry={{ maxAttempts: 1 }}
          onCommitted={onCommitted}
          {...props}
        />
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { ...view, qc, onCommitted };
}

function requestsOf(
  server: MockSplitServer,
  method: string,
  suffix: string,
) {
  return server.requests.filter(
    (request) => request.method === method && request.path.includes(suffix),
  );
}

let storage: ReturnType<typeof makeStorage>;

beforeEach(() => {
  storage = makeStorage();
  setSplitDraftStorage(storage);
});

afterEach(() => {
  cleanup();
  setSplitDraftStorage(null);
  vi.clearAllMocks();
});

describe("SplitSidebarPanel", () => {
  it("shows server blockers and routes review/handover actions", async () => {
    const server = createSplitMockServer({
      allowed: false,
      blockers: [
        { code: "REVIEW_PENDING", field: "" },
        { code: "HANDOVER_PENDING", field: "" },
      ],
    });
    const onOpenReview = vi.fn();
    const onOpenHandover = vi.fn();
    renderPanel(server, { onOpenReview, onOpenHandover });

    const blockers = await screen.findByTestId("split-blockers");
    expect(within(blockers).getByTestId("split-blocker-REVIEW_PENDING").textContent).toContain(
      "has not passed review",
    );
    expect(
      within(blockers).getByTestId("split-blocker-HANDOVER_PENDING").textContent,
    ).toContain("Handover acceptance");
    expect(screen.queryByTestId("split-start-manual")).toBeNull();

    await userEvent.setup().click(
      within(blockers).getByRole("button", { name: "Open review" }),
    );
    expect(onOpenReview).toHaveBeenCalledTimes(1);
    await userEvent.setup().click(
      within(blockers).getByRole("button", { name: "Open handover" }),
    );
    expect(onOpenHandover).toHaveBeenCalledTimes(1);
  });

  it("starts manually, edits, saves a preview-only tree, confirms, and refreshes both caches", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    const { qc, onCommitted } = renderPanel(server);

    await pickEndpoint(user, /^Story$/);
    await user.click(await screen.findByTestId("split-start-manual"));
    await screen.findByTestId("split-tree-empty");
    expect(screen.getByTestId("split-status").textContent).toBe("In review");
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByTestId("split-validation-issues").textContent).toContain("Add at least one node");

    await user.click(screen.getByTestId("split-add-root"));
    await screen.findByTestId("split-node-e1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "New epic" },
    });

    await user.click(screen.getByTestId("split-add-child"));
    await screen.findByTestId("split-node-s1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "New story" },
    });

    await screen.findByTestId("split-validation-ok");
    expect(screen.getByTestId("split-diff-added").textContent).toContain("New epic");
    expect(screen.getByTestId("split-diff-added").textContent).toContain("New story");
    expect(screen.getByTestId("split-save-state").textContent).toBe("Unsaved changes");
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(false);

    await user.click(screen.getByTestId("split-save"));
    await waitFor(() => {
      expect(screen.getByTestId("split-save-state").textContent).toBe("Preview tree saved.");
    });
    const saveRequests = requestsOf(server, "PUT", "/tree");
    expect(saveRequests).toHaveLength(1);
    const saveEntry = saveRequests[0]!;
    expect(saveEntry.status).toBe(200);
    expect(saveEntry.ifMatch).toBe('"1"');
    expect(saveEntry.idempotencyKey).toMatch(/^[0-9a-f-]{36}$/i);
    expect(Object.keys(saveEntry.body as object).sort()).toEqual([
      "include_children",
      "nodes",
      "steps",
    ]);
    expect(JSON.stringify(saveEntry.body)).not.toContain("review_pending");
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes).toHaveLength(2);
    expect(server.createdObjects()).toHaveLength(0);

    qc.setQueryData(["collab", "requirements"], { items: [] });
    qc.setQueryData(["issues", SPLIT_FIXTURE_IDS.workspace, "list"], { items: [] });
    expect(qc.getQueryState(["collab", "requirements"])?.isInvalidated).toBe(false);
    expect(
      qc.getQueryState(["issues", SPLIT_FIXTURE_IDS.workspace, "list"])?.isInvalidated,
    ).toBe(false);

    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");
    expect(screen.getByTestId("split-result-s1")).toBeTruthy();
    expect(screen.getByTestId("split-status").textContent).toBe("Committed");
    expect(onCommitted).toHaveBeenCalledTimes(1);

    const confirmRequests = requestsOf(server, "POST", "/confirm");
    expect(confirmRequests).toHaveLength(1);
    const confirmEntry = confirmRequests[0]!;
    expect(confirmEntry.status).toBe(200);
    // Confirm must carry the post-save rev; the server rejects a missing If-Match.
    expect(confirmEntry.ifMatch).toBe('"2"');
    expect(Object.keys(confirmEntry.body as object).sort()).toEqual([
      "snapshot_hash",
      "tree_hash",
    ]);
    expect(JSON.stringify(confirmEntry.body)).not.toContain("New epic");

    const created = server.createdObjects();
    expect(created.map((item) => item.title).sort()).toEqual(["New epic", "New story"]);
    expect(created).toHaveLength(2);

    const audit = server.audit;
    expect(audit).toHaveLength(1);
    expect(audit[0]!.outcome).toBe("committed");
    expect(audit[0]!.actor).toBe(SPLIT_FIXTURE_IDS.user);
    expect(audit[0]!.batch_id).toBe(SPLIT_FIXTURE_IDS.batch);
    expect(audit[0]!.result_ids).toHaveLength(2);

    await waitFor(() => {
      expect(qc.getQueryState(["collab", "requirements"])?.isInvalidated).toBe(true);
      expect(
        qc.getQueryState(["issues", SPLIT_FIXTURE_IDS.workspace, "list"])?.isInvalidated,
      ).toBe(true);
    });
  });

  it("starts with agents, polls the generating batch, and stops polling at review", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);

    await user.click(await screen.findByTestId("split-start-agent"));
    await screen.findByTestId("split-polling");
    expect(screen.getByTestId("split-attempts").textContent).toContain("Running");

    const createRequests = requestsOf(server, "POST", "/batches");
    expect(createRequests).toHaveLength(1);
    const body = createRequests[0]!.body as {
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(body.steps).toEqual([SPLIT_FIXTURE_STEPS[0]]);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.status).toBe("generating");

    server.completeGeneration(SPLIT_FIXTURE_IDS.batch, splitFixtureNodes());

    await waitFor(
      () => {
        expect(screen.getByTestId("split-node-e1")).toBeTruthy();
      },
      { timeout: 6000 },
    );
    expect(screen.getByTestId("split-status").textContent).toBe("In review");
    expect(screen.queryByTestId("split-polling")).toBeNull();
    expect(screen.getByTestId("split-attempts").textContent).toContain("Succeeded");

    const pollCount = requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length;
    await new Promise((resolve) => setTimeout(resolve, 2300));
    expect(requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length).toBe(pollCount);
  }, 15000);

  it("stores a per-batch draft on offline save and retries with the same Idempotency-Key", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Offline edit" },
    });
    expect(screen.getByTestId("split-save-state").textContent).toBe("Unsaved changes");

    server.setOffline(true);
    await user.click(screen.getByTestId("split-save"));

    const banner = await screen.findByTestId("split-offline-banner");
    expect(banner.textContent).toContain("You are offline");
    expect(await screen.findByTestId("split-offline-changed")).toBeTruthy();
    const failedSave = requestsOf(server, "PUT", "/tree");
    expect(failedSave).toHaveLength(1);
    expect(failedSave[0]!.status).toBe(0);
    expect(failedSave[0]!.code).toBe("NETWORK");
    const key = failedSave[0]!.idempotencyKey;
    expect(key).toBeTruthy();

    const stored = loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch);
    expect(stored).not.toBeNull();
    expect(stored!.idempotencyKey).toBe(key);
    expect(stored!.rev).toBe(1);
    expect(stored!.nodes[0]!.fields.title).toBe("Offline edit");

    server.setOffline(false);
    await user.click(screen.getByTestId("split-offline-retry"));

    await waitFor(() => {
      expect(screen.queryByTestId("split-offline-banner")).toBeNull();
    });
    const saveRequests = requestsOf(server, "PUT", "/tree");
    expect(saveRequests).toHaveLength(2);
    expect(saveRequests[1]!.status).toBe(200);
    expect(saveRequests[1]!.idempotencyKey).toBe(key);
    expect(loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch)).toBeNull();
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.rev).toBe(2);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.title).toBe(
      "Offline edit",
    );
  });

  it("recovers a stale stored draft by restoring it or discarding it", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    const draftNodes = toEditableNodes(cloneNodes());
    draftNodes[0]!.fields.title = "Local draft epic";
    saveSplitOfflineDraft(CONTEXT, {
      batchId: SPLIT_FIXTURE_IDS.batch,
      rev: 2,
      treeHash: `server-${hashSplitTree(draftNodes, SPLIT_FIXTURE_MANUAL_STEPS, false)}`,
      nodes: draftNodes,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      includeChildren: false,
      idempotencyKey: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      savedAt: Date.UTC(2026, 11, 31, 8, 0, 0),
    });

    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-offline-banner");
    expect(screen.getByTestId("split-offline-stale").textContent).toContain("rev 1");
    expect(screen.getByTestId("split-offline-changed").textContent).toContain(
      "Local draft epic",
    );
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Project filtering",
    );

    await user.click(screen.getByTestId("split-offline-restore"));
    expect(screen.getByTestId("split-offline-restored").textContent).toBe("Draft restored.");
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Local draft epic",
    );

    await user.click(screen.getByTestId("split-offline-discard"));
    expect(screen.getByTestId("split-offline-discarded").textContent).toBe(
      "Draft discarded.",
    );
    expect(screen.queryByTestId("split-offline-banner")).toBeNull();
    expect(loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch)).toBeNull();
    expect(storage.store.size).toBe(0);
  });

  it("refreshes a revision conflict, preserves local edits, and compares before resubmitting", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Local edit" },
    });

    const newerNodes = cloneNodes();
    newerNodes[0]!.fields.title = "Server newer";
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      rev: 3,
      status: "review",
      nodes: newerNodes,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });

    await user.click(screen.getByTestId("split-save"));
    const conflict = await screen.findByTestId("split-conflict");
    expect(conflict.textContent).toContain("changed elsewhere");
    const failedSave = requestsOf(server, "PUT", "/tree")[0]!;
    expect(failedSave.status).toBe(409);
    expect(failedSave.code).toBe("REV_CONFLICT");

    await user.click(screen.getByTestId("split-conflict-refresh"));
    await waitFor(() => {
      expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
        "Server newer",
      );
    });
    expect(screen.queryByTestId("split-conflict")).toBeNull();
    const compare = screen.getByTestId("split-conflict-compare");
    expect(compare.textContent).toContain("Local edit");
    expect(compare.textContent).toContain("Server newer");
    expect(within(compare).getByTestId("split-conflict-diff-edited").textContent).toContain(
      "Server newer → Local edit",
    );
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(true);

    await user.click(screen.getByTestId("split-conflict-keep-local"));
    expect(screen.queryByTestId("split-conflict-compare")).toBeNull();
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Local edit",
    );
    expect(screen.getByTestId("split-save-state").textContent).toBe("Unsaved changes");

    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");
    const saves = requestsOf(server, "PUT", "/tree");
    expect(saves).toHaveLength(2);
    expect(saves[1]!.ifMatch).toBe('"3"');
    expect(saves[1]!.status).toBe(200);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.title).toBe(
      "Local edit",
    );
  });

  it("lets the user discard local edits after refreshing a revision conflict", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Local edit" },
    });
    const newerNodes = cloneNodes();
    newerNodes[0]!.fields.title = "Server newer";
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      rev: 3,
      status: "review",
      nodes: newerNodes,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    await user.click(screen.getByTestId("split-save"));
    await screen.findByTestId("split-conflict");
    await user.click(screen.getByTestId("split-conflict-refresh"));
    await screen.findByTestId("split-conflict-compare");

    await user.click(screen.getByTestId("split-conflict-use-server"));
    expect(screen.queryByTestId("split-conflict-compare")).toBeNull();
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Server newer",
    );
    expect(screen.getByTestId("split-save-state").textContent).toBe("Preview tree saved.");

    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(1);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.title).toBe(
      "Server newer",
    );
  });

  it("does not compare client hashes with server tree hashes, and keeps drafts fresh by rev", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      treeHash: (nodes, steps, includeChildren) =>
        `custom-server-${hashSplitTree(nodes, steps, includeChildren)}`,
    });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    const seeded = server.getBatch(SPLIT_FIXTURE_IDS.batch)!;
    expect(seeded.tree_hash.startsWith("custom-server-")).toBe(true);
    expect(seeded.tree_hash).not.toBe(
      hashSplitTree(toEditableNodes(seeded.nodes), seeded.steps, seeded.include_children),
    );

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Offline server hash" },
    });
    server.setOffline(true);
    await user.click(screen.getByTestId("split-save"));
    await screen.findByTestId("split-offline-banner");
    expect(screen.queryByTestId("split-offline-stale")).toBeNull();
    const failedSave = requestsOf(server, "PUT", "/tree")[0]!;
    const key = failedSave.idempotencyKey;
    const stored = loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch);
    expect(stored?.rev).toBe(seeded.rev);
    expect(stored?.treeHash).toBe(seeded.tree_hash);
    expect(stored?.treeHash).not.toBe(
      hashSplitTree(stored!.nodes, stored!.steps, stored!.includeChildren),
    );

    server.setOffline(false);
    await user.click(screen.getByTestId("split-offline-retry"));
    await waitFor(() => {
      expect(screen.queryByTestId("split-offline-banner")).toBeNull();
      expect(screen.getByTestId("split-save-state").textContent).toBe("Preview tree saved.");
    });
    const saveRequests = requestsOf(server, "PUT", "/tree");
    expect(saveRequests).toHaveLength(2);
    expect(saveRequests[1]!.idempotencyKey).toBe(key);
    const retried = server.getBatch(SPLIT_FIXTURE_IDS.batch)!;
    expect(retried.tree_hash.startsWith("custom-server-")).toBe(true);

    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(2);
    const confirmRequest = requestsOf(server, "POST", "/confirm")[0]!;
    expect(confirmRequest.body).toMatchObject({
      tree_hash: retried.tree_hash,
      snapshot_hash: seeded.snapshot_hash,
    });
  });

  it("rolls back the whole batch when the last link fails and retries under one key", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: SPLIT_FIXTURE_IDS.run,
          status: "succeeded",
          error_code: "",
        },
      ],
    });
    server.setFailNextConfirmLastLink(1);
    const { onCommitted } = renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    await user.click(screen.getByTestId("split-confirm"));

    await waitFor(() => {
      expect(requestsOf(server, "POST", "/confirm")).toHaveLength(1);
    });
    expect(server.createdObjects()).toHaveLength(0);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.status).toBe("review");
    expect(onCommitted).not.toHaveBeenCalled();
    const failedEntry = requestsOf(server, "POST", "/confirm")[0]!;
    expect(failedEntry.status).toBe(503);
    expect(failedEntry.code).toBe("PORT_UNAVAILABLE");
    const key = failedEntry.idempotencyKey;
    expect(key).toBeTruthy();
    expect(server.audit).toHaveLength(1);
    expect(server.audit[0]!.outcome).toBe("rolled_back");
    expect(server.audit[0]!.actor).toBe(SPLIT_FIXTURE_IDS.user);
    expect(server.audit[0]!.batch_id).toBe(SPLIT_FIXTURE_IDS.batch);
    expect(server.audit[0]!.idempotency_key).toBe(key);
    expect(server.audit[0]!.run_ids).toEqual([SPLIT_FIXTURE_IDS.run]);
    expect(server.audit[0]!.result_ids).toEqual([]);
    expect(screen.getByTestId("split-status").textContent).toBe("In review");

    await waitFor(() => {
      expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(false);
    });
    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");

    const confirmRequests = requestsOf(server, "POST", "/confirm");
    expect(confirmRequests).toHaveLength(2);
    expect(confirmRequests[1]!.status).toBe(200);
    expect(confirmRequests[1]!.idempotencyKey).toBe(key);
    expect(server.createdObjects()).toHaveLength(3);
    expect(onCommitted).toHaveBeenCalledTimes(1);
    expect(server.audit).toHaveLength(2);
    const committedAudit = server.audit[1]!;
    expect(committedAudit.outcome).toBe("committed");
    expect(committedAudit.idempotency_key).toBe(key);
    expect(committedAudit.actor).toBe(SPLIT_FIXTURE_IDS.user);
    expect(committedAudit.run_ids).toEqual([SPLIT_FIXTURE_IDS.run]);
    expect(committedAudit.result_ids).toHaveLength(3);
    expect(new Set(server.createdObjects().map((item) => item.id))).toEqual(
      new Set(committedAudit.result_ids),
    );
  });

  it("drops cached split batches on unmount while keeping host reads and the offline draft", async () => {
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
    });
    const draftNodes = toEditableNodes(cloneNodes());
    saveSplitOfflineDraft(CONTEXT, {
      batchId: SPLIT_FIXTURE_IDS.batch,
      rev: 1,
      treeHash: `server-${hashSplitTree(draftNodes, SPLIT_FIXTURE_MANUAL_STEPS, false)}`,
      nodes: draftNodes,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      includeChildren: false,
      idempotencyKey: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    });
    const { qc, unmount } = renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");
    const optionsKey = splitKeys.options(CONTEXT, "requirement", SPLIT_FIXTURE_IDS.requirement);
    const traceKey = [...splitKeys.trace(CONTEXT, "requirement", SPLIT_FIXTURE_IDS.requirement), ""] as const;
    qc.setQueryData(traceKey, { nodes: [], edges: [] });
    expect(qc.getQueryData(splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch))).toBeTruthy();
    expect(qc.getQueryData(optionsKey)).toBeTruthy();
    unmount();
    expect(qc.getQueryData(splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch))).toBeUndefined();
    expect(qc.getQueryData(optionsKey)).toBeTruthy();
    expect(qc.getQueryData(traceKey)).toEqual({ nodes: [], edges: [] });
    expect(loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch)).not.toBeNull();
  });

  async function pickStepAgent(
    user: ReturnType<typeof userEvent.setup>,
    kind: "epic" | "story" | "issue",
    optionName: RegExp,
  ) {
    await user.click(await screen.findByTestId(`split-step-agent-${kind}`));
    await user.click(await screen.findByRole("option", { name: optionName }));
  }

  async function pickEndpoint(
    user: ReturnType<typeof userEvent.setup>,
    optionName: RegExp,
  ) {
    await user.click(await screen.findByTestId("split-endpoint"));
    await user.click(await screen.findByRole("option", { name: optionName }));
  }

  it("lets the user switch agents per layer and sends the chosen steps", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);

    await pickEndpoint(user, /^Issue$/);
    await pickStepAgent(user, "epic", /Story Bot/);
    await pickStepAgent(user, "story", /Issue Bot/);
    await pickStepAgent(user, "issue", /Epic Bot/);
    await user.click(screen.getByTestId("split-start-agent"));

    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(body.steps).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentStory },
      { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
      { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
    ]);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.steps).toEqual(body.steps);
  });

  it("pauses later layers when a step switches to manual prefill", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);

    await pickEndpoint(user, /^Issue$/);
    await pickStepAgent(user, "story", /Manual prefill/);
    const issueSelect = screen.getByTestId("split-step-agent-issue") as HTMLButtonElement;
    expect(issueSelect.disabled).toBe(true);
    expect(screen.getByTestId("split-step-paused-hint")).toBeTruthy();
    expect((screen.getByTestId("split-start-agent") as HTMLButtonElement).disabled).toBe(false);

    await user.click(screen.getByTestId("split-start-agent"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(body.steps).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: null },
      { kind: "issue", agent_id: null },
    ]);
    // The batch completes the epic layer and stops at the manual layer.
    server.completeGenerationLayer(SPLIT_FIXTURE_IDS.batch, [splitFixtureNodes()[0]!]);
    await waitFor(
      () => {
        expect(screen.getByTestId("split-paused-notice")).toBeTruthy();
      },
      { timeout: 6000 },
    );
  });

  it("disables agent generation when every layer is manual but keeps manual start", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);
    await pickStepAgent(user, "epic", /Manual prefill/);
    expect((screen.getByTestId("split-start-agent") as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("No agent is configured; continue manually.")).toBeTruthy();
    await user.click(screen.getByTestId("split-start-manual"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(body.steps).toEqual([{ kind: "epic", agent_id: null }]);
  });

  it("keeps polling across generated layers with distinct agents and shows run links", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);
    await pickEndpoint(user, /^Issue$/);
    await user.click(await screen.findByTestId("split-start-agent"));
    await screen.findByTestId("split-polling");

    const created = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(created.steps.map((step) => step.agent_id)).toEqual([
      SPLIT_FIXTURE_IDS.agentEpic,
      SPLIT_FIXTURE_IDS.agentStory,
      SPLIT_FIXTURE_IDS.agentIssue,
    ]);

    const epic = { ...splitFixtureNodes()[0]!, local_id: "e1", fields: { ...splitFixtureNodes()[0]!.fields, title: "Epic one" } };
    const story = { ...splitFixtureNodes()[1]!, local_id: "s1", parent_local_id: "e1" };
    const issue = {
      ...splitFixtureNodes()[1]!,
      local_id: "i1",
      parent_local_id: "s1",
      kind: "issue" as const,
      fields: { ...splitFixtureNodes()[1]!.fields, title: "Main issue", type: null },
    };

    server.completeGenerationLayer(SPLIT_FIXTURE_IDS.batch, [epic]);
    await waitFor(
      () => {
        expect(screen.getByTestId("split-attempts").textContent).toContain("Succeeded");
      },
      { timeout: 12000 },
    );
    expect(screen.getByTestId("split-status").textContent).toBe("Generating");
    expect(screen.getByTestId("split-polling")).toBeTruthy();

    server.completeGenerationLayer(SPLIT_FIXTURE_IDS.batch, [story]);
    await waitFor(
      () => {
        expect(screen.getByTestId("split-run-link-issue-1")).toBeTruthy();
      },
      { timeout: 12000 },
    );
    expect(screen.getByTestId("split-status").textContent).toBe("Generating");

    server.completeGenerationLayer(SPLIT_FIXTURE_IDS.batch, [issue]);
    await waitFor(
      () => {
        expect(screen.getByTestId("split-node-i1")).toBeTruthy();
      },
      { timeout: 12000 },
    );
    expect(screen.getByTestId("split-status").textContent).toBe("In review");
    expect(screen.queryByTestId("split-polling")).toBeNull();

    const attemptList = screen.getByTestId("split-attempts");
    expect(within(attemptList).getByTestId("split-run-link-epic-1").getAttribute("href")).toBe(
      `/acme/agents/${SPLIT_FIXTURE_IDS.agentEpic}`,
    );
    expect(within(attemptList).getByTestId("split-run-link-story-1").getAttribute("href")).toBe(
      `/acme/agents/${SPLIT_FIXTURE_IDS.agentStory}`,
    );
    expect(within(attemptList).getByTestId("split-run-link-issue-1").getAttribute("href")).toBe(
      `/acme/agents/${SPLIT_FIXTURE_IDS.agentIssue}`,
    );
  }, 40000);

  it("shows the failure code and run link, stops polling, and retries with local edits preserved", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    const runId = "70000000-0000-4000-8000-000000000099";
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "failed",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_STEPS,
      attempts: [
        { step: "epic", attempt: 1, run_id: SPLIT_FIXTURE_IDS.run, status: "succeeded", error_code: "" },
        { step: "story", attempt: 1, run_id: runId, status: "failed", error_code: "AGENT_INVALID_OUTPUT" },
      ],
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    const failed = await screen.findByTestId("split-generate-failed");
    expect(failed.textContent).toContain("AGENT_INVALID_OUTPUT");
    expect(failed.textContent).toContain("invalid output");
    expect(screen.getByTestId("split-failed-run-link").getAttribute("href")).toBe(
      `/acme/agents/${SPLIT_FIXTURE_IDS.agentStory}`,
    );
    expect(screen.getByTestId("split-run-link-story-1").getAttribute("href")).toBe(
      `/acme/agents/${SPLIT_FIXTURE_IDS.agentStory}`,
    );
    const pollCount = requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length;
    await new Promise((resolve) => setTimeout(resolve, 2200));
    expect(requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length).toBe(pollCount);

    // Edit the reviewed candidate, then retry the failed layer.
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Edited epic before retry" },
    });
    expect(screen.getByTestId("split-save-state").textContent).toContain("Unsaved");
    await user.click(screen.getByTestId("split-generate-story"));

    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    const put = requestsOf(server, "PUT", "/tree");
    expect(put).toHaveLength(1);
    const putBody = put[0]!.body as { nodes: Array<{ local_id: string; fields: { title: string } }> };
    expect(putBody.nodes.find((node) => node.local_id === "e1")?.fields.title).toBe(
      "Edited epic before retry",
    );
    const generateRequest = requestsOf(server, "POST", "/generate")[0]!;
    expect(generateRequest.ifMatch).toBe('"2"');
    const generateBody = generateRequest.body as {
      step: string;
      retry_of?: number;
    };
    expect(generateBody).toEqual({ step: "story", retry_of: 1 });
    // The save is sent before the generate request so reviewed content is kept.
    expect(server.requests.findIndex((request) => request.path.endsWith("/tree"))).toBeLessThan(
      server.requests.findIndex((request) => request.path.endsWith("/generate")),
    );
    await waitFor(() => {
      expect(screen.getByTestId("split-status").textContent).toBe("Generating");
    });
    expect(
      server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes.find((node) => node.local_id === "e1")
        ?.fields.title,
    ).toBe("Edited epic before retry");
  }, 15000);

  it("switches a failed layer to manual prefill while keeping edits", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "failed",
      nodes: splitFixtureNodes(),
      steps: SPLIT_FIXTURE_STEPS,
      attempts: [
        { step: "epic", attempt: 1, run_id: SPLIT_FIXTURE_IDS.run, status: "succeeded", error_code: "" },
        {
          step: "story",
          attempt: 1,
          run_id: "70000000-0000-4000-8000-000000000098",
          status: "failed",
          error_code: "AGENT_TIMEOUT",
        },
      ],
    });
    renderPanel(server, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-generate-failed");
    expect(screen.getByTestId("split-generate-failed").textContent).toContain("timed out");
    // Edit the selected node (the first epic by default).
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Edited epic title" },
    });

    await user.click(screen.getByTestId("split-switch-manual"));
    await waitFor(() => {
      expect(requestsOf(server, "PUT", "/tree")).toHaveLength(1);
    });
    const putBody = requestsOf(server, "PUT", "/tree")[0]!.body as {
      nodes: Array<{ local_id: string; fields: { title: string } }>;
      steps: Array<{ kind: string; agent_id: string | null }>;
    };
    expect(putBody.nodes.find((node) => node.local_id === "e1")?.fields.title).toBe(
      "Edited epic title",
    );
    expect(putBody.steps).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: null },
      { kind: "issue", agent_id: null },
    ]);
    await waitFor(() => {
      expect(screen.getByTestId("split-status").textContent).toBe("In review");
    });
    expect(screen.queryByTestId("split-generate-failed")).toBeNull();
    expect(screen.getByTestId("split-paused-notice").textContent).toMatch(/story/i);
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Edited epic title",
    );
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.status).toBe("review");
  });

  it("cancels an active generation and keeps the batch for review", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer();
    renderPanel(server);
    await user.click(await screen.findByTestId("split-start-agent"));
    await screen.findByTestId("split-polling");
    expect(screen.getByTestId("split-run-link-epic-1")).toBeTruthy();

    await user.click(screen.getByTestId("split-cancel"));
    await waitFor(() => {
      expect(screen.getByTestId("split-status").textContent).toBe("In review");
    });
    expect(screen.queryByTestId("split-polling")).toBeNull();
    expect(screen.getByTestId("split-attempts").textContent).toContain("CANCELLED");
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.status).toBe("review");
    const cancelRequest = requestsOf(server, "POST", "/cancel")[0]!;
    expect(cancelRequest.ifMatch).toMatch(/^"\d+"$/);
    const afterCancel = requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length;
    await new Promise((resolve) => setTimeout(resolve, 2200));
    expect(requestsOf(server, "GET", SPLIT_FIXTURE_IDS.batch).length).toBe(afterCancel);
  }, 15000);
});
