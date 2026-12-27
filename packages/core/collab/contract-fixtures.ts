import type {
  CollabAuditRecord,
  CollabContextPack,
  CollabEvent,
  CollabEventActor,
  CollabEventScope,
} from "./schema";

/**
 * Synthetic contract v0.1 samples (desensitized UUIDs copied from the contract
 * examples) used by contract-mock tests and the offline preview/dev harness.
 * No production data or credentials belong here.
 */

export const CONTRACT_TENANT_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
export const CONTRACT_WORKSPACE_ID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
export const CONTRACT_PROJECT_ID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";

export const CONTRACT_SCOPE: CollabEventScope = {
  kind: "project",
  tenant_id: CONTRACT_TENANT_ID,
  workspace_id: CONTRACT_WORKSPACE_ID,
  project_id: CONTRACT_PROJECT_ID,
};

export const CONTRACT_REQUIREMENT_ID = "11111111-1111-4111-8111-111111111111";
export const CONTRACT_BASELINE_ID = "22222222-2222-4222-8222-222222222222";
export const CONTRACT_HANDOVER_ID = "33333333-3333-4333-8333-333333333333";
export const CONTRACT_ITERATION_ID = "44444444-4444-4444-8444-444444444444";
export const CONTRACT_RELEASE_ID = "55555555-5555-4555-8555-555555555555";
export const CONTRACT_PARENT_RELEASE_ID = "55555555-5555-4555-8555-555555555551";
export const CONTRACT_USER_ID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
export const CONTRACT_AGENT_ID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee";
export const CONTRACT_TASK_ID = "ffffffff-ffff-4fff-8fff-ffffffffffff";
export const CONTRACT_STORY_ID = "99999999-9999-4999-8999-999999999999";
export const CONTRACT_EPIC_ID = "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1";
export const CONTRACT_ISSUE_ID = "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1";
export const CONTRACT_RUN_ID = "d1d1d1d1-d1d1-4d1d-8d1d-d1d1d1d1d1d1";
export const CONTRACT_PR_ID = "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1";
export const CONTRACT_CHANGE_ID = "88888888-8888-4888-8888-888888888888";
export const CONTRACT_FILE_ID = "77777777-7777-4777-8777-777777777777";
export const CONTRACT_ACCEPTANCE_ID = "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2";

function actor(type: CollabEventActor["type"], id: string | null, taskId: string | null = null): CollabEventActor {
  return { type, id, task_id: taskId };
}

type FixtureInput = Pick<
  CollabEvent,
  "event_id" | "source" | "stream_id" | "seq" | "type" | "actor" | "occurred_at" | "trace_id" | "refs" | "payload"
>;

function event(input: FixtureInput): CollabEvent {
  return {
    tenant_id: CONTRACT_TENANT_ID,
    scope: { ...CONTRACT_SCOPE },
    schema_version: "v0.1",
    ...input,
  };
}

