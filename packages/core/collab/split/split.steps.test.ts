// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, setApiInstance } from "../../api";
import { errorCode } from "../../api/errors";
import { collabSplitApi } from "./api";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
  SPLIT_FIXTURE_STEPS,
  createSplitMockServer,
  splitFixtureNodes,
  type MockSplitServer,
} from "./mock";
import {
  SPLIT_POLL_BASE_MS,
  SPLIT_POLL_MAX_MS,
  splitBatchQueryOptions,
  splitPollInterval,
} from "./queries";
import type { SplitStep } from "./schema";
import {
  canStartWithAgents,
  defaultSplitSteps,
  effectiveSplitSteps,
  isManualOnlySteps,
  setSplitStepAgent,
  splitAvailableStepOptions,
  splitAvailableSteps,
  splitStepsToEndpoint,
  splitAttemptRun,
  splitGenerationErrorKey,
  splitLatestFailedAttempt,
  splitPendingAgentSteps,
  splitStepKindsForSource,
  splitStepsPausedAt,
} from "./steps";

function install(server: MockSplitServer): void {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
  } as never);
}

const CHOICES: SplitStep[] = [
  { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
  { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory },
  { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
];

describe("split step selection helpers", () => {
  it("defaults to the next layer and extends through the chosen endpoint", () => {
    const server = createSplitMockServer();
    const options = server.getOptions();
    expect(defaultSplitSteps({ steps: options.steps })).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
    ]);
    expect(defaultSplitSteps(null)).toEqual([]);

    const all = splitAvailableSteps(options, "requirement", false);
    expect(all).toEqual(SPLIT_FIXTURE_STEPS);
    expect(splitStepsToEndpoint(all, "story")).toEqual(SPLIT_FIXTURE_STEPS.slice(0, 2));
    expect(splitStepsToEndpoint(all, "issue")).toEqual(SPLIT_FIXTURE_STEPS);
    expect(splitStepsToEndpoint(all, null)).toEqual(SPLIT_FIXTURE_STEPS.slice(0, 1));

    // Execution sub-issues join the available layers only when enabled.
    expect(splitAvailableStepOptions(options, "requirement", false).map((step) => step.kind)).toEqual([
      "epic",
      "story",
      "issue",
    ]);
    expect(splitAvailableStepOptions(options, "requirement", true).map((step) => step.kind)).toEqual([
      "epic",
      "story",
      "issue",
      "sub_issue",
    ]);
    const storyOptions = { steps: [{ kind: "issue" as const, default_agent_id: null, manual_allowed: true }] };
    expect(splitAvailableStepOptions(storyOptions, "story", false).map((step) => step.kind)).toEqual(["issue"]);
    expect(splitAvailableStepOptions(storyOptions, "story", true).map((step) => step.kind)).toEqual([
      "issue",
      "sub_issue",
    ]);
    expect(splitAvailableStepOptions(storyOptions, "story", true, SPLIT_FIXTURE_IDS.existingEpic).map((step) => step.kind)).toEqual([
      "issue",
    ]);
  });

  it("lists source layer kinds and honours the include-children switch", () => {
    expect(splitStepKindsForSource("requirement")).toEqual(["epic", "story", "issue"]);
    expect(splitStepKindsForSource("requirement", true)).toEqual([
      "epic",
      "story",
      "issue",
      "sub_issue",
    ]);
    expect(splitStepKindsForSource("epic")).toEqual(["story", "issue"]);
    expect(splitStepKindsForSource("story")).toEqual(["issue"]);
    expect(splitStepKindsForSource("story", false, SPLIT_FIXTURE_IDS.existingEpic)).toEqual([
      "sub_issue",
    ]);
  });

  it("pauses generation at the first manual layer and forces later layers manual", () => {
    const withManualStory = setSplitStepAgent(CHOICES, "story", null);
    expect(effectiveSplitSteps(withManualStory)).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: null },
      { kind: "issue", agent_id: null },
    ]);
    expect(splitStepsPausedAt(withManualStory)).toBe("story");
    expect(canStartWithAgents(withManualStory)).toBe(true);
    expect(isManualOnlySteps(withManualStory)).toBe(false);

    // Switching the paused layer back to an agent restores later choices.
    const restored = setSplitStepAgent(withManualStory, "story", SPLIT_FIXTURE_IDS.agentStory);
    expect(effectiveSplitSteps(restored)).toEqual(CHOICES);
    expect(splitStepsPausedAt(restored)).toBeNull();

    const manualOnly = effectiveSplitSteps(setSplitStepAgent(CHOICES, "epic", null));
    expect(manualOnly.every((step) => step.agent_id === null)).toBe(true);
    expect(splitStepsPausedAt(manualOnly)).toBe("epic");
    expect(canStartWithAgents(manualOnly)).toBe(false);
    expect(isManualOnlySteps(manualOnly)).toBe(true);
  });

  it("keeps other layers untouched when switching one layer's agent", () => {
    const switched = setSplitStepAgent(CHOICES, "issue", SPLIT_FIXTURE_IDS.agentEpic);
    expect(switched).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory },
      { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
    ]);
  });

  it("maps generation failure codes to localized keys with a generic fallback", () => {
    expect(splitGenerationErrorKey("AGENT_INVALID_OUTPUT")).toBe(
      "generate.error.AGENT_INVALID_OUTPUT",
    );
    expect(splitGenerationErrorKey("agent_timeout")).toBe("generate.error.AGENT_TIMEOUT");
    expect(splitGenerationErrorKey("AGENT_FAILED")).toBe("generate.error.AGENT_FAILED");
    expect(splitGenerationErrorKey("CANCELLED")).toBe("generate.error.CANCELLED");
    expect(splitGenerationErrorKey("SOMETHING_ELSE")).toBe("generate.error.GENERIC");
    expect(splitGenerationErrorKey(null)).toBe("generate.error.GENERIC");
  });

  it("resolves attempt run links and failed attempts", () => {
    const attempt = {
      step: "epic" as const,
      attempt: 2,
      run_id: SPLIT_FIXTURE_IDS.run,
      status: "failed",
      error_code: "AGENT_INVALID_OUTPUT",
    };
    expect(splitAttemptRun(attempt, CHOICES)).toEqual({
      runId: SPLIT_FIXTURE_IDS.run,
      step: "epic",
      agentId: SPLIT_FIXTURE_IDS.agentEpic,
    });
    expect(splitAttemptRun({ ...attempt, run_id: null }, CHOICES)).toBeNull();
    expect(
      splitLatestFailedAttempt([
        { ...attempt, attempt: 1, error_code: "CANCELLED" },
        { ...attempt, attempt: 2, error_code: "AGENT_TIMEOUT" },
        { ...attempt, attempt: 3, status: "succeeded", error_code: "" },
      ]),
    ).toMatchObject({ attempt: 2, error_code: "AGENT_TIMEOUT" });
  });

  it("backs off polling from 2s to 10s by completed polls and stops at terminal states", () => {
    expect(splitPollInterval({ status: "generating" }, 0, 0)).toBe(SPLIT_POLL_BASE_MS);
    expect(splitPollInterval({ status: "generating" }, 0, 1)).toBe(SPLIT_POLL_BASE_MS * 2);
    expect(splitPollInterval({ status: "generating" }, 0, 2)).toBe(SPLIT_POLL_BASE_MS * 4);
    expect(splitPollInterval({ status: "generating" }, 0, 3)).toBe(SPLIT_POLL_MAX_MS);
    expect(splitPollInterval({ status: "generating" }, 0, 12)).toBe(SPLIT_POLL_MAX_MS);
    expect(splitPollInterval({ status: "failed" }, 0, 0)).toBe(false);
    expect(splitPollInterval({ status: "review" }, 0, 0)).toBe(false);
  });

  it("wires poll-count and failure backoff through the batch query interval", () => {
    const options = splitBatchQueryOptions({}, "batch-1");
    const interval = options.refetchInterval as (query: {
      state: { data: { status: string }; fetchFailureCount: number; dataUpdateCount: number };
    }) => number | false;
    const generating = { status: "generating" };
    expect(interval({ state: { data: generating, fetchFailureCount: 0, dataUpdateCount: 1 } })).toBe(
      SPLIT_POLL_BASE_MS,
    );
    expect(interval({ state: { data: generating, fetchFailureCount: 0, dataUpdateCount: 2 } })).toBe(
      SPLIT_POLL_BASE_MS * 2,
    );
    expect(interval({ state: { data: generating, fetchFailureCount: 0, dataUpdateCount: 4 } })).toBe(
      SPLIT_POLL_MAX_MS,
    );
    expect(interval({ state: { data: generating, fetchFailureCount: 2, dataUpdateCount: 1 } })).toBe(
      SPLIT_POLL_BASE_MS * 4,
    );
    expect(interval({ state: { data: { status: "failed" }, fetchFailureCount: 0, dataUpdateCount: 1 } })).toBe(
      false,
    );
  });
});

