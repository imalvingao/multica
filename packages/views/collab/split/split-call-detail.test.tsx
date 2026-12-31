// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { workspaceKeys } from "@multica/core/workspace/queries";
import {
  SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  parseSplitCallList,
  setSplitDraftStorage,
  splitFixtureNodes,
  splitKeys,
  type MockSplitServer,
  type SplitQueryContext,
} from "@multica/core/collab/split";
import type { StorageAdapter } from "@multica/core/types/storage";
import { SplitSidebarPanel, type SplitSidebarProps } from "./split-sidebar";
import {
  createSplitQueryClient,
  expectNoSplitWrites,
  makeWorkspace,
  renderWithSplit,
  requestsOf,
} from "./test-utils";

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

const LAYOUTS = [
  { name: "classic", flags: {} },
  { name: "multica_v1", flags: { multica_v1: true } },
] as const;

const CALL_1 = "c0000000-0000-4000-8000-000000000001";
const CALL_2 = "c0000000-0000-4000-8000-000000000002";

function makeStorage(): StorageAdapter {
  const store = new Map<string, string>();
  return {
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

function renderPanel(
  server: MockSplitServer,
  layout: (typeof LAYOUTS)[number],
  props: Partial<SplitSidebarProps> = {},
) {
  const queryClient = createSplitQueryClient();
  queryClient.setQueryData(workspaceKeys.list(), [
    makeWorkspace({ feature_flags: { ...layout.flags } }),
  ]);
  return renderWithSplit(
    <SplitSidebarPanel
      open
      onOpenChange={() => {}}
      source={SOURCE}
      context={CONTEXT}
      retry={{ maxAttempts: 1 }}
      {...props}
    />,
    { server, queryClient },
  );
}

async function pickOption(
  user: ReturnType<typeof userEvent.setup>,
  testId: string,
  optionName: RegExp,
) {
  await user.click(await screen.findByTestId(testId));
  await user.click(await screen.findByRole("option", { name: optionName }));
}

function seedFailedExternalBatch(
  server: MockSplitServer,
  overrides: {
    nodes?: ReturnType<typeof splitFixtureNodes>;
    attempts?: unknown[];
    rev?: number;
  } = {},
) {
  return server.seedBatch({
    id: SPLIT_FIXTURE_IDS.batch,
    executor: "external",
    generation: 3,
    status: "failed",
    ...(overrides.rev !== undefined ? { rev: overrides.rev } : {}),
    source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
    steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
    nodes: overrides.nodes ?? splitFixtureNodes(),
    attempts: (overrides.attempts ?? [
      {
        step: "epic",
        attempt: 1,
        run_id: null,
        call_id: CALL_1,
        status: "failed",
        error_code: "AGENT_FAILED",
      },
    ]) as never,
  });
}

/** 2 epic + 4 story + 4 issue nodes, matching the C-S3 layered generation flow. */
function layeredFixtureNodes(): ReturnType<typeof splitFixtureNodes> {
  const [epicTemplate, storyTemplate, issueTemplate] = splitFixtureNodes();
  const nodes: ReturnType<typeof splitFixtureNodes> = [];
  for (let i = 1; i <= 2; i += 1) {
    nodes.push({
      ...epicTemplate!,
      local_id: `e${i}`,
      parent_local_id: null,
      reason: `Deliver epic ${i}`,
      fields: { ...epicTemplate!.fields, title: `Epic ${i}` },
    });
  }
  for (let i = 1; i <= 4; i += 1) {
    nodes.push({
      ...storyTemplate!,
      local_id: `s${i}`,
      parent_local_id: `e${Math.ceil(i / 2)}`,
      reason: `Deliver story ${i}`,
      fields: { ...storyTemplate!.fields, title: `Story ${i}` },
    });
  }
  for (let i = 1; i <= 4; i += 1) {
    nodes.push({
      ...issueTemplate!,
      local_id: `i${i}`,
      parent_local_id: `s${i}`,
      reason: `Deliver issue ${i}`,
      fields: { ...issueTemplate!.fields, title: `Issue ${i}` },
    });
  }
  return nodes;
}

/**
 * C-S3 generation-switch pause: epics kept generation 3, the story was retried
 * at generation 4 and succeeded, and the stale issue layer is unrun in review.
 */
function seedGenerationPausedReviewBatch(server: MockSplitServer) {
  server.setOptions({ generation: 4 });
  const steps = SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS.map((step) => ({ ...step }));
  steps[1] = { ...steps[1]!, generation: 4 };
  const nodes = layeredFixtureNodes().filter(
    (node) => node.kind === "epic" || node.kind === "story",
  );
  return server.seedBatch({
    id: SPLIT_FIXTURE_IDS.batch,
    executor: "external",
    generation: 4,
    status: "review",
    rev: 4,
    source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
    steps,
    nodes,
    attempts: [
      {
        step: "epic",
        attempt: 1,
        run_id: null,
        call_id: CALL_1,
        status: "succeeded",
        error_code: "",
      },
      {
        step: "story",
        attempt: 2,
        run_id: null,
        call_id: CALL_2,
        status: "succeeded",
        error_code: "",
      },
    ] as never,
  });
}

async function applyLateServerRevision(
  server: MockSplitServer,
  queryClient: ReturnType<typeof createSplitQueryClient>,
) {
  fireEvent.change(screen.getByTestId("split-title-input"), {
    target: { value: "Local concurrent edit" },
  });
  const newerNodes = splitFixtureNodes();
  newerNodes[0]!.fields.title = "Server late result";
  seedFailedExternalBatch(server, { rev: 2, nodes: newerNodes });
  await queryClient.invalidateQueries({
    queryKey: splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch),
  });
  await screen.findByTestId("split-server-update-notice");
}

function splitWriteRequests(server: MockSplitServer) {
  return server.requests.filter(
    (request) =>
      (request.method === "PUT" && request.path.includes("/tree")) ||
      (request.method === "POST" && request.path.includes("/generate")),
  );
}

function seedCallDetails(server: MockSplitServer, calls: Record<string, unknown>[]) {
  const parsed = parseSplitCallList({ batch_id: SPLIT_FIXTURE_IDS.batch, calls });
  server.seedCallDetails(SPLIT_FIXTURE_IDS.batch, parsed.calls);
}

function callPayload(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    batch_id: SPLIT_FIXTURE_IDS.batch,
    step: "epic",
    attempt: 1,
    attempt_id: "d0000000-0000-4000-8000-000000010001",
    call_id: CALL_1,
    executor: "external",
    status: "failed",
    error_code: "AGENT_FAILED",
    agent_id: SPLIT_FIXTURE_IDS.agentEpic,
    profile_id: "p1",
    model: "model-epic",
    template_digest: "digest-epic-2",
    policy_rev: 4,
    generation: 3,
    deadline: "2026-12-31T09:00:00Z",
    last_event: "layer_result_dropped",
    last_event_at: "2026-12-31T08:00:05Z",
    disposition: "dropped_superseded",
    reason_code: "ATTEMPT_SUPERSEDED",
    rejection_reason: "ATTEMPT_SUPERSEDED",
    discard_reason: "dropped_superseded",
    duration_ms: 1500,
    input_tokens: 120,
    output_tokens: 30,
    cost_micros: 400,
    usage_known: true,
    events: [
      {
        event: "layer_dispatched",
        result: "success",
        occurred_at: "2026-12-31T08:00:01Z",
      },
      {
        event: "layer_result_dropped",
        result: "denied",
        disposition: "dropped_superseded",
        reason_code: "ATTEMPT_SUPERSEDED",
        discard_reason: "dropped_superseded",
        occurred_at: "2026-12-31T08:00:05Z",
      },
    ],
    ...overrides,
  };
}