/** One sample for each of the seven event types in contract v0.1 §10. */
export const CONTRACT_EVENT_SAMPLES: CollabEvent[] = [
  event({
    event_id: "66666666-6666-4666-8666-666666666666",
    source: "demand",
    stream_id: `requirement:${CONTRACT_REQUIREMENT_ID}`,
    seq: 12,
    type: "demand.baseline.confirmed",
    actor: actor("user", CONTRACT_USER_ID),
    occurred_at: "2026-12-27T10:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
    },
    payload: {
      baseline_id: CONTRACT_BASELINE_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      no: 3,
      source_version: 3,
      snapshot: {
        title: "Add audit export",
        target: "handing_over",
        acceptance_criteria: "Audit export completes within the agreed SLA",
        priority: "high",
      },
      target: "handing_over",
      acceptance_refs: [
        {
          kind: "stage_acceptance",
          criteria: "Stage output passes review",
          assignee: CONTRACT_USER_ID,
        },
      ],
      proof: {
        type: "file",
        ref: CONTRACT_FILE_ID,
        note: "Signed baseline record",
      },
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666671",
    source: "demand",
    stream_id: `requirement:${CONTRACT_REQUIREMENT_ID}`,
    seq: 13,
    type: "handover.accepted",
    actor: actor("user", CONTRACT_USER_ID),
    occurred_at: "2026-12-27T12:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      requirement_id: CONTRACT_REQUIREMENT_ID,
      handover_id: CONTRACT_HANDOVER_ID,
    },
    payload: {
      handover_id: CONTRACT_HANDOVER_ID,
      subject: { type: "requirement", id: CONTRACT_REQUIREMENT_ID },
      source_state: "handing_over",
      to_state: "in_development",
      status: "accepted",
      receivers: [{ role: "requirement_owner", user: CONTRACT_USER_ID }],
      source_version: 4,
      proof: {
        type: "file",
        ref: CONTRACT_FILE_ID,
        note: "Handover confirmation",
      },
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666673",
    source: "demand",
    stream_id: `iteration:${CONTRACT_ITERATION_ID}`,
    seq: 4,
    type: "planning.iteration.changed",
    actor: actor("user", CONTRACT_USER_ID),
    occurred_at: "2027-01-04T09:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: { iteration_id: CONTRACT_ITERATION_ID },
    payload: {
      action: "state_changed",
      master: {
        id: CONTRACT_ITERATION_ID,
        scope: CONTRACT_SCOPE,
        name: "Sprint 12",
        start_at: "2027-01-04T00:00:00Z",
        end_at: "2027-01-25T00:00:00Z",
        state: "in_progress",
        source_version: 4,
        source: "demand",
        created_by: CONTRACT_USER_ID,
        updated_at: "2027-01-04T09:00:00Z",
      },
      parent_refs: { release: null, baselines: [], changes: [], iterations: [], stories: [] },
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666674",
    source: "demand",
    stream_id: `release:${CONTRACT_RELEASE_ID}`,
    seq: 4,
    type: "planning.release.changed",
    actor: actor("user", CONTRACT_USER_ID),
    occurred_at: "2027-01-06T09:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      release_id: CONTRACT_RELEASE_ID,
      parent_release_id: CONTRACT_PARENT_RELEASE_ID,
    },
    payload: {
      action: "state_changed",
      master: {
        id: CONTRACT_RELEASE_ID,
        scope: CONTRACT_SCOPE,
        number: "1.2.0",
        kind: "patch",
        parent: CONTRACT_PARENT_RELEASE_ID,
        main: "main",
        target: "release/1.2.0",
        must_merge: true,
        content: [
          { kind: "baseline", id: CONTRACT_BASELINE_ID },
          { kind: "change", id: CONTRACT_CHANGE_ID },
          { kind: "story", id: CONTRACT_STORY_ID },
        ],
        state: "in_development",
        published_at: null,
        closed_at: null,
        source_version: 4,
        source: "demand",
        created_by: CONTRACT_USER_ID,
        updated_at: "2027-01-06T09:00:00Z",
      },
      parent_refs: {
        release: CONTRACT_PARENT_RELEASE_ID,
        baselines: [CONTRACT_BASELINE_ID],
        changes: [CONTRACT_CHANGE_ID],
        iterations: [],
        stories: [CONTRACT_STORY_ID],
      },
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666672",
    source: "execution",
    stream_id: `story:${CONTRACT_STORY_ID}`,
    seq: 7,
    type: "delivery.progress.changed",
    actor: actor("agent", CONTRACT_AGENT_ID, CONTRACT_TASK_ID),
    occurred_at: "2027-01-08T09:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      story_id: CONTRACT_STORY_ID,
      epic_id: CONTRACT_EPIC_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      issue_id: CONTRACT_ISSUE_ID,
      iteration_id: CONTRACT_ITERATION_ID,
      release_id: CONTRACT_RELEASE_ID,
    },
    payload: {
      story_id: CONTRACT_STORY_ID,
      epic_id: CONTRACT_EPIC_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      iteration_id: CONTRACT_ITERATION_ID,
      release_id: CONTRACT_RELEASE_ID,
      issue_id: CONTRACT_ISSUE_ID,
      run_id: CONTRACT_RUN_ID,
      pr_id: CONTRACT_PR_ID,
      state: "in_progress",
      progress: 50,
      test_evidence: [{ type: "test", ref: "test-run-1", note: "Unit tests passed" }],
      source_version: 7,
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666675",
    source: "execution",
    stream_id: `acceptance:${CONTRACT_ACCEPTANCE_ID}`,
    seq: 2,
    type: "delivery.acceptance.changed",
    actor: actor("user", CONTRACT_USER_ID),
    occurred_at: "2027-01-12T09:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      acceptance_id: CONTRACT_ACCEPTANCE_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      story_id: CONTRACT_STORY_ID,
    },
    payload: {
      acceptance_id: CONTRACT_ACCEPTANCE_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      story_id: CONTRACT_STORY_ID,
      acceptance_kind: "final_acceptance",
      round: 1,
      result: "passed",
      decided_by: CONTRACT_USER_ID,
      source: "stage",
      proof: {
        type: "file",
        ref: CONTRACT_FILE_ID,
        note: "Acceptance evidence",
      },
      source_version: 2,
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666676",
    source: "execution",
    stream_id: `release:${CONTRACT_RELEASE_ID}`,
    seq: 5,
    type: "delivery.merge.changed",
    actor: actor("agent", CONTRACT_AGENT_ID, CONTRACT_TASK_ID),
    occurred_at: "2027-01-20T09:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      release_id: CONTRACT_RELEASE_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      story_id: CONTRACT_STORY_ID,
      issue_id: CONTRACT_ISSUE_ID,
      pr_id: CONTRACT_PR_ID,
    },
    payload: {
      release_id: CONTRACT_RELEASE_ID,
      baseline_ids: [CONTRACT_BASELINE_ID],
      story_id: CONTRACT_STORY_ID,
      issue_id: CONTRACT_ISSUE_ID,
      pr_id: CONTRACT_PR_ID,
      source: "feature/1.2",
      target: "main",
      commit: "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
      status: "merged",
      proof: { type: "pr", ref: CONTRACT_PR_ID },
      source_version: 5,
    },
  }),
];

