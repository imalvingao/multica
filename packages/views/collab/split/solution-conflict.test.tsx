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
  createSplitMockServer,
  emptySplitNodeFields,
  saveSplitOfflineDraft,
  loadSplitOfflineDraft,
  setSplitDraftStorage,
  splitKeys,
  toEditableNodes,
  type MockSplitServer,
  type SplitNode,
  type SplitQueryContext,
} from "@multica/core/collab/split";
import type { Epic, SolutionVersion } from "@multica/core/collab/t08";
import type { Agent, MemberWithUser } from "@multica/core/types";
import type { StorageAdapter } from "@multica/core/types/storage";
import { renderWithI18n } from "../../test/i18n";
import { EpicSplitHost } from "./epic-split-host";
import { SplitSidebarPanel, type SplitSidebarProps } from "./split-sidebar";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "50000000-0000-4000-8000-000000000001" } };
  const hook = (select: (s: typeof state) => unknown) => select(state);
  return { useAuthStore: Object.assign(hook, { getState: () => state }) };
});

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "11000000-0000-4000-8000-000000000001",
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({
      id: "11000000-0000-4000-8000-000000000001",
      tenant_id: "10000000-0000-4000-8000-000000000001",
    }),
  };
});

const PRODUCT_V1 = "61000000-0000-4000-8000-000000000001";
const PRODUCT_V2 = "61000000-0000-4000-8000-000000000002";
const TECH_V1 = "62000000-0000-4000-8000-000000000001";
const TECH_V2 = "62000000-0000-4000-8000-000000000002";
const OLD_HASH = "3f7c9a2e5b1d4c8a9e6f0b2d4a8c1e7f3b5d9a0c2e4f6b8d1a3c5e7f9b0d2a4c";
const NEW_HASH = "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b";
const EPIC_ID = "82000000-0000-4000-8000-000000000001";

const CONTEXT: SplitQueryContext = {
  tenantId: SPLIT_FIXTURE_IDS.tenant,
  workspaceId: SPLIT_FIXTURE_IDS.workspace,
  projectId: SPLIT_FIXTURE_IDS.project,
  userId: SPLIT_FIXTURE_IDS.user,
};

const EPIC_STEPS = [
  { kind: "story" as const, agent_id: null },
  { kind: "issue" as const, agent_id: null },
];

const EPIC: Epic = {
  id: EPIC_ID,
  rev: 3,
  code: "EP-7",
  title: "Checkout epic",
  state: "active",
  baselineId: SPLIT_FIXTURE_IDS.baseline,
  requirementId: SPLIT_FIXTURE_IDS.requirement,
  requirementTitle: "Checkout requirement",
  ownerId: SPLIT_FIXTURE_IDS.user,
  followers: [],
  progress: null,
  createdAt: "2026-01-01T00:00:00Z",
  updatedAt: "2026-01-02T00:00:00Z",
  archivedAt: null,
  allowedActions: null,
};

function solution(
  id: string,
  type: "product" | "tech",
  no: string,
  active: boolean,
  stale = false,
): SolutionVersion {
  return {
    id,
    rev: 1,
    epicId: EPIC_ID,
    type,
    no,
    tag: "",
    reason: "",
    fileId: null,
    fileName: null,
    fileContentType: null,
    fileSize: null,
    active,
    state: active ? "active" : "inactive",
    stale,
    staleReason: stale ? "Superseded by the active version" : null,
    activatedBy: null,
    activatedAt: null,
  } as SolutionVersion;
}

const SOLUTIONS_V1 = [
  solution(PRODUCT_V1, "product", "P1", true),
  solution(TECH_V1, "tech", "T1", true),
];
const SOLUTIONS_V2 = [
  solution(PRODUCT_V1, "product", "P1", false, true),
  solution(PRODUCT_V2, "product", "P2", true),
  solution(TECH_V1, "tech", "T1", false, true),
  solution(TECH_V2, "tech", "T2", true),
];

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