beforeEach(() => {
  setSplitDraftStorage(makeStorage());
});

afterEach(() => {
  cleanup();
  setSplitDraftStorage(null);
});

describe.each(LAYOUTS)("D7 C-F call detail and failure UI ($name layout)", (layout) => {
  it("renders C-S3 call detail fields, separates rejection from manual entry, and refreshes one call", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    seedCallDetails(server, [callPayload()]);
    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    const failed = await screen.findByTestId("split-generate-failed");
    expect(failed.textContent).toContain("AGENT_FAILED");
    await waitFor(() => {
      expect(within(failed).getByTestId("split-rejection-reason").textContent).toContain(
        "The attempt was superseded by a newer attempt.",
      );
    });
    await waitFor(() => {
      expect(within(failed).getByTestId("split-rejection-discard").textContent).toContain(
        "Dropped result from a superseded attempt",
      );
    });
    // Manual fallback is a separate entry, not part of the failure block.
    expect(within(failed).queryByTestId("split-switch-manual")).toBeNull();
    const manualEntry = await screen.findByTestId("split-manual-entry");
    expect(within(manualEntry).getByTestId("split-switch-manual")).toBeTruthy();
    expect(screen.getByTestId("split-reselect-hint")).toBeTruthy();

    await screen.findByTestId("split-call-detail");
    expect(await screen.findByTestId("split-call-rejection")).toBeTruthy();
    expect(screen.getByTestId("split-call-rejection").textContent).toContain(
      "The attempt was superseded by a newer attempt.",
    );
    expect(screen.getByTestId("split-call-discard").textContent).toContain(
      "Dropped result from a superseded attempt",
    );
    expect(screen.getByTestId("split-call-template-digest").textContent).toBe("digest-epic-2");
    expect(screen.getByTestId("split-call-policy-rev").textContent).toBe("4");
    expect(screen.getByTestId("split-call-duration").textContent).toContain("1500 ms");
    expect(screen.getByTestId("split-call-usage").textContent).toContain("120 in / 30 out");
    expect(screen.getByTestId("split-call-events").textContent).toContain("Dispatched");
    expect(screen.getByTestId("split-call-event-1").textContent).toContain("Result dropped");
    expect(screen.getByTestId("split-call-event-1").textContent).toContain(
      "Dropped result from a superseded attempt",
    );
    expect(screen.getByTestId("split-sidebar-panel").textContent).not.toMatch(
      /api[_ -]?key|secret|https?:\/\//i,
    );

    const listCalls = server.requests.filter(
      (request) =>
        request.method === "GET" &&
        request.path.endsWith(`/batches/${SPLIT_FIXTURE_IDS.batch}/calls`),
    );
    expect(listCalls).toHaveLength(1);
    expect(server.externalCallCount()).toBe(0);
    expectNoSplitWrites(server);

    seedCallDetails(server, [
      callPayload({ duration_ms: 2500, status: "succeeded", rejection_reason: "", discard_reason: "" }),
    ]);
    await user.click(screen.getByTestId("split-call-refresh"));
    await waitFor(() => {
      expect(screen.getByTestId("split-call-duration").textContent).toContain("2500 ms");
    });
    const singleCalls = server.requests.filter(
      (request) =>
        request.method === "GET" &&
        request.path.endsWith(`/batches/${SPLIT_FIXTURE_IDS.batch}/calls/${CALL_1}`),
    );
    expect(singleCalls).toHaveLength(1);
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    expect(server.externalCallCount()).toBe(0);
  });

  it("maps invalid output, timeout, failure, provider errors and 503 unavailable without auto-submitting", async () => {
    const cases: Array<[string, string]> = [
      ["AGENT_INVALID_OUTPUT", "The agent returned invalid output"],
      ["AGENT_TIMEOUT", "The agent timed out"],
      ["AGENT_FAILED", "The agent failed to run"],
      ["agent_error.provider_network", "The external provider network request failed"],
      ["agent_error.provider_server_error", "The external provider returned a server error"],
      [
        "agent_error.provider_capacity_or_rate_limit",
        "The external provider is temporarily out of capacity or rate limited",
      ],
    ];
    for (const [code, expected] of cases) {
      const server = createSplitMockServer({ executor: "external" });
      seedFailedExternalBatch(server, {
        attempts: [
          {
            step: "epic",
            attempt: 1,
            run_id: null,
            call_id: CALL_1,
            status: "failed",
            error_code: code,
          },
        ],
      });
      const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
      const failed = await screen.findByTestId("split-generate-failed");
      expect(failed.textContent).toContain(code);
      expect(failed.textContent).toContain(expected);
      expect(screen.getByTestId("split-call-error").textContent).toContain(expected);
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
      expect(server.externalCallCount()).toBe(0);
      view.unmount();
    }

    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-generate-failed");
    server.setLlmUnavailable(true);
    await user.click(screen.getByTestId("split-generate-epic"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("External model generation is unavailable");
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    expect(server.externalCallCount()).toBe(0);
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.attempts).toHaveLength(1);
  });

  it("locks profiles for succeeded layers and retries a failed layer with a staged binding after saving reviewed edits", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server, {
      // Only the epic node is present so the failed story layer has no reviewed
      // downstream nodes blocking a profile change.
      nodes: [splitFixtureNodes()[0]!],
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: CALL_1,
          status: "succeeded",
          error_code: "",
        },
        {
          step: "story",
          attempt: 1,
          run_id: null,
          call_id: CALL_2,
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-batch-steps");
    expect(screen.getByTestId("split-batch-profile-locked-epic").textContent).toContain(
      "has not run yet or whose latest attempt failed",
    );
    expect(screen.queryByTestId("split-batch-profile-epic")).toBeNull();
    expect(screen.getByTestId("split-batch-profile-story")).toBeTruthy();
    expect(screen.getByTestId("split-batch-profile-issue")).toBeTruthy();

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Reviewed edit kept" },
    });
    await pickOption(user, "split-batch-profile-story", /Epic drafting/);
    expect(screen.getByTestId("split-batch-profile-staged-story").textContent).toContain(
      "selected profile",
    );
    await user.click(screen.getByTestId("split-generate-story"));

    await waitFor(() => {
      const treePuts = requestsOf(server, "PUT", "/tree");
      const generates = requestsOf(server, "POST", "/generate");
      expect(treePuts).toHaveLength(1);
      expect(generates).toHaveLength(1);
    });
    const requests = server.requests.filter(
      (request) =>
        (request.method === "PUT" && request.path.includes("/tree")) ||
        (request.method === "POST" && request.path.includes("/generate")),
    );
    expect(requests[0]?.method).toBe("PUT");
    expect(requests[1]?.method).toBe("POST");
    const putBody = requests[0]?.body as {
      nodes: Array<{ fields: { title: string } }>;
    };
    expect(putBody.nodes[0]?.fields.title).toBe("Reviewed edit kept");
    const generateBody = requests[1]?.body as {
      step: string;
      retry_of: number;
      binding: { profile_id: string; agent_id: string; generation: number };
    };
    expect(generateBody).toEqual({
      step: "story",
      retry_of: 1,
      binding: {
        profile_id: "p1",
        agent_id: SPLIT_FIXTURE_IDS.agentEpic,
        generation: 3,
      },
    });
    expect(server.externalCallCount()).toBe(1);
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.title).toBe(
      "Reviewed edit kept",
    );
    expect(requestsOf(server, "POST", "/confirm")).toHaveLength(0);
  });

  it("shows a call detail load error while keeping snapshot details and recovers on retry", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    server.setCallsUnavailable(true);
    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-generate-failed");
    expect(await screen.findByTestId("split-call-load-error")).toBeTruthy();
    // Snapshot details from the batch attempt remain visible.
    expect(screen.getByTestId("split-call-id").textContent).toBe(CALL_1);
    expect(screen.getByTestId("split-call-error").textContent).toContain(
      "The agent failed to run",
    );
    server.setCallsUnavailable(false);
    await user.click(screen.getByTestId("split-call-load-retry"));
    await waitFor(() => {
      expect(screen.queryByTestId("split-call-load-error")).toBeNull();
    });
    expect(await screen.findByTestId("split-call-event-1")).toBeTruthy();
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    expect(server.externalCallCount()).toBe(0);
  });

  it("keeps local edits when a late server revision arrives and requires compare before saving", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Local concurrent edit" },
    });
    const newerNodes = splitFixtureNodes();
    newerNodes[0]!.fields.title = "Server late result";
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      executor: "external",
      generation: 3,
      status: "failed",
      rev: 2,
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
      nodes: newerNodes,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: CALL_1,
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    await view.queryClient.invalidateQueries({
      queryKey: splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch),
    });

    const notice = await screen.findByTestId("split-server-update-notice");
    expect(notice.textContent).toContain("Your edits were kept");
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Local concurrent edit",
    );
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);

    // Saving must compare first instead of silently overwriting server state.
    await user.click(screen.getByTestId("split-save"));
    const compare = await screen.findByTestId("split-conflict-compare");
    expect(compare.textContent).toContain("Local concurrent edit");
    expect(compare.textContent).toContain("Server late result");
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);

    await user.click(screen.getByTestId("split-conflict-keep-local"));
    expect(screen.queryByTestId("split-server-update-notice")).toBeNull();
    await user.click(screen.getByTestId("split-save"));
    await waitFor(() => {
      expect(requestsOf(server, "PUT", "/tree")).toHaveLength(1);
    });
    expect(server.getBatch(SPLIT_FIXTURE_IDS.batch)?.nodes[0]?.fields.title).toBe(
      "Local concurrent edit",
    );
    expect(server.externalCallCount()).toBe(0);
  });

  it("can discard local edits for the newer server tree when a late revision arrives", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Local edit to discard" },
    });
    const newerNodes = splitFixtureNodes();
    newerNodes[0]!.fields.title = "Server late result";
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      executor: "external",
      generation: 3,
      status: "failed",
      rev: 2,
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
      nodes: newerNodes,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: CALL_1,
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    await view.queryClient.invalidateQueries({
      queryKey: splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch),
    });
    await screen.findByTestId("split-server-update-notice");
    await user.click(screen.getByTestId("split-server-update-compare"));
    await screen.findByTestId("split-conflict-compare");
    await user.click(screen.getByTestId("split-conflict-use-server"));
    expect(screen.queryByTestId("split-conflict-compare")).toBeNull();
    expect(screen.queryByTestId("split-server-update-notice")).toBeNull();
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Server late result",
    );
    expect(screen.getByTestId("split-save-state").textContent).toBe("Preview tree saved.");
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
  });

  it("restores the reviewed tree after a remount without auto-submitting", async () => {
    const server = createSplitMockServer({ executor: "external" });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      executor: "external",
      generation: 3,
      status: "review",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
      nodes: splitFixtureNodes(),
    });
    const first = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");
    expect(screen.getByTestId("split-batch-profile-current-epic").textContent).toContain(
      "Epic drafting",
    );
    first.unmount();

    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Project filtering",
    );
    expect(screen.getByTestId("split-batch-profile-model-story").textContent).toContain(
      "model-story",
    );
    expectNoSplitWrites(server);
    expect(server.externalCallCount()).toBe(0);
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
    expect(requestsOf(server, "POST", "/confirm")).toHaveLength(0);
  });

  it("reconfirms a generation-paused unrun layer in review with an explicit binding and keeps succeeded layers locked", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      executor: "external",
      autoCompleteGenerate: true,
    });
    seedGenerationPausedReviewBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    const notice = screen.getByTestId("split-generation-paused-notice");
    expect(notice.textContent).toContain("Issue");
    expect(notice.textContent).toContain("configuration change");
    expect(screen.getByTestId("split-reconfirm-hint").textContent).toContain(
      "Reviewed layers stay locked",
    );
    // Succeeded epic and story layers stay locked; the paused issue layer can
    // pick a new profile before it runs.
    expect(screen.queryByTestId("split-batch-profile-epic")).toBeNull();
    expect(screen.getByTestId("split-batch-profile-current-epic").textContent).toContain(
      "Epic drafting",
    );
    expect(screen.queryByTestId("split-batch-profile-story")).toBeNull();
    expect(screen.getByTestId("split-batch-profile-issue")).toBeTruthy();

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Reviewed edit before reconfirm" },
    });
    await pickOption(user, "split-batch-profile-issue", /Epic drafting/);
    expect(screen.getByTestId("split-batch-profile-staged-issue").textContent).toContain(
      "selected profile",
    );
    await user.click(screen.getByTestId("split-reconfirm-issue"));

    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    const writes = splitWriteRequests(server);
    expect(writes.map((request) => request.method)).toEqual(["PUT", "POST"]);
    const putBody = writes[0]?.body as {
      nodes: Array<{ fields: { title: string } }>;
    };
    expect(putBody.nodes[0]?.fields.title).toBe("Reviewed edit before reconfirm");
    expect(writes[1]?.body).toEqual({
      step: "issue",
      binding: {
        profile_id: "p1",
        agent_id: SPLIT_FIXTURE_IDS.agentEpic,
        generation: 4,
      },
    });
    expect(server.externalCallCount()).toBe(1);
    expect(server.externalCalls()[0]).toMatchObject({
      step: "issue",
      profileId: "p1",
      generation: 4,
    });
    expect(requestsOf(server, "POST", "/confirm")).toHaveLength(0);

    // Once the remaining layer completes, the full 2/4/4 tree returns to normal
    // review and can be confirmed manually.
    server.completeGeneration(SPLIT_FIXTURE_IDS.batch, layeredFixtureNodes());
    await view.queryClient.invalidateQueries({
      queryKey: splitKeys.batch(CONTEXT, SPLIT_FIXTURE_IDS.batch),
    });
    await waitFor(() => {
      expect((screen.getByTestId("split-confirm") as HTMLButtonElement).disabled).toBe(false);
    });
    expect(screen.queryByTestId("split-generation-paused-notice")).toBeNull();
    expect(requestsOf(server, "POST", "/confirm")).toHaveLength(0);
  });

  it("regenerates the paused unrun layer from the tree editor instead of a succeeded layer", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      executor: "external",
      autoCompleteGenerate: true,
    });
    seedGenerationPausedReviewBatch(server);
    renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    await user.click(screen.getByTestId("split-regenerate"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
    const body = requestsOf(server, "POST", "/generate")[0]?.body;
    expect(body).toEqual({
      step: "issue",
      binding: {
        profile_id: "p3",
        agent_id: SPLIT_FIXTURE_IDS.agentIssue,
        generation: 4,
      },
    });
    expect(server.externalCallCount()).toBe(1);
    expect(server.externalCalls()[0]).toMatchObject({ step: "issue", generation: 4 });
  });

  it("requires compare before retrying after a late server revision", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");

    await applyLateServerRevision(server, view.queryClient);
    await user.click(screen.getByTestId("split-generate-epic"));
    await screen.findByTestId("split-conflict-compare");
    expect(splitWriteRequests(server)).toHaveLength(0);

    await user.click(screen.getByTestId("split-conflict-keep-local"));
    expect(screen.queryByTestId("split-server-update-notice")).toBeNull();
    await user.click(screen.getByTestId("split-generate-epic"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    const writes = splitWriteRequests(server);
    expect(writes.map((request) => request.method)).toEqual(["PUT", "POST"]);
    expect(
      (writes[0]?.body as { nodes: Array<{ fields: { title: string } }> }).nodes[0]?.fields
        .title,
    ).toBe("Local concurrent edit");
    expect(writes[1]?.body).toEqual({ step: "epic", retry_of: 1 });
    expect(server.externalCallCount()).toBe(1);
  });

  it("requires compare before switching a failed layer to manual after a late server revision", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");

    await applyLateServerRevision(server, view.queryClient);
    await user.click(screen.getByTestId("split-switch-manual"));
    await screen.findByTestId("split-conflict-compare");
    expect(splitWriteRequests(server)).toHaveLength(0);

    await user.click(screen.getByTestId("split-conflict-keep-local"));
    await user.click(screen.getByTestId("split-switch-manual"));
    await waitFor(() => {
      expect(requestsOf(server, "PUT", "/tree")).toHaveLength(1);
    });
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
    const putBody = requestsOf(server, "PUT", "/tree")[0]?.body as {
      nodes: Array<{ fields: { title: string } }>;
      steps: Array<Record<string, unknown>>;
    };
    expect(putBody.nodes[0]?.fields.title).toBe("Local concurrent edit");
    expect(putBody.steps).toEqual([
      { kind: "epic" },
      { kind: "story" },
      { kind: "issue" },
    ]);
    expect(server.externalCallCount()).toBe(0);
  });

  it("requires compare before regenerating from the tree editor after a late server revision", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    const view = renderPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });
    await screen.findByTestId("split-node-e1");

    await applyLateServerRevision(server, view.queryClient);
    await user.click(screen.getByTestId("split-regenerate"));
    await screen.findByTestId("split-conflict-compare");
    expect(splitWriteRequests(server)).toHaveLength(0);

    await user.click(screen.getByTestId("split-conflict-keep-local"));
    await user.click(screen.getByTestId("split-regenerate"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    const writes = splitWriteRequests(server);
    expect(writes.map((request) => request.method)).toEqual(["PUT", "POST"]);
    expect(writes[1]?.body).toEqual({ step: "epic", retry_of: 1 });
    expect(server.externalCallCount()).toBe(1);
  });

  it("does not retry 503 SPLIT_LLM_UNAVAILABLE under the default retry configuration", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    let sleepCalls = 0;
    renderPanel(server, layout, {
      batchId: SPLIT_FIXTURE_IDS.batch,
      retry: {
        sleep: async () => {
          sleepCalls += 1;
        },
      },
    });
    await screen.findByTestId("split-generate-failed");
    server.setLlmUnavailable(true);
    await user.click(screen.getByTestId("split-generate-epic"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("External model generation is unavailable");
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    expect(sleepCalls).toBe(0);
    expect(server.externalCallCount()).toBe(0);
    expect(requestsOf(server, "PUT", "/tree")).toHaveLength(0);
  });
});