/** Failure/blocker samples for P2-NFR-06 observability display. */
export const CONTRACT_FAILURE_EVENT_SAMPLES: CollabEvent[] = [
  event({
    event_id: "66666666-6666-4666-8666-666666666681",
    source: "execution",
    stream_id: `iteration:${CONTRACT_ITERATION_ID}`,
    seq: 5,
    type: "sync.failed",
    actor: actor("system", null),
    occurred_at: "2027-01-05T10:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: { iteration_id: CONTRACT_ITERATION_ID, release_id: CONTRACT_RELEASE_ID },
    payload: {
      iteration_id: CONTRACT_ITERATION_ID,
      release_id: CONTRACT_RELEASE_ID,
      target: "execution",
      sync_status: "failed",
      failure_reason: "execution projection unavailable",
      retryable: true,
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666682",
    source: "execution",
    stream_id: `story:${CONTRACT_STORY_ID}`,
    seq: 8,
    type: "delivery.progress.changed",
    actor: actor("agent", CONTRACT_AGENT_ID, CONTRACT_TASK_ID),
    occurred_at: "2027-01-08T11:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      story_id: CONTRACT_STORY_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      issue_id: CONTRACT_ISSUE_ID,
    },
    payload: {
      story_id: CONTRACT_STORY_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      baseline_id: CONTRACT_BASELINE_ID,
      issue_id: CONTRACT_ISSUE_ID,
      run_id: CONTRACT_RUN_ID,
      state: "blocked",
      progress: 30,
      blocked_reason: "ROLE_UNMAPPED",
      test_evidence: [],
      source_version: 8,
    },
  }),
  event({
    event_id: "66666666-6666-4666-8666-666666666683",
    source: "execution",
    stream_id: `story:${CONTRACT_STORY_ID}`,
    seq: 9,
    type: "delivery.progress.changed",
    actor: actor("agent", CONTRACT_AGENT_ID, CONTRACT_TASK_ID),
    occurred_at: "2027-01-08T12:00:00Z",
    trace_id: "7d1f1a7c2f4e4a9c",
    refs: {
      story_id: CONTRACT_STORY_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      issue_id: CONTRACT_ISSUE_ID,
    },
    payload: {
      story_id: CONTRACT_STORY_ID,
      requirement_id: CONTRACT_REQUIREMENT_ID,
      issue_id: CONTRACT_ISSUE_ID,
      run_id: CONTRACT_RUN_ID,
      state: "failed",
      progress: 60,
      error: "Agent run exited with code 1",
      test_evidence: [],
      source_version: 9,
    },
  }),
];