describe("split step generation mock flow", () => {
  let server: MockSplitServer;
  beforeEach(() => {
    server = createSplitMockServer();
    install(server);
  });

  async function startAgentBatch(steps: SplitStep[]) {
    return collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps,
      include_children: false,
    });
  }

  it("rejects agent steps that follow a manual layer", async () => {
    await expect(
      startAgentBatch([
        { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
        { kind: "story", agent_id: null },
        { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
      ]),
    ).rejects.toMatchObject({ status: 400 });
    try {
      await startAgentBatch([
        { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
        { kind: "story", agent_id: null },
        { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
      ]);
    } catch (error) {
      expect(errorCode(error as ApiError)).toBe("INVALID_FIELD");
    }
  });

  it("runs distinct agents per layer, pauses at a manual layer, and keeps run ids", async () => {
    const created = await startAgentBatch([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory },
      { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
    ]);
    expect(created.status).toBe("generating");
    expect(created.steps.map((step) => step.agent_id)).toEqual([
      SPLIT_FIXTURE_IDS.agentEpic,
      SPLIT_FIXTURE_IDS.agentStory,
      SPLIT_FIXTURE_IDS.agentIssue,
    ]);
    expect(created.attempts).toHaveLength(1);
    expect(created.attempts[0]?.run_id).toBeTruthy();

    const afterEpic = server.completeGenerationLayer(created.id, [
      splitFixtureNodes()[0]!,
    ]);
    expect(afterEpic.status).toBe("generating");
    expect(afterEpic.steps.length).toBe(3);
    expect(afterEpic.attempts.map((attempt) => attempt.step)).toEqual(["epic", "story"]);
    expect(afterEpic.attempts[0]?.status).toBe("succeeded");
    expect(afterEpic.attempts[1]?.run_id).not.toBe(afterEpic.attempts[0]?.run_id);

    const story = { ...splitFixtureNodes()[1]!, local_id: "s1", parent_local_id: "e1" };
    const afterStory = server.completeGenerationLayer(created.id, [story]);
    expect(afterStory.attempts.map((attempt) => attempt.step)).toEqual([
      "epic",
      "story",
      "issue",
    ]);
    const afterIssue = server.completeGenerationLayer(created.id, [
      {
        ...splitFixtureNodes()[1]!,
        local_id: "i1",
        parent_local_id: "s1",
        kind: "issue",
        fields: { ...splitFixtureNodes()[1]!.fields, title: "Main issue", type: null },
      },
    ]);
    expect(afterIssue.status).toBe("review");
    expect(afterIssue.nodes.map((node) => node.local_id)).toEqual(["e1", "s1", "i1"]);
  });

  it("does not overwrite existing edited nodes when a later layer completes", async () => {
    // A manually reviewed batch with an edited epic is regenerated: the
    // server-side merge keeps the edited node and only appends missing ones.
    const created = await startAgentBatch(SPLIT_FIXTURE_MANUAL_STEPS);
    const editedEpic = {
      ...splitFixtureNodes()[0]!,
      fields: { ...splitFixtureNodes()[0]!.fields, title: "Edited epic" },
    };
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes: [editedEpic], steps: created.steps, include_children: false },
      { rev: created.rev },
    );
    const generated = await collabSplitApi.generate(created.id, { step: "epic" });
    expect(generated.status).toBe("generating");
    const afterStory = server.completeGenerationLayer(created.id, [
      splitFixtureNodes()[0]!,
      splitFixtureNodes()[1]!,
    ]);
    expect(saved.rev).toBeLessThan(afterStory.rev);
    expect(afterStory.status).toBe("review");
    expect(afterStory.nodes.find((node) => node.local_id === "e1")?.fields.title).toBe(
      "Edited epic",
    );
    expect(afterStory.nodes.map((node) => node.local_id)).toEqual(["e1", "s1"]);
  });

  it("stops agent generation at a manual layer", async () => {
    const created = await startAgentBatch([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story", agent_id: null },
      { kind: "issue", agent_id: null },
    ]);
    const done = server.completeGenerationLayer(created.id, [splitFixtureNodes()[0]!]);
    expect(done.status).toBe("review");
    expect(done.attempts).toHaveLength(1);
    expect(done.steps.filter((step) => step.agent_id !== null).map((step) => step.kind)).toEqual([
      "epic",
    ]);
  });

  it("retries a failed layer with retry_of, and cancels an active generation", async () => {
    const created = await startAgentBatch(SPLIT_FIXTURE_STEPS);
    const failed = server.failGeneration(created.id, "AGENT_TIMEOUT");
    expect(failed.status).toBe("failed");
    expect(splitLatestFailedAttempt(failed.attempts)).toMatchObject({
      step: "epic",
      attempt: 1,
      error_code: "AGENT_TIMEOUT",
    });
    expect(splitPendingAgentSteps(failed).map((step) => step.kind)).toEqual([
      "epic",
      "story",
      "issue",
    ]);

    const retried = await collabSplitApi.generate(created.id, { step: "epic", retry_of: 1 });
    expect(retried.status).toBe("generating");
    expect(retried.attempts.at(-1)).toMatchObject({ step: "epic", attempt: 2, status: "running" });

    const cancelled = await collabSplitApi.cancel(created.id);
    expect(cancelled.status).toBe("review");
    expect(cancelled.attempts.at(-1)).toMatchObject({ status: "failed", error_code: "CANCELLED" });
    expect(splitLatestFailedAttempt(cancelled.attempts)?.error_code).toBe("AGENT_TIMEOUT");
  });

  it("returns a manual batch in review with no attempts", async () => {
    const created = await startAgentBatch(SPLIT_FIXTURE_MANUAL_STEPS);
    expect(created.status).toBe("review");
    expect(created.attempts).toEqual([]);
  });
});
