// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { workspaceKeys } from "@multica/core/workspace/queries";
import {
  SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
  SPLIT_FIXTURE_EXTERNAL_UNAVAILABLE_OPTIONS_STEPS,
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_STEPS,
  createSplitMockServer,
  setSplitDraftStorage,
  splitFixtureNodes,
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

function renderExternalPanel(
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

const FAILED_CALL_ID = "c0000000-0000-4000-8000-000000000001";

function seedFailedExternalBatch(server: MockSplitServer, generation = 3) {
  return server.seedBatch({
    id: SPLIT_FIXTURE_IDS.batch,
    executor: "external",
    generation,
    status: "failed",
    source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
    steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS.map((step) => ({
      ...step,
      generation: step.generation === undefined ? generation : generation,
    })),
    attempts: [
      {
        step: "epic",
        attempt: 1,
        run_id: null,
        call_id: FAILED_CALL_ID,
        status: "failed",
        error_code: "AGENT_FAILED",
      },
    ],
  });
}

beforeEach(() => {
  setSplitDraftStorage(makeStorage());
});

afterEach(() => {
  cleanup();
  setSplitDraftStorage(null);
});

describe("D7 external split failure copy", () => {
  it("maps external provider error codes to localized failure reasons", async () => {
    const server = createSplitMockServer({ executor: "external" });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      executor: "external",
      generation: 3,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: FAILED_CALL_ID,
          status: "failed",
          error_code: "agent_error.provider_network",
        },
      ],
    });
    renderExternalPanel(server, LAYOUTS[0], { batchId: SPLIT_FIXTURE_IDS.batch });
    const failed = await screen.findByTestId("split-generate-failed");
    expect(failed.textContent).toContain("agent_error.provider_network");
    expect(failed.textContent).toContain(
      "The external provider network request failed",
    );
    expect(screen.getByTestId("split-call-error").textContent).toContain(
      "The external provider network request failed",
    );
    expect(server.externalCallCount()).toBe(0);
  });
});