/** Audit coverage samples (state transition, config, permission, sync, denial). */
export const CONTRACT_AUDIT_SAMPLES: CollabAuditRecord[] = [
  {
    id: "a0000000-0000-4000-8000-000000000001",
    event_id: null,
    occurred_at: "2027-01-04T09:00:00Z",
    tenant_id: CONTRACT_TENANT_ID,
    workspace_id: CONTRACT_WORKSPACE_ID,
    project_id: CONTRACT_PROJECT_ID,
    category: "collab",
    action: "iteration.transition",
    actor_type: "user",
    actor_id: CONTRACT_USER_ID,
    target_type: "iteration",
    target_id: CONTRACT_ITERATION_ID,
    result: "success",
    reason_code: null,
    metadata: { phase: "applied", from_state: "plan", to_state: "in_progress" },
    request_id: "req-state-1",
    trace_id: null,
    ip: null,
  },
  {
    id: "a0000000-0000-4000-8000-000000000002",
    event_id: null,
    occurred_at: "2027-01-03T08:00:00Z",
    tenant_id: CONTRACT_TENANT_ID,
    workspace_id: CONTRACT_WORKSPACE_ID,
    project_id: CONTRACT_PROJECT_ID,
    category: "collab",
    action: "template.update",
    actor_type: "user",
    actor_id: CONTRACT_USER_ID,
    target_type: "template",
    target_id: CONTRACT_CHANGE_ID,
    result: "success",
    reason_code: null,
    metadata: { phase: "applied", changed_fields: ["states", "stage_gates"] },
    request_id: "req-config-1",
    trace_id: null,
    ip: null,
  },
  {
    id: "a0000000-0000-4000-8000-000000000003",
    event_id: null,
    occurred_at: "2027-01-06T10:00:00Z",
    tenant_id: CONTRACT_TENANT_ID,
    workspace_id: CONTRACT_WORKSPACE_ID,
    project_id: CONTRACT_PROJECT_ID,
    category: "collab",
    action: "policy.update",
    actor_type: "user",
    actor_id: CONTRACT_USER_ID,
    target_type: "policy",
    target_id: CONTRACT_CHANGE_ID,
    result: "success",
    reason_code: null,
    metadata: { phase: "applied", effect: "deny", permission_key: "release.merge" },
    request_id: "req-perm-1",
    trace_id: null,
    ip: null,
  },
  {
    id: "a0000000-0000-4000-8000-000000000004",
    event_id: null,
    occurred_at: "2027-01-05T10:00:00Z",
    tenant_id: CONTRACT_TENANT_ID,
    workspace_id: CONTRACT_WORKSPACE_ID,
    project_id: CONTRACT_PROJECT_ID,
    category: "collab",
    action: "sync.retry",
    actor_type: "agent",
    actor_id: CONTRACT_AGENT_ID,
    target_type: "sync",
    target_id: CONTRACT_ITERATION_ID,
    result: "failure",
    reason_code: "SYNC_UNAVAILABLE",
    metadata: { phase: "applied", event_id: "66666666-6666-4666-8666-666666666681" },
    request_id: "req-sync-1",
    trace_id: null,
    ip: null,
  },
  {
    id: "a0000000-0000-4000-8000-000000000005",
    event_id: null,
    occurred_at: "2027-01-07T11:00:00Z",
    tenant_id: CONTRACT_TENANT_ID,
    workspace_id: CONTRACT_WORKSPACE_ID,
    project_id: CONTRACT_PROJECT_ID,
    category: "collab",
    action: "audit.export",
    actor_type: "agent",
    actor_id: CONTRACT_AGENT_ID,
    target_type: "scope",
    target_id: CONTRACT_PROJECT_ID,
    result: "denied",
    reason_code: "DENIED",
    metadata: { required_permission: "audit.export", route: "GET /audit/export" },
    request_id: "req-deny-1",
    trace_id: null,
    ip: null,
  },
  {
    id: "a0000000-0000-4000-8000-000000000006",
    event_id: null,
    occurred_at: "2027-01-07T12:00:00Z",
    tenant_id: null,
    workspace_id: null,
    project_id: null,
    category: "collab_security",
    action: "request.scope",
    actor_type: "user",
    actor_id: CONTRACT_USER_ID,
    target_type: "scope",
    target_id: null,
    result: "denied",
    reason_code: "NOT_FOUND",
    metadata: { cross_tenant: true, unverified_selection: false },
    request_id: "req-cross-1",
    trace_id: null,
    ip: null,
  },
];