const AGENTS: Agent[] = [
  {
    id: SPLIT_FIXTURE_IDS.agentEpic,
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    name: "Epic Bot",
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent,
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

function epicServer(): MockSplitServer {
  const server = createSplitMockServer({
    snapshotHash: OLD_HASH,
    steps: [
      { kind: "story", default_agent_id: null, manual_allowed: true },
      { kind: "issue", default_agent_id: null, manual_allowed: true },
    ],
    prefill: {
      ...emptySplitNodeFields(),
      title: "Checkout epic",
      solution_refs: [PRODUCT_V1, TECH_V1],
    },
    existing: [],
  });
  return server;
}

function rotateSnapshot(server: MockSplitServer) {
  const options = server.getOptions();
  server.setOptions({
    snapshot_hash: NEW_HASH,
    prefill: { ...options.prefill, solution_refs: [PRODUCT_V2, TECH_V2] },
  });
}

function storyNode(
  localId: string,
  title: string,
  type: "user_story" | "enabler_story",
  solutionRefs: string[],
): SplitNode {
  return {
    local_id: localId,
    parent_local_id: null,
    kind: "story",
    reason: "",
    fields: {
      ...emptySplitNodeFields(),
      title,
      type,
      solution_refs: solutionRefs,
    },
  };
}

function seedEpicBatch(server: MockSplitServer, nodes: SplitNode[] = [
  storyNode("s1", "User can check out", "user_story", [PRODUCT_V1, TECH_V1]),
  storyNode("s2", "Enable checkout storage", "enabler_story", [PRODUCT_V1]),
]) {
  server.seedBatch({
    id: SPLIT_FIXTURE_IDS.batch,
    status: "review",
    source: { kind: "epic", id: EPIC_ID, rev: 3 },
    steps: EPIC_STEPS,
    nodes,
    snapshot_hash: OLD_HASH,
  });
}

function renderSidebar(
  server: MockSplitServer,
  props: Partial<SplitSidebarProps> = {},
  solutions: SolutionVersion[] = SOLUTIONS_V1,
) {
  installApi(server);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const onCommitted = vi.fn();
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">
        <SplitSidebarPanel
          open
          onOpenChange={() => {}}
          source={{ kind: "epic", id: EPIC_ID, title: EPIC.title, code: "EP-7" }}
          context={CONTEXT}
          baselineLabel={SPLIT_FIXTURE_IDS.baseline}
          solutionVersions={solutions.map((s) => ({
            id: s.id,
            type: s.type,
            no: s.no,
            tag: s.tag,
            active: s.active,
            stale: s.stale,
            staleReason: s.staleReason,
            state: s.state,
          }))}
          solutionOptions={solutions.map((s) => ({
            id: s.id,
            name: `${s.type === "product" ? "Product" : "Tech"} ${s.no}`,
            disabled: !s.active,
          }))}
          retry={{ maxAttempts: 1 }}
          onCommitted={onCommitted}
          {...props}
        />
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { ...view, qc, onCommitted };
}

function requestsOf(server: MockSplitServer, method: string, suffix: string) {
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

describe("EpicSplitHost (epic detail entry)", () => {
  it("opens the split sidebar with the epic's locked solution versions and creates user + enabler stories bound to them", async () => {
    const user = userEvent.setup();
    const server = epicServer();
    installApi(server);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceSlugProvider slug="acme">
          <EpicSplitHost epic={EPIC} solutions={SOLUTIONS_V1} />
        </WorkspaceSlugProvider>
      </QueryClientProvider>,
    );

    const entry = await screen.findByTestId("epic-split-entry");
    expect(entry.textContent).toBe("Create stories with AI");
    await user.click(entry);

    const lock = await screen.findByTestId("split-solution-lock");
    expect(within(lock).getByTestId(`split-solution-lock-${PRODUCT_V1}`).textContent).toContain(
      "Product P1",
    );
    expect(within(lock).getByTestId(`split-solution-lock-${TECH_V1}`).textContent).toContain(
      "Tech T1",
    );
    expect(within(lock).getByTestId("split-solution-snapshot").textContent).toContain(
      OLD_HASH.slice(0, 12),
    );

    await user.click(await screen.findByTestId("split-start-manual"));
    await screen.findByTestId("split-tree-empty");

    // User story: new story node is pre-bound to the locked solution versions.
    await user.click(screen.getByTestId("split-add-root"));
    await screen.findByTestId("split-node-s1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "User can check out" },
    });
    await user.click(screen.getByTestId("split-type-select"));
    await user.click(await screen.findByRole("option", { name: "User story" }));
    expect(screen.getByRole("checkbox", { name: "Product P1" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tech T1" })).toBeChecked();

    // Enabler story: sibling also inherits the fixed solution bindings.
    await user.click(screen.getByTestId("split-add-sibling"));
    await screen.findByTestId("split-node-s2");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Enable checkout storage" },
    });
    await user.click(screen.getByTestId("split-type-select"));
    await user.click(await screen.findByRole("option", { name: "Enabler story" }));
    expect(screen.getByRole("checkbox", { name: "Product P1" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tech T1" })).toBeChecked();

    await user.click(screen.getByTestId("split-save"));
    await waitFor(() => {
      expect(screen.getByTestId("split-save-state").textContent).toBe("Preview tree saved.");
    });
    const savedBody = requestsOf(server, "PUT", "/tree")[0]!.body as {
      nodes: Array<{ fields: { title: string; type: string | null; solution_refs: string[] } }>;
    };
    expect(savedBody.nodes.map((node) => node.fields.title)).toEqual([
      "User can check out",
      "Enable checkout storage",
    ]);
    expect(savedBody.nodes.map((node) => node.fields.type)).toEqual([
      "user_story",
      "enabler_story",
    ]);
    expect(savedBody.nodes.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V1, TECH_V1],
      [PRODUCT_V1, TECH_V1],
    ]);

  });
});

describe("SplitSidebar epic snapshot conflict (AC2)", () => {
  it("shows the version-change diff with readable old refs, blocks confirm, and re-reviews onto the current snapshot", async () => {
    const user = userEvent.setup();
    const server = epicServer();
    seedEpicBatch(server);
    const oldDraftKey = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    saveSplitOfflineDraft(CONTEXT, {
      batchId: SPLIT_FIXTURE_IDS.batch,
      rev: 1,
      treeHash: "server-old",
      nodes: toEditableNodes([
        storyNode("s1", "User can check out", "user_story", [PRODUCT_V1, TECH_V1]),
      ]),
      steps: EPIC_STEPS,
      includeChildren: false,
      idempotencyKey: oldDraftKey,
      savedAt: Date.UTC(2026, 11, 31, 8, 0, 0),
    });

    // The epic activates new product + tech versions: snapshot hash changes.
    rotateSnapshot(server);

    const { qc } = renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);

    const conflict = await screen.findByTestId("split-solution-conflict");
    expect(conflict.textContent).toContain("Solution versions changed");
    expect(within(conflict).getByTestId("split-solution-change-solution-product").textContent).toContain(
      "Product solution: Product P1 (not current) → Product P2",
    );
    expect(within(conflict).getByTestId("split-solution-change-solution-tech").textContent).toContain(
      "Tech solution: Tech T1 (not current) → Tech T2",
    );

    // Old references remain readable in the compare panel.
    const oldRefs = within(conflict).getByTestId("split-solution-old-refs");
    expect(within(oldRefs).getByTestId(`split-old-ref-${PRODUCT_V1}`).textContent).toContain(
      "Product P1 (not current)",
    );
    expect(within(oldRefs).getByTestId(`split-old-ref-${TECH_V1}`).textContent).toContain(
      "Tech T1 (not current)",
    );
    expect(within(oldRefs).getByTestId(`split-old-ref-${PRODUCT_V1}`).textContent).toContain(
      "Superseded by the active version",
    );

    // The draft cannot be edited, saved or confirmed until re-reviewed.
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByTestId("split-save") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("split-solution-rereview") as HTMLButtonElement).disabled).toBe(true);

    await user.click(screen.getByTestId("split-solution-ack"));
    expect((screen.getByTestId("split-solution-rereview") as HTMLButtonElement).disabled).toBe(false);
    await user.click(screen.getByTestId("split-solution-rereview"));

    await waitFor(() => {
      expect(screen.queryByTestId("split-solution-conflict")).toBeNull();
    });
    const created = await screen.findByTestId("split-old-draft-kept");
    expect(created.textContent).toContain(SPLIT_FIXTURE_IDS.batch);

    const createRequests = requestsOf(server, "POST", "/batches");
    expect(createRequests).toHaveLength(1);
    expect([200, 201]).toContain(createRequests[0]!.status);
    expect(createRequests[0]!.body).toMatchObject({
      source: { kind: "epic", id: EPIC_ID },
      snapshot_hash: NEW_HASH,
      include_children: false,
    });
    expect(
      (createRequests[0]!.body as { steps: Array<{ kind: string }> }).steps.map((s) => s.kind),
    ).toEqual(["story", "issue"]);

    const putRequests = requestsOf(server, "PUT", "/tree");
    expect(putRequests).toHaveLength(1);
    expect(putRequests[0]!.status).toBe(200);
    const putNodes = (putRequests[0]!.body as { nodes: Array<{ fields: { title: string; type: string; solution_refs: string[] } }> }).nodes;
    expect(putNodes.map((node) => node.fields.title)).toEqual([
      "User can check out",
      "Enable checkout storage",
    ]);
    expect(putNodes.map((node) => node.fields.type)).toEqual(["user_story", "enabler_story"]);
    expect(putNodes.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V2, TECH_V2],
      [PRODUCT_V2, TECH_V2],
    ]);

    // The old local offline draft is cleared; the old server draft stays readable.
    expect(loadSplitOfflineDraft(CONTEXT, SPLIT_FIXTURE_IDS.batch)).toBeNull();
    const oldBatch = server.getBatch(SPLIT_FIXTURE_IDS.batch)!;
    expect(oldBatch.status).toBe("review");
    expect(oldBatch.snapshot_hash).toBe(OLD_HASH);
    expect(oldBatch.nodes.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V1, TECH_V1],
      [PRODUCT_V1],
    ]);

    // The new batch lives under the current snapshot and can be confirmed.
    const newBatchId = putRequests[0]!.path.split("/batches/")[1]!.split("/")[0]!;
    expect(newBatchId).not.toBe(SPLIT_FIXTURE_IDS.batch);
    const newBatch = server.getBatch(newBatchId)!;
    expect(newBatch.snapshot_hash).toBe(NEW_HASH);
    expect(newBatch.nodes.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V2, TECH_V2],
      [PRODUCT_V2, TECH_V2],
    ]);
    expect(
      qc.getQueryData(splitKeys.batch(CONTEXT, newBatchId)),
    ).toBeTruthy();
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(false);

    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-s1");
    expect(server.createdObjects().map((item) => item.title)).toEqual([
      "User can check out",
      "Enable checkout storage",
    ]);
    expect(server.getBatch(newBatchId)?.status).toBe("committed");
  });

  it("discards the stale draft and restarts while keeping the old server draft intact", async () => {
    const user = userEvent.setup();
    const server = epicServer();
    seedEpicBatch(server);
    rotateSnapshot(server);

    renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);
    await screen.findByTestId("split-solution-conflict");

    await user.click(screen.getByTestId("split-solution-discard"));
    await screen.findByTestId("split-start-manual");
    expect(screen.queryByTestId("split-solution-conflict")).toBeNull();
    expect(requestsOf(server, "POST", "/batches")).toHaveLength(0);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.status).toBe("review");
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.solution_refs).toEqual([
      PRODUCT_V1,
      TECH_V1,
    ]);
  });

  it("turns a 409 BASELINE_CHANGED response into the same conflict review", async () => {
    const user = userEvent.setup();
    const server = epicServer();
    seedEpicBatch(server);
    renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);

    await screen.findByTestId("split-node-s1");
    expect(screen.queryByTestId("split-solution-conflict")).toBeNull();

    // The server rotates the snapshot after the client loaded its options.
    rotateSnapshot(server);
    await user.click(screen.getByTestId("split-confirm"));

    const conflict = await screen.findByTestId("split-solution-conflict");
    expect(conflict.textContent).toContain("Solution versions changed");
    const confirmRequest = requestsOf(server, "POST", "/confirm")[0]!;
    expect(confirmRequest.status).toBe(409);
    expect(confirmRequest.code).toBe("BASELINE_CHANGED");
    expect(server.createdObjects()).toHaveLength(0);
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(true);
  });

  it("re-reviews an agent-step draft into an editable review batch instead of regenerating", async () => {
    const user = userEvent.setup();
    const server = epicServer();
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      source: { kind: "epic", id: EPIC_ID, rev: 3 },
      steps: [
        { kind: "story", agent_id: "agent-1" },
        { kind: "issue", agent_id: null },
      ],
      nodes: [storyNode("s1", "User can check out", "user_story", [PRODUCT_V1, TECH_V1])],
      snapshot_hash: OLD_HASH,
    });
    rotateSnapshot(server);

    renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);
    await screen.findByTestId("split-solution-conflict");
    await user.click(screen.getByTestId("split-solution-ack"));
    await user.click(screen.getByTestId("split-solution-rereview"));
    await screen.findByTestId("split-old-draft-kept");

    const putRequests = requestsOf(server, "PUT", "/tree");
    expect(putRequests).toHaveLength(1);
    expect(putRequests[0]!.status).toBe(200);
    const newBatchId = putRequests[0]!.path.split("/batches/")[1]!.split("/")[0]!;
    const newBatch = server.getBatch(newBatchId)!;
    expect(newBatch.status).toBe("review");
    expect(newBatch.snapshot_hash).toBe(NEW_HASH);
    expect(newBatch.steps.map((step) => step.agent_id)).toEqual([null, null]);
    expect(newBatch.nodes[0]?.fields.solution_refs).toEqual([PRODUCT_V2, TECH_V2]);
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(false);
  });

  it("blocks re-review when the template requires agents and the draft has agent steps, without creating a generating batch", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      snapshotHash: OLD_HASH,
      steps: [
        { kind: "story", default_agent_id: "agent-1", manual_allowed: false },
        { kind: "issue", default_agent_id: "agent-1", manual_allowed: false },
      ],
      prefill: {
        ...emptySplitNodeFields(),
        title: "Checkout epic",
        solution_refs: [PRODUCT_V1, TECH_V1],
      },
      existing: [],
    });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      source: { kind: "epic", id: EPIC_ID, rev: 3 },
      steps: [
        { kind: "story", agent_id: "agent-1" },
        { kind: "issue", agent_id: "agent-1" },
      ],
      nodes: [storyNode("s1", "User can check out", "user_story", [PRODUCT_V1, TECH_V1])],
      snapshot_hash: OLD_HASH,
    });
    rotateSnapshot(server);

    renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);
    await screen.findByTestId("split-solution-conflict");
    await user.click(screen.getByTestId("split-solution-ack"));

    const rereview = screen.getByTestId("split-solution-rereview") as HTMLButtonElement;
    expect(rereview.disabled).toBe(true);
    expect(screen.getByTestId("split-solution-rereview-blocked")).toHaveTextContent(
      "This draft uses AI agent steps and the template requires agents",
    );

    await user.click(rereview);
    expect(requestsOf(server, "POST", "/batches")).toHaveLength(0);
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)!.status).toBe("review");
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)!.steps.map((step) => step.agent_id)).toEqual([
      "agent-1",
      "agent-1",
    ]);
    expect(server.requests.some((request) => request.code === "REV_CONFLICT")).toBe(false);
  });

  it("blocks re-review for a mixed-step draft when any layer forbids manual editing", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      snapshotHash: OLD_HASH,
      steps: [
        { kind: "story", default_agent_id: "agent-1", manual_allowed: false },
        { kind: "issue", default_agent_id: null, manual_allowed: true },
      ],
      prefill: {
        ...emptySplitNodeFields(),
        title: "Checkout epic",
        solution_refs: [PRODUCT_V1, TECH_V1],
      },
      existing: [],
    });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      source: { kind: "epic", id: EPIC_ID, rev: 3 },
      steps: [
        { kind: "story", agent_id: "agent-1" },
        { kind: "issue", agent_id: null },
      ],
      nodes: [storyNode("s1", "User can check out", "user_story", [PRODUCT_V1, TECH_V1])],
      snapshot_hash: OLD_HASH,
    });
    rotateSnapshot(server);

    renderSidebar(server, { batchId: SPLIT_FIXTURE_IDS.batch }, SOLUTIONS_V2);
    await screen.findByTestId("split-solution-conflict");
    await user.click(screen.getByTestId("split-solution-ack"));

    expect((screen.getByTestId("split-solution-rereview") as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByTestId("split-solution-rereview-blocked")).toBeInTheDocument();
    expect(requestsOf(server, "POST", "/batches")).toHaveLength(0);
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(true);
  });
});