describe.each(LAYOUTS)("D7 external split sidebar ($name layout)", (layout) => {
  it("K1: defaults each layer to its profile, supports explicit switches and sends profile bindings without snapshots", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    renderExternalPanel(server, layout);

    const epicTrigger = await screen.findByTestId("split-step-profile-epic");
    expect(screen.queryByTestId("split-step-agent-epic")).toBeNull();
    expect(screen.getByTestId("split-egress-hint").textContent).toContain(
      "external model provider",
    );
    expect(epicTrigger.textContent).toContain("Epic drafting");
    expect(screen.getByTestId("split-step-profile-model-epic").textContent).toContain(
      "Model: model-epic",
    );
    expect(screen.getByTestId("split-step-profile-template-epic").textContent).toContain(
      "Template version: 2",
    );
    expect(screen.getByTestId("split-step-profile-agent-epic").textContent).toContain(
      "Bound agent: Epic Bot",
    );

    await pickOption(user, "split-endpoint", /^Issue$/);
    await pickOption(user, "split-step-profile-story", /Epic drafting/);
    await pickOption(user, "split-step-profile-issue", /Story drafting/);
    expect(screen.getByTestId("split-step-profile-model-story").textContent).toContain(
      "Model: model-epic",
    );
    expect(screen.getByTestId("split-step-profile-model-issue").textContent).toContain(
      "Model: model-story",
    );

    await user.click(screen.getByTestId("split-start-agent"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      executor: string;
      generation: number;
      include_children: boolean;
      steps: Array<Record<string, unknown>>;
    };
    expect(body.executor).toBe("external");
    expect(body.generation).toBe(3);
    expect(body.include_children).toBe(false);
    expect(body.steps).toEqual([
      {
        kind: "epic",
        profile_id: "p1",
        agent_id: SPLIT_FIXTURE_IDS.agentEpic,
      },
      {
        kind: "story",
        profile_id: "p1",
        agent_id: SPLIT_FIXTURE_IDS.agentEpic,
      },
      {
        kind: "issue",
        profile_id: "p2",
        agent_id: SPLIT_FIXTURE_IDS.agentStory,
      },
    ]);
    for (const step of body.steps) {
      expect(Object.keys(step).sort()).toEqual(["agent_id", "kind", "profile_id"]);
    }
    expect(server.externalCallCount()).toBe(1);

    await screen.findByTestId("split-batch-steps");
    expect(screen.getByTestId("split-egress-hint")).toBeTruthy();
    const callDetail = await screen.findByTestId("split-call-detail");
    expect(callDetail.textContent).toContain("Epic drafting");
    expect(screen.getByTestId("split-call-id").textContent).toMatch(/^c0000000-/);
    expect(screen.getByTestId("split-call-model").textContent).toContain("model-epic");
    expect(screen.getByTestId("split-call-template-version").textContent).toContain("2");
    expect(screen.getByTestId("split-call-agent").textContent).toContain("Epic Bot");
    expect(screen.getByTestId("split-call-generation").textContent).toContain("3");
    expect(screen.queryByTestId("split-failed-run-link")).toBeNull();
    expect(screen.getByTestId("split-sidebar-panel").textContent).not.toMatch(
      /api[_ -]?key|secret|https?:\/\//i,
    );
  });

  it("K1: manual start sends the double-empty step shape with zero external calls", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    renderExternalPanel(server, layout);

    await screen.findByTestId("split-step-profile-epic");
    await pickOption(user, "split-endpoint", /^Story$/);
    await user.click(screen.getByTestId("split-start-manual"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      executor: string;
      generation: number;
      steps: unknown[];
    };
    expect(body.executor).toBe("external");
    expect(body.generation).toBe(3);
    expect(body.steps).toEqual([{ kind: "epic" }, { kind: "story" }]);
    expect(server.externalCallCount()).toBe(0);
    expect(await screen.findByTestId("split-batch-steps")).toBeTruthy();
    expect(screen.queryByTestId("split-call-detail")).toBeNull();
  });

  it("K1: a refresh before creation restores the chosen profiles and endpoint", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    const first = renderExternalPanel(server, layout);

    await screen.findByTestId("split-step-profile-epic");
    await pickOption(user, "split-endpoint", /^Issue$/);
    await pickOption(user, "split-step-profile-story", /Epic drafting/);
    await pickOption(user, "split-step-profile-issue", /Story drafting/);
    first.unmount();

    renderExternalPanel(server, layout);
    await screen.findByTestId("split-step-profile-epic");
    expect(screen.getByTestId("split-step-profile-model-story").textContent).toContain(
      "Model: model-epic",
    );
    expect(screen.getByTestId("split-step-profile-model-issue").textContent).toContain(
      "Model: model-story",
    );
    await user.click(screen.getByTestId("split-start-agent"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<{ kind: string; profile_id: string }>;
    };
    expect(body.steps.map((step) => `${step.kind}:${step.profile_id}`)).toEqual([
      "epic:p1",
      "story:p1",
      "issue:p2",
    ]);
  });

  it("K1: a reviewed external batch restores its tree and profile selections without auto-submitting", async () => {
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
    renderExternalPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-node-e1");
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Project filtering",
    );
    expect(screen.getByTestId("split-batch-profile-current-epic").textContent).toContain(
      "Epic drafting",
    );
    expect(screen.getByTestId("split-batch-profile-model-story").textContent).toContain(
      "model-story",
    );
    expect(screen.getByTestId("split-batch-profile-agent-story").textContent).toContain(
      "Story Bot",
    );
    expectNoSplitWrites(server);
    expect(server.externalCallCount()).toBe(0);
  });

  it("K2: unavailable external configuration shows the error and submits nothing", async () => {
    const server = createSplitMockServer({ executor: "external", llmUnavailable: true });
    renderExternalPanel(server, layout);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("External model generation is unavailable");
    expect(screen.queryByTestId("split-start-panel")).toBeNull();
    expect(screen.queryByTestId("split-start-agent")).toBeNull();
    expect(screen.queryByTestId("split-start-manual")).toBeNull();
    expectNoSplitWrites(server);
    expect(server.externalCallCount()).toBe(0);
  });

  it("K2: a layer without eligible profiles is disabled and never sends a profile for that layer", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      executor: "external",
      steps: SPLIT_FIXTURE_EXTERNAL_UNAVAILABLE_OPTIONS_STEPS,
    });
    renderExternalPanel(server, layout);

    await screen.findByTestId("split-step-profile-epic");
    await pickOption(user, "split-endpoint", /^Issue$/);
    const issueTrigger = screen.getByTestId("split-step-profile-issue") as HTMLButtonElement;
    expect(issueTrigger.disabled).toBe(true);
    expect(screen.getByTestId("split-step-profile-unavailable-issue").textContent).toContain(
      "No eligible model profile",
    );
    expect(screen.getByTestId("split-step-profile-model-epic").textContent).toContain(
      "model-epic",
    );
    expect(screen.getByTestId("split-step-profile-model-story").textContent).toContain(
      "model-story",
    );

    await user.click(screen.getByTestId("split-start-agent"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/batches")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/batches")[0]!.body as {
      steps: Array<Record<string, unknown>>;
    };
    expect(body.steps).toEqual([
      { kind: "epic", profile_id: "p1", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", profile_id: "p2", agent_id: SPLIT_FIXTURE_IDS.agentStory },
      { kind: "issue" },
    ]);
    expect(server.externalCallCount()).toBe(1);
  });

  it("K2: a policy-denied external binding surfaces the rejection and makes zero calls", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external", bindingDenied: true });
    renderExternalPanel(server, layout);

    await screen.findByTestId("split-step-profile-epic");
    await user.click(screen.getByTestId("split-start-agent"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("You do not have permission to do this");
    expect(server.externalCallCount()).toBe(0);
    expect(screen.queryByTestId("split-batch-steps")).toBeNull();
  });

  it("K2: denied options expose blockers and never write", async () => {
    const server = createSplitMockServer({
      executor: "external",
      allowed: false,
      blockers: [{ code: "FORBIDDEN", field: "" }],
    });
    renderExternalPanel(server, layout);

    await screen.findByTestId("split-blockers");
    expect(screen.getByTestId("split-blocker-FORBIDDEN")).toBeTruthy();
    expect(screen.queryByTestId("split-start-agent")).toBeNull();
    expect(screen.queryByTestId("split-start-manual")).toBeNull();
    expectNoSplitWrites(server);
    expect(server.externalCallCount()).toBe(0);
  });

  it("K2: a legacy local batch stays local under an external workspace and never egresses", async () => {
    const server = createSplitMockServer({ executor: "external" });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_STEPS,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: SPLIT_FIXTURE_IDS.run,
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    renderExternalPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-failed-run-link");
    expect(screen.getByTestId("split-failed-run-link").getAttribute("href")).toContain(
      SPLIT_FIXTURE_IDS.agentEpic,
    );
    expect(screen.queryByTestId("split-batch-steps")).toBeNull();
    expect(screen.queryByTestId("split-egress-hint")).toBeNull();
    expect(screen.queryByTestId("split-call-detail")).toBeNull();
    expect(screen.queryByTestId("split-step-profile-epic")).toBeNull();
    expect(screen.queryByTestId("split-batch-profile-epic")).toBeNull();
    expectNoSplitWrites(server);
    expect(server.externalCallCount()).toBe(0);
  });

  it("K2: failed attempts show the reason, call details, separate reselect and retry with a current-generation binding", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server, 3);
    // The workspace configuration moved to generation 4 after the batch was
    // created; retrying must use an explicit current-generation binding.
    server.setOptions({ generation: 4 });
    renderExternalPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    const failed = await screen.findByTestId("split-generate-failed");
    expect(failed.textContent).toContain("AGENT_FAILED");
    expect(failed.textContent).toContain("The agent failed to run");
    expect(screen.getByTestId("split-failed-call-link")).toBeTruthy();
    expect(screen.queryByTestId("split-failed-run-link")).toBeNull();
    expect(screen.getByTestId("split-call-id").textContent).toBe(FAILED_CALL_ID);
    expect(screen.getByTestId("split-call-error").textContent).toContain(
      "The agent failed to run",
    );
    expect(screen.getByTestId("split-call-profile").textContent).toContain("Epic drafting");
    expect(screen.getByTestId("split-call-template-version").textContent).toContain("2");
    expect(screen.getByTestId("split-call-agent").textContent).toContain("Epic Bot");

    await pickOption(user, "split-batch-profile-epic", /Story drafting/);
    expect(screen.getByTestId("split-batch-profile-staged-epic").textContent).toContain(
      "selected profile",
    );
    expect(screen.getByTestId("split-generate-failed").textContent).toContain("AGENT_FAILED");
    expect(screen.getByTestId("split-switch-manual")).toBeTruthy();
    expect(server.externalCallCount()).toBe(0);

    await user.click(screen.getByTestId("split-generate-epic"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/generate")).toHaveLength(1);
    });
    const body = requestsOf(server, "POST", "/generate")[0]!.body as {
      step: string;
      retry_of: number;
      binding: { profile_id: string; agent_id: string; generation: number };
    };
    expect(body).toEqual({
      step: "epic",
      retry_of: 1,
      binding: {
        profile_id: "p2",
        agent_id: SPLIT_FIXTURE_IDS.agentStory,
        generation: 4,
      },
    });
    expect(server.externalCallCount()).toBe(1);
  });

  it("K2: manual fallback from a failed layer sends the double-empty steps and makes no external call", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    seedFailedExternalBatch(server);
    renderExternalPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-generate-failed");
    await user.click(screen.getByTestId("split-switch-manual"));
    await waitFor(() => {
      expect(requestsOf(server, "PUT", "/tree")).toHaveLength(1);
    });
    const body = requestsOf(server, "PUT", "/tree")[0]!.body as { steps: unknown[] };
    expect(body.steps).toEqual([{ kind: "epic" }, { kind: "story" }, { kind: "issue" }]);
    expect(server.externalCallCount()).toBe(0);
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
  });

  it("K2: cancelling a queued call revokes it in place without a new call or auto-generation", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ executor: "external" });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      executor: "external",
      generation: 3,
      status: "generating",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      steps: SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS,
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: FAILED_CALL_ID,
          status: "pending",
          error_code: "",
        },
      ],
    });
    renderExternalPanel(server, layout, { batchId: SPLIT_FIXTURE_IDS.batch });

    await screen.findByTestId("split-cancel");
    expect(screen.getByTestId("split-call-status").textContent).toContain("Pending");
    await user.click(screen.getByTestId("split-cancel"));
    await waitFor(() => {
      expect(requestsOf(server, "POST", "/cancel")).toHaveLength(1);
    });
    await waitFor(() => {
      expect(screen.getByTestId("split-call-status").textContent).toContain("CANCELLED");
    });
    expect(server.externalCallCount()).toBe(0);
    expect(requestsOf(server, "POST", "/generate")).toHaveLength(0);
  });
});
