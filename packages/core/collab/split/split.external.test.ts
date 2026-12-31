// @vitest-environment node
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { beforeEach, describe, expect, it } from "vitest";
import { setApiInstance } from "../../api";
import { ApiError, errorCode } from "../../api/errors";
import { collabSplitApi } from "./api";
import {
  SPLIT_FIXTURE_EXTERNAL_OPTIONS_STEPS,
  SPLIT_FIXTURE_EXTERNAL_UNAVAILABLE_OPTIONS_STEPS,
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_PROFILES,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
  createSplitMockServer,
  splitFixtureNodes,
  splitFixtureExternalBindingStep,
  type MockSplitServer,
} from "./mock";
import {
  parseSplitBatch,
  parseSplitOptions,
  type SplitBatch,
  type SplitStep,
} from "./schema";
import {
  defaultSplitSteps,
  effectiveSplitSteps,
  isManualOnlySteps,
  setSplitStepManual,
  setSplitStepProfile,
  splitAvailableStepOptions,
  splitGenerationErrorKey,
  splitPendingAgentSteps,
  splitStepIsManual,
} from "./steps";
import { wireSplitStepsForExecutor } from "./schema";

const TESTDATA_DIR = fileURLToPath(
  new URL("../../../../server/internal/collabv1/testdata/split_v1/", import.meta.url),
);

function fixtureJson<T = Record<string, unknown>>(name: string): T {
  return JSON.parse(readFileSync(`${TESTDATA_DIR}${name}`, "utf8")) as T;
}

function install(server: MockSplitServer): void {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
  } as never);
}

const SOURCE = {
  kind: "requirement" as const,
  id: SPLIT_FIXTURE_IDS.requirement,
  rev: 5,
};