/** Permission-prefiltered task context pack sample (server trace shape). */
export const CONTRACT_CONTEXT_SAMPLE: CollabContextPack = {
  principal: {
    actor_type: "agent",
    actor_id: CONTRACT_AGENT_ID,
    user_id: CONTRACT_USER_ID,
    effective_user_id: CONTRACT_USER_ID,
    agent_id: CONTRACT_AGENT_ID,
    task_id: CONTRACT_TASK_ID,
    tenant_id: CONTRACT_TENANT_ID,
  },
  refs: [
    {
      kind: "requirement_background",
      id: CONTRACT_REQUIREMENT_ID,
      scope: CONTRACT_SCOPE,
      title: "Add audit export",
      version: "3",
      event_id: "66666666-6666-4666-8666-666666666666",
    },
    {
      kind: "solution_version",
      id: CONTRACT_FILE_ID,
      scope: CONTRACT_SCOPE,
      title: "Export pipeline",
      version: "2",
      event_id: "66666666-6666-4666-8666-666666666671",
    },
    {
      kind: "acceptance_criteria",
      id: CONTRACT_ACCEPTANCE_ID,
      scope: CONTRACT_SCOPE,
      title: "Stage output passes review",
      event_id: "66666666-6666-4666-8666-666666666674",
    },
    {
      kind: "decision",
      id: CONTRACT_CHANGE_ID,
      scope: CONTRACT_SCOPE,
      title: "Change request approved",
      event_id: "66666666-6666-4666-8666-666666666674",
    },
    {
      kind: "handover",
      id: CONTRACT_HANDOVER_ID,
      scope: CONTRACT_SCOPE,
      title: "Handover accepted",
      version: "1",
      event_id: "66666666-6666-4666-8666-666666666671",
    },
    {
      kind: "evidence",
      id: CONTRACT_FILE_ID,
      scope: CONTRACT_SCOPE,
      title: "Signed baseline record",
      event_id: "66666666-6666-4666-8666-666666666666",
    },
  ],
  relations: [
    {
      id: "aaaaaaaa-0000-4000-8000-000000000001",
      tenant_id: CONTRACT_TENANT_ID,
      scope: CONTRACT_SCOPE,
      src_kind: "requirement",
      src_id: CONTRACT_REQUIREMENT_ID,
      dst_kind: "solution",
      dst_id: CONTRACT_FILE_ID,
      kind: "implemented_by",
      valid_from: "2027-01-01T00:00:00Z",
      valid_to: null,
      rev: 1,
      created_by: CONTRACT_USER_ID,
    },
    {
      id: "aaaaaaaa-0000-4000-8000-000000000002",
      tenant_id: CONTRACT_TENANT_ID,
      scope: CONTRACT_SCOPE,
      src_kind: "requirement",
      src_id: CONTRACT_REQUIREMENT_ID,
      dst_kind: "acceptance",
      dst_id: CONTRACT_ACCEPTANCE_ID,
      kind: "verified_by",
      valid_from: "2027-01-01T00:00:00Z",
      valid_to: null,
      rev: 1,
      created_by: CONTRACT_USER_ID,
    },
  ],
  valid_at: "2027-01-08T09:00:00Z",
  task_id: null,
};

/** Raw pre-parse wire samples matching the contract envelopes. */
export const CONTRACT_EVENT_LIST_WIRE = {
  items: CONTRACT_EVENT_SAMPLES,
  next_cursor: "eyJrIjoiMjAyNy0wMS0yMFQwOTowMDowMFoiLCJpIjoiNjY2NiJ9",
  trace_id: "7d1f1a7c2f4e4a9c",
};

export const CONTRACT_FAILURE_EVENT_LIST_WIRE = {
  items: [...CONTRACT_EVENT_SAMPLES, ...CONTRACT_FAILURE_EVENT_SAMPLES],
  next_cursor: "",
  trace_id: "7d1f1a7c2f4e4a9c",
};

export const CONTRACT_AUDIT_LIST_WIRE = {
  items: CONTRACT_AUDIT_SAMPLES,
  next_cursor: "",
  trace_id: "7d1f1a7c2f4e4a9c",
};

export const CONTRACT_CONTEXT_WIRE = {
  data: CONTRACT_CONTEXT_SAMPLE,
  allowed_actions: [],
  trace_id: "7d1f1a7c2f4e4a9c",
};