const BOUND_STEPS: SplitStep[] = [
  { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
  { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory, profile_id: "p2" },
  { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue, profile_id: "p3" },
];

async function expectError(promise: Promise<unknown>, status: number, code: string) {
  await expect(promise).rejects.toMatchObject({ status });
  try {
    await promise;
  } catch (error) {
    expect(errorCode(error as ApiError)).toBe(code);
  }
}

describe("D7 external split contract shapes (frozen A-S fixtures)", () => {
  it("parses the external options response with three selectable profiles per layer", () => {
    const parsed = parseSplitOptions(fixtureJson("options_response_external_profiles.json"));
    expect(parsed.allowed).toBe(true);
    expect(parsed.executor).toBe("external");
    expect(parsed.generation).toBe(3);
    expect(parsed.policy_rev).toBe(4);
    expect(parsed.steps.map((step) => step.kind)).toEqual(["epic", "story", "issue"]);
    expect(parsed.steps.map((step) => step.default_profile_id)).toEqual(["p1", "p2", "p3"]);
    expect(parsed.steps.map((step) => step.default_agent_id)).toEqual([
      SPLIT_FIXTURE_IDS.agentEpic,
      SPLIT_FIXTURE_IDS.agentStory,
      SPLIT_FIXTURE_IDS.agentIssue,
    ]);
    for (const step of parsed.steps) {
      expect(step.agent_available).toBe(true);
      expect(step.manual_allowed).toBe(true);
      expect(step.profiles?.map((profile) => profile.id)).toEqual(["p1", "p2", "p3"]);
    }
    expect(parsed.steps[0]?.profiles?.[0]).toEqual({
      id: "p1",
      label: "Epic drafting",
      model: "model-epic",
      template_version: "2",
      agent_id: SPLIT_FIXTURE_IDS.agentEpic,
    });
    // No URL, key or template body fields are present in the parsed shape.
    const serialized = JSON.stringify(parsed);
    expect(serialized).not.toMatch(/api[_-]?key|secret|https?:\/\//i);
  });

  it("parses the unavailable-layer options response and exposes its blocker", () => {
    const parsed = parseSplitOptions(fixtureJson("options_response_external_unavailable.json"));
    const issue = parsed.steps[2]!;
    expect(issue.kind).toBe("issue");
    expect(issue.agent_available).toBe(false);
    expect(issue.profiles).toEqual([]);
    expect(issue.default_agent_id).toBeNull();
    expect(issue.default_profile_id).toBeNull();
    expect(issue.agent_unavailable_reason).toBe("NO_ELIGIBLE_PROFILE");
    expect(issue.blocker).toEqual({ code: "NO_ELIGIBLE_PROFILE", field: "steps[2].profiles" });
    expect(issue.manual_allowed).toBe(true);
  });

  it("parses external batch snapshots and attempts with call ids but no run ids", () => {
    const batch = parseSplitBatch(fixtureJson("batch_response_external.json"));
    expect(batch.executor).toBe("external");
    expect(batch.generation).toBe(3);
    expect(batch.steps[0]).toMatchObject({
      kind: "epic",
      agent_id: SPLIT_FIXTURE_IDS.agentEpic,
      profile_id: "p1",
      generation: 3,
      model: "model-epic",
      template_digest: "digest-epic-2",
      policy_rev: 4,
    });
    expect(batch.attempts[0]).toMatchObject({
      step: "epic",
      attempt: 1,
      run_id: null,
      call_id: "c0000000-0000-4000-8000-000000000001",
      status: "pending",
      error_code: "",
    });

    const generated = parseSplitBatch(fixtureJson("batch_generate_response_external.json"));
    expect(generated.rev).toBe(3);
    expect(generated.generation).toBe(4);
    expect(generated.steps[1]?.generation).toBe(4);
    expect(generated.attempts.map((attempt) => attempt.step)).toEqual([
      "epic",
      "story",
      "story",
    ]);
    expect(generated.attempts[1]).toMatchObject({
      status: "failed",
      error_code: "AGENT_FAILED",
    });
    expect(generated.attempts[2]).toMatchObject({
      attempt: 2,
      status: "pending",
      run_id: null,
    });
    expect(generated.attempts[2]?.call_id).toBeTruthy();
  });

  it("builds the frozen external create and manual create request bodies", async () => {
    const server = createSplitMockServer({ executor: "external" });
    install(server);

    await collabSplitApi.createBatch({
      source: SOURCE,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: BOUND_STEPS,
      include_children: false,
      executor: "external",
      generation: 3,
    });
    expect(server.requests[0]?.body).toEqual(
      fixtureJson("batch_create_external_request.json"),
    );

    const manualServer = createSplitMockServer({ executor: "external" });
    install(manualServer);
    await collabSplitApi.createBatch({
      source: SOURCE,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: [
        { kind: "epic", agent_id: null, profile_id: null },
        { kind: "story", agent_id: null, profile_id: null },
      ],
      include_children: false,
      executor: "external",
      generation: 3,
    });
    expect(manualServer.requests[0]?.body).toEqual(
      fixtureJson("batch_create_external_manual_request.json"),
    );
  });

  it("never wires server-owned snapshot fields and keeps local request shapes", () => {
    expect(wireSplitStepsForExecutor(SPLIT_FIXTURE_MANUAL_STEPS)).toEqual([
      { kind: "epic", agent_id: null },
      { kind: "story", agent_id: null },
      { kind: "issue", agent_id: null },
    ]);
    expect(
      wireSplitStepsForExecutor(
        [
          { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
          { kind: "story", agent_id: null, profile_id: null },
        ],
        "external",
      ),
    ).toEqual([
      { kind: "epic", profile_id: "p1", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
      { kind: "story" },
    ]);
    const snapshot = {
      ...splitFixtureExternalBindingStep("epic"),
    };
    const wired = wireSplitStepsForExecutor([snapshot], "external")[0]!;
    expect(Object.keys(wired).sort()).toEqual(["agent_id", "kind", "profile_id"]);
  });
});

describe("external step helpers", () => {
  it("offers per-step profiles, supports manual double-empty and pauses after manual", () => {
    const options = {
      executor: "external" as const,
      generation: 3,
      steps: SPLIT_FIXTURE_EXTERNAL_OPTIONS_STEPS,
    };
    const defaults = defaultSplitSteps(options);
    expect(defaults).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
    ]);
    const available = splitAvailableStepOptions(options, "requirement", true);
    expect(available.map((step) => step.kind)).toEqual(["epic", "story", "issue"]);

    const all: SplitStep[] = [
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
      { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory, profile_id: "p2" },
      { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue, profile_id: "p3" },
    ];
    const switched = setSplitStepProfile(all, "story", "p1", SPLIT_FIXTURE_IDS.agentEpic);
    expect(switched[1]).toMatchObject({ profile_id: "p1", agent_id: SPLIT_FIXTURE_IDS.agentEpic });
    const manual = setSplitStepManual(all, "story");
    expect(manual[1]).toEqual({ kind: "story", agent_id: null, profile_id: null });
    expect(splitStepIsManual(manual[1]!)).toBe(true);
    expect(effectiveSplitSteps(manual)).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
      { kind: "story", agent_id: null, profile_id: null },
      { kind: "issue", agent_id: null, profile_id: null },
    ]);
    expect(isManualOnlySteps(setSplitStepManual(all, "epic"))).toBe(true);
    expect(
      splitPendingAgentSteps({
        id: "b",
        rev: 1,
        status: "failed",
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        executor: "external",
        generation: 3,
        steps: manual,
        include_children: false,
        nodes: [],
        attempts: [],
        violations: [],
        tree_hash: "",
        result: null,
      }).map((step) => step.kind),
    ).toEqual(["epic"]);
  });

  it("maps external provider failures to localized keys", () => {
    expect(splitGenerationErrorKey("agent_error.provider_network")).toBe(
      "generate.error.PROVIDER_NETWORK",
    );
    expect(splitGenerationErrorKey("agent_error.provider_server_error")).toBe(
      "generate.error.PROVIDER_SERVER_ERROR",
    );
    expect(splitGenerationErrorKey("agent_error.provider_capacity_or_rate_limit")).toBe(
      "generate.error.PROVIDER_CAPACITY_OR_RATE_LIMIT",
    );
    expect(splitGenerationErrorKey("AGENT_FAILED")).toBe("generate.error.AGENT_FAILED");
  });

  it("exposes the unavailable layer defaults as manual double-empty", () => {
    const options = {
      executor: "external" as const,
      generation: 3,
      steps: SPLIT_FIXTURE_EXTERNAL_UNAVAILABLE_OPTIONS_STEPS,
    };
    expect(defaultSplitSteps(options)).toEqual([
      { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic, profile_id: "p1" },
    ]);
    expect(SPLIT_FIXTURE_PROFILES).toHaveLength(3);
  });
});

describe("external split mock server (D7 simulation)", () => {
  let server: MockSplitServer;
  beforeEach(() => {
    server = createSplitMockServer({ executor: "external" });
    install(server);
  });

  async function createBoundBatch(): Promise<SplitBatch> {
    return collabSplitApi.createBatch({
      source: SOURCE,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: BOUND_STEPS,
      include_children: false,
      executor: "external",
      generation: 3,
    });
  }

  it("creates an external batch with resolved snapshots and a pending call (no run id)", async () => {
    const created = await createBoundBatch();
    expect(created.executor).toBe("external");
    expect(created.generation).toBe(3);
    expect(created.status).toBe("generating");
    expect(created.steps.map((step) => step.profile_id)).toEqual(["p1", "p2", "p3"]);
    expect(created.steps[0]).toMatchObject({
      generation: 3,
      model: "model-epic",
      template_digest: "digest-epic-2",
      policy_rev: 4,
    });
    expect(created.attempts).toHaveLength(1);
    expect(created.attempts[0]).toMatchObject({
      step: "epic",
      attempt: 1,
      run_id: null,
      status: "pending",
    });
    expect(created.attempts[0]?.call_id).toBeTruthy();
    expect(server.externalCallCount()).toBe(1);
  });

  it("creates a manual external batch with double-empty steps and zero calls", async () => {
    const created = await collabSplitApi.createBatch({
      source: SOURCE,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: [
        { kind: "epic", agent_id: null, profile_id: null },
        { kind: "story", agent_id: null, profile_id: null },
      ],
      include_children: false,
      executor: "external",
      generation: 3,
    });
    expect(created.status).toBe("review");
    expect(created.attempts).toEqual([]);
    expect(server.externalCallCount()).toBe(0);
  });

  it("rejects old agent-only requests and generation drift with 409", async () => {
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: [
          { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
        ],
        include_children: false,
        executor: "external",
        generation: 3,
      }),
      409,
      "REV_CONFLICT",
    );
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: BOUND_STEPS,
        include_children: false,
        executor: "external",
        generation: 2,
      }),
      409,
      "REV_CONFLICT",
    );
    // Legacy local requests with agents are rejected while external is enabled.
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: BOUND_STEPS.map((step) => ({
          kind: step.kind,
          agent_id: step.agent_id,
        })),
        include_children: false,
      }),
      409,
      "REV_CONFLICT",
    );
    expect(server.externalCallCount()).toBe(0);
  });

  it("rejects tampered bindings, sub_issue layers and client-owned snapshots", async () => {
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: [
          {
            kind: "epic",
            agent_id: SPLIT_FIXTURE_IDS.agentStory,
            profile_id: "p1",
          },
        ],
        include_children: false,
        executor: "external",
        generation: 3,
      }),
      409,
      "REV_CONFLICT",
    );
    await expectError(
      collabSplitApi.createBatch({
        source: { kind: "story", id: SPLIT_FIXTURE_IDS.existingEpic, rev: 1 },
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: [{ kind: "sub_issue", agent_id: null, profile_id: null }],
        include_children: true,
        executor: "external",
        generation: 3,
      }),
      400,
      "INVALID_FIELD",
    );
    const snapshotStep = splitFixtureExternalBindingStep("epic");
    const raw = await server.client
      .request("/api/collab/v1/split/batches", {
        method: "POST",
        headers: { "Idempotency-Key": crypto.randomUUID() },
        body: JSON.stringify({
          source: SOURCE,
          snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
          executor: "external",
          generation: 3,
          include_children: false,
          steps: [snapshotStep],
        }),
      })
      .catch((error: unknown) => error);
    expect(raw).toBeInstanceOf(ApiError);
    expect(errorCode(raw as ApiError)).toBe("INVALID_FIELD");
    expect(server.externalCallCount()).toBe(0);
  });

  it("rejects a policy-denied binding with 403 and zero egress", async () => {
    const denied = createSplitMockServer({ executor: "external", bindingDenied: true });
    install(denied);
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: BOUND_STEPS,
        include_children: false,
        executor: "external",
        generation: 3,
      }),
      403,
      "FORBIDDEN",
    );
    expect(denied.externalCallCount()).toBe(0);
  });

  it("is fail-closed when external configuration is unavailable (503, zero egress)", async () => {
    const unavailable = createSplitMockServer({ executor: "external", llmUnavailable: true });
    install(unavailable);
    await expectError(
      collabSplitApi.getOptions("requirement", SPLIT_FIXTURE_IDS.requirement),
      503,
      "SPLIT_LLM_UNAVAILABLE",
    );
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: BOUND_STEPS,
        include_children: false,
        executor: "external",
        generation: 3,
      }),
      503,
      "SPLIT_LLM_UNAVAILABLE",
    );
    expect(unavailable.externalCallCount()).toBe(0);

    const unconfigured = createSplitMockServer();
    install(unconfigured);
    await expectError(
      collabSplitApi.createBatch({
        source: SOURCE,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        steps: BOUND_STEPS,
        include_children: false,
        executor: "external",
        generation: 3,
      }),
      503,
      "SPLIT_LLM_UNAVAILABLE",
    );
    expect(unconfigured.externalCallCount()).toBe(0);
  });

  it("retries with the same binding, switches profiles via a binding and refuses reviewed-downstream switches", async () => {
    const created = await createBoundBatch();
    const failed = server.failGeneration(created.id, "AGENT_FAILED");
    expect(failed.status).toBe("failed");
    expect(failed.attempts[0]).toMatchObject({ status: "failed", error_code: "AGENT_FAILED" });

    const retried = await collabSplitApi.generate(
      created.id,
      { step: "epic", retry_of: 1 },
      { ifMatch: failed.rev },
    );
    expect(retried.steps[0]?.profile_id).toBe("p1");
    expect(retried.attempts.at(-1)).toMatchObject({
      step: "epic",
      attempt: 2,
      status: "pending",
      run_id: null,
    });
    expect(server.externalCallCount()).toBe(2);
    const retryBody = server.requests.filter((req) => req.path.includes("/generate")).at(-1)?.body;
    expect(retryBody).toEqual({ step: "epic", retry_of: 1 });

    const failedAgain = server.failGeneration(created.id, "AGENT_FAILED");
    const switched = await collabSplitApi.generate(
      created.id,
      {
        step: "epic",
        retry_of: 2,
        binding: {
          profile_id: "p2",
          agent_id: SPLIT_FIXTURE_IDS.agentStory,
          generation: 3,
        },
      },
      { ifMatch: failedAgain.rev },
    );
    expect(switched.steps[0]).toMatchObject({
      profile_id: "p2",
      agent_id: SPLIT_FIXTURE_IDS.agentStory,
      model: "model-story",
      generation: 3,
    });
    expect(server.externalCallCount()).toBe(3);
    const switchBody = server.requests.filter((req) => req.path.includes("/generate")).at(-1)?.body;
    expect(switchBody).toEqual({
      step: "epic",
      retry_of: 2,
      binding: {
        profile_id: "p2",
        agent_id: SPLIT_FIXTURE_IDS.agentStory,
        generation: 3,
      },
    });

    // A reviewed downstream node blocks a binding change.
    const second = await createBoundBatch();
    const withEpic = server.completeGenerationLayer(second.id, [splitFixtureNodes()[0]!]);
    const withStory = server.completeGenerationLayer(second.id, [
      splitFixtureNodes()[0]!,
      splitFixtureNodes()[1]!,
    ]);
    expect(withEpic.status).toBe("generating");
    expect(withStory.status).toBe("generating");
    const failedSecond = server.failGeneration(second.id, "AGENT_FAILED");
    await expectError(
      collabSplitApi.generate(
        second.id,
        {
          step: "story",
          binding: {
            profile_id: "p1",
            agent_id: SPLIT_FIXTURE_IDS.agentEpic,
            generation: 3,
          },
        },
        { ifMatch: failedSecond.rev },
      ),
      409,
      "REV_CONFLICT",
    );
  });

  it("requires a fresh binding after generation drift and keeps old calls unresolved", async () => {
    const created = await createBoundBatch();
    const failed = server.failGeneration(created.id, "AGENT_TIMEOUT");
    server.setOptions({ generation: 4 });
    await expectError(
      collabSplitApi.generate(
        created.id,
        { step: "epic", retry_of: 1 },
        { ifMatch: failed.rev },
      ),
      409,
      "REV_CONFLICT",
    );
    expect(server.externalCallCount()).toBe(1);
    const rebound = await collabSplitApi.generate(
      created.id,
      {
        step: "epic",
        retry_of: 1,
        binding: {
          profile_id: "p1",
          agent_id: SPLIT_FIXTURE_IDS.agentEpic,
          generation: 4,
        },
      },
      { ifMatch: failed.rev },
    );
    expect(rebound.steps[0]?.generation).toBe(4);
    expect(rebound.generation).toBe(4);
    expect(server.externalCallCount()).toBe(2);
  });

  it("preserves snapshots on tree save, clears bindings for manual steps and rejects binding changes", async () => {
    const created = await createBoundBatch();
    const failed = server.failGeneration(created.id, "AGENT_FAILED");
    const saved = await collabSplitApi.putTree(
      created.id,
      {
        nodes: [splitFixtureNodes()[0]!],
        steps: BOUND_STEPS,
        include_children: false,
        executor: "external",
      },
      { rev: failed.rev },
    );
    expect(saved.steps[0]).toMatchObject({
      profile_id: "p1",
      agent_id: SPLIT_FIXTURE_IDS.agentEpic,
      generation: 3,
      model: "model-epic",
    });
    const treeBody = server.requests.filter((req) => req.path.endsWith("/tree")).at(-1)?.body as {
      steps: unknown[];
    };
    expect(treeBody.steps[0]).toEqual({
      kind: "epic",
      profile_id: "p1",
      agent_id: SPLIT_FIXTURE_IDS.agentEpic,
    });

    await expectError(
      collabSplitApi.putTree(
        created.id,
        {
          nodes: [],
          steps: [
            { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentStory, profile_id: "p1" },
            BOUND_STEPS[1]!,
            BOUND_STEPS[2]!,
          ],
          include_children: false,
          executor: "external",
        },
        { rev: saved.rev },
      ),
      409,
      "REV_CONFLICT",
    );

    const cleared = await collabSplitApi.putTree(
      created.id,
      {
        nodes: [],
        steps: [
          { kind: "epic", agent_id: null, profile_id: null },
          { kind: "story", agent_id: null, profile_id: null },
          { kind: "issue", agent_id: null, profile_id: null },
        ],
        include_children: false,
        executor: "external",
      },
      { rev: saved.rev },
    );
    expect(cleared.steps.every((step) => step.profile_id == null && step.agent_id == null)).toBe(true);
    expect(cleared.status).toBe("review");
  });

  it("revokes queued attempts without sending and rejects local batch bindings", async () => {
    const created = await createBoundBatch();
    const cancelled = await collabSplitApi.cancel(created.id, { ifMatch: created.rev });
    expect(cancelled.status).toBe("review");
    expect(cancelled.attempts[0]).toMatchObject({
      status: "failed",
      error_code: "CANCELLED",
    });
    expect(server.externalCallCount()).toBe(1);

    const local = createSplitMockServer();
    install(local);
    const localBatch = local.seedBatch({
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      status: "failed",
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
    await expectError(
      collabSplitApi.generate(
        localBatch.id,
        {
          step: "epic",
          binding: {
            profile_id: "p1",
            agent_id: SPLIT_FIXTURE_IDS.agentEpic,
            generation: 3,
          },
        },
        { ifMatch: localBatch.rev },
      ),
      409,
      "REV_CONFLICT",
    );
    expect(local.externalCallCount()).toBe(0);
  });
});
