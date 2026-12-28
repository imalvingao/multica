// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { ApiError, errorCode } from "../../api/errors";
import { setApiInstance } from "../../api";
import { collabStoriesApi } from "./api";
import { collabErrorKey, isPermissionError, isRevisionConflict } from "./errors";
import { MOCK_COLLAB_IDS, createCollabMockServer, createSeedStories } from "./mock";
import {
  EMPTY_STORY_FALLBACK,
  StoryEnvelopeSchema,
  StoryListSchema,
  StorySchema,
  parseCustomFields,
  parseSolutionRefLines,
  storyOwner,
} from "./schema";
import type { ApiClient } from "../../api/client";

const IDS = MOCK_COLLAB_IDS;

const SCOPE = {
  kind: "workspace" as const,
  tenant_id: IDS.tenant,
  workspace_id: IDS.workspace,
};

const SCOPE_QUERY = {
  scope_kind: "workspace" as const,
  tenant_id: IDS.tenant,
  workspace_id: IDS.workspace,
};

function install(server: ReturnType<typeof createCollabMockServer>) {
  setApiInstance(server.client as unknown as ApiClient);
  return server;
}

async function expectApiError(promise: Promise<unknown>, code: string, status: number) {
  try {
    await promise;
    throw new Error("expected ApiError");
  } catch (err) {
    expect(err).toBeInstanceOf(ApiError);
    expect(errorCode(err)).toBe(code);
    expect((err as ApiError).status).toBe(status);
    return err as ApiError;
  }
}

afterEach(() => {
  // Leave no cross-test singleton behind.
  setApiInstance({
    request: () => Promise.reject(new Error("no mock installed")),
  } as unknown as ApiClient);
});

describe("collab story schemas (contract v0.1.1 flat shape)", () => {
  it("fills defaults and degrades malformed or legacy fields", () => {
    const story = StorySchema.parse({
      id: "s1",
      title: "Story",
      type: "unexpected",
      owner_type: "squad",
      owner_id: "owner-1",
      progress: "half",
      solution_refs: ["sol-1", { solution_id: "sol-2", active: false }],
      criteria: [{ text: "criterion one" }, "criterion two"],
      custom: "not-an-object",
      state_linkage: { in_progress: "active", done: 3 },
      links: { issue: { key: "MUL-9" }, sub_issues: "nope" },
      evidence: [{ kind: "test", test_ref: "go test ./..." }],
      missing_evidence: ["run", 9, "pr"],
      trace: "not-an-object",
    });
    expect(story.type).toBe("user_story");
    expect(story.owner_type).toBe("squad");
    expect(story.owner_id).toBe("owner-1");
    expect(storyOwner(story)).toEqual({ kind: "user", id: "owner-1", name: null, email: null });
    expect(story.solution_refs).toEqual(["sol-1", "sol-2"]);
    expect(story.criteria).toEqual(["criterion one", "criterion two"]);
    expect(story.custom).toEqual({});
    expect(story.state_linkage).toEqual({ in_progress: "active" });
    expect(story.links).toEqual([]);
    expect(story.evidence).toHaveLength(1);
    expect(story.evidence[0]?.test_ref).toBe("go test ./...");
    expect(story.missing_evidence).toEqual(["run", "pr"]);
    expect(story.trace).toBeUndefined();
    expect(story.progress).toBe(0);
    expect(story.dispatch).toEqual({
      assignee_type: null,
      assignee_id: null,
      stage: "",
      dispatched_by: null,
      dispatched_at: null,
    });
    expect(story.rev).toBe(1);
    expect(story.allowed_actions).toEqual([]);
  });

  it("accepts legacy nested owner aliases and caps unknown state", () => {
    const story = StorySchema.parse({
      id: "s2",
      owner: { kind: "agent", id: "agent-1" },
      state: "custom_state",
    });
    expect(story.owner_type).toBe("agent");
    expect(story.owner_id).toBe("agent-1");
    expect(storyOwner(story)?.kind).toBe("agent");
    expect(story.state).toBe("custom_state");
  });

  it("unwrap envelopes with data, legacy story, or bare bodies and copies verb allowed_actions", () => {
    const wrapped = StoryEnvelopeSchema.parse({
      data: { id: "s1", title: "Wrapped" },
      allowed_actions: ["update", "archive"],
      trace_id: "trace-1",
    });
    expect(wrapped.story.id).toBe("s1");
    expect(wrapped.allowed_actions).toEqual(["update", "archive"]);
    expect(wrapped.story.allowed_actions).toEqual(["update", "archive"]);
    expect(wrapped.trace_id).toBe("trace-1");

    const aliased = StoryEnvelopeSchema.parse({
      story: { id: "s2", title: "Aliased", allowed_actions: ["dispatch"] },
      trace_id: "trace-2",
    });
    expect(aliased.allowed_actions).toEqual(["dispatch"]);

    const bare = StoryEnvelopeSchema.parse({ id: "s3", title: "Bare" });
    expect(bare.story.id).toBe("s3");
    expect(bare.allowed_actions).toEqual([]);
  });

  it("normalizes malformed list payloads and empty next_cursor", () => {
    expect(StoryListSchema.parse(null).items).toEqual([]);
    expect(StoryListSchema.parse({ items: "bad", next_cursor: "" })).toMatchObject({
      items: [],
      next_cursor: null,
      trace_id: null,
    });
    expect(StoryListSchema.parse({ items: [{ id: "s1" }], next_cursor: "" }).next_cursor).toBeNull();
    const arrayBody = StoryListSchema.parse([{ id: "s1" }]);
    expect(arrayBody.items).toHaveLength(1);
    expect(EMPTY_STORY_FALLBACK("fallback").id).toBe("fallback");
  });

  it("parses solution ref UUID lines and custom field form inputs", () => {
    expect(parseSolutionRefLines("sol-1 | product | 1 | v1.0\n\n  sol-2  ")).toEqual([
      "sol-1",
      "sol-2",
    ]);
    expect(parseCustomFields("")).toEqual({ value: {} });
    expect(parseCustomFields('{"priority":"high"}')).toEqual({ value: { priority: "high" } });
    expect(parseCustomFields("[]")).toEqual({ error: true });
    expect(parseCustomFields("not json")).toEqual({ error: true });
  });

  it("maps contract error codes to collab i18n keys", () => {
    expect(collabErrorKey("REV_CONFLICT")).toBe("errors.REV_CONFLICT");
    expect(collabErrorKey("DENIED")).toBe("errors.DENIED");
    expect(collabErrorKey("UNKNOWN_CODE")).toBeUndefined();
    expect(collabErrorKey(undefined)).toBeUndefined();
  });
});

describe("collabStoriesApi against the contract mock server", () => {
  it("lists stories with scope query params, cursor pagination, and no detail-only fields", async () => {
    const server = install(createCollabMockServer());
    const first = await collabStoriesApi.list({ ...SCOPE_QUERY, limit: 1 });
    expect(first.items).toHaveLength(1);
    expect(first.next_cursor).toBeTruthy();
    expect("allowed_actions" in first).toBe(false);
    expect(server.requests[0]?.path).toBe("/api/collab/v1/stories");
    expect(server.requests.length).toBe(1);
    const rawList = (await server.client.request(
      `/api/collab/v1/stories?scope_kind=workspace&tenant_id=${IDS.tenant}&workspace_id=${IDS.workspace}`,
    )) as { items: Record<string, unknown>[] };
    for (const field of ["links", "evidence", "missing_evidence", "trace", "allowed_actions"]) {
      expect(rawList.items[0]).not.toHaveProperty(field);
    }
    expect(first.items[0]?.allowed_actions).toEqual([]);

    const second = await collabStoriesApi.list({
      ...SCOPE_QUERY,
      limit: 1,
      cursor: first.next_cursor ?? undefined,
    });
    expect(second.items).toHaveLength(1);
    expect(second.items[0]?.id).not.toBe(first.items[0]?.id);

    const last = await collabStoriesApi.list({
      ...SCOPE_QUERY,
      limit: 2,
      cursor: second.next_cursor ?? undefined,
    });
    expect(last.items).toHaveLength(1);
    expect(last.next_cursor).toBeNull();
  });

  it("rejects a cursor reused with changed filters as INVALID_FIELD", async () => {
    install(createCollabMockServer());
    const page = await collabStoriesApi.list({ ...SCOPE_QUERY, limit: 1 });
    const err = await expectApiError(
      collabStoriesApi.list({
        ...SCOPE_QUERY,
        limit: 1,
        type: "enabler_story",
        cursor: page.next_cursor ?? undefined,
      }),
      "INVALID_FIELD",
      400,
    );
    expect((err.body as { field?: string }).field).toBe("cursor");
  });

  it("filters stories by type, owner UUID, state, epic, iteration, and release", async () => {
    const server = install(createCollabMockServer());
    const enablers = await collabStoriesApi.list({ ...SCOPE_QUERY, type: "enabler_story" });
    expect(enablers.items.map((item) => item.id)).toEqual([IDS.story102]);
    const owned = await collabStoriesApi.list({ ...SCOPE_QUERY, owner: IDS.agent2 });
    expect(owned.items.map((item) => item.id)).toEqual([IDS.story102]);
    const done = await collabStoriesApi.list({ ...SCOPE_QUERY, state: "done" });
    expect(done.items.map((item) => item.id)).toEqual([IDS.story103]);
    const epic = await collabStoriesApi.list({ ...SCOPE_QUERY, epic_id: IDS.epic1 });
    expect(epic.items.map((item) => item.id)).toEqual([IDS.story101, IDS.story102]);
    const iteration = await collabStoriesApi.list({
      ...SCOPE_QUERY,
      iteration_id: IDS.iteration1,
    });
    expect(iteration.items.map((item) => item.id)).toEqual([IDS.story101]);
    const release = await collabStoriesApi.list({ ...SCOPE_QUERY, release_id: IDS.release2 });
    expect(release.items.map((item) => item.id)).toEqual([IDS.story103]);
    expect(server.requests.every((req) => req.method === "GET")).toBe(true);
  });

  it("creates a story with scope, epic, wire owner and Idempotency-Key replay", async () => {
    const server = install(createCollabMockServer());
    const input = {
      scope: SCOPE,
      epic: IDS.epic1,
      title: "New story",
      description: "Created from contract test",
      type: "user_story" as const,
      owner: { kind: "user" as const, id: IDS.user1, name: "Synthetic User" },
      criteria: ["Works"],
      solution_refs: [IDS.solution1],
      state: "draft",
      progress: 10,
    };
    const created = await collabStoriesApi.create(input, { idempotencyKey: "key-create-1" });
    expect(created.story.id).toBeTruthy();
    expect(created.story.title).toBe("New story");
    expect(created.story.rev).toBe(1);
    expect(created.story.state).toBe("draft");
    expect(created.story.progress).toBe(10);
    expect(created.story.owner_type).toBe("user");
    expect(created.story.owner_id).toBe(IDS.user1);
    expect(created.allowed_actions).toEqual(["update", "archive", "dispatch"]);
    expect(server.requests[0]?.idempotencyKey).toBe("key-create-1");
    expect(server.requests[0]?.body).toMatchObject({
      scope: SCOPE,
      epic: IDS.epic1,
      title: "New story",
      owner: { type: "user", id: IDS.user1 },
    });
    expect(server.requests[0]?.body).not.toHaveProperty("epic_id");

    const replay = await collabStoriesApi.create(input, { idempotencyKey: "key-create-1" });
    expect(replay.story.id).toBe(created.story.id);
    expect(server.requests[1]?.replayed).toBe(true);

    await expectApiError(
      collabStoriesApi.create({ ...input, title: "Different" }, { idempotencyKey: "key-create-1" }),
      "KEY_REUSED",
      409,
    );
    expect(server.requests[2]?.status).toBe(409);
    expect(server.requests[2]?.code).toBe("KEY_REUSED");
  });

  it("generates an idempotency key on every write when not provided", async () => {
    const server = install(createCollabMockServer());
    await collabStoriesApi.create({
      scope: SCOPE,
      epic: IDS.epic1,
      title: "Auto key",
      type: "user_story",
    });
    expect(server.requests[0]?.idempotencyKey).toBeTruthy();
    expect(server.requests[0]?.idempotencyKey?.length).toBeLessThanOrEqual(255);
  });

  it("validates scope, title, epic, strict fields, and progress as INVALID_FIELD", async () => {
    const server = install(createCollabMockServer());
    const missingTitle = await expectApiError(
      collabStoriesApi.create({
        scope: SCOPE,
        epic: IDS.epic1,
        title: " ",
        type: "user_story",
      }),
      "INVALID_FIELD",
      400,
    );
    expect((missingTitle.body as { field?: string }).field).toBe("title");

    const missingEpic = await expectApiError(
      collabStoriesApi.create({
        scope: SCOPE,
        epic: "",
        title: "No epic",
        type: "user_story",
      }),
      "INVALID_FIELD",
      400,
    );
    expect((missingEpic.body as { field?: string }).field).toBe("epic");

    const missingScope = await expectApiError(
      collabStoriesApi.create({
        epic: IDS.epic1,
        title: "No scope",
        type: "user_story",
      }),
      "INVALID_FIELD",
      400,
    );
    expect((missingScope.body as { field?: string }).field).toBe("scope");

    const badProgress = await expectApiError(
      collabStoriesApi.create({
        scope: SCOPE,
        epic: IDS.epic1,
        title: "Bad progress",
        type: "user_story",
        progress: 101,
      }),
      "INVALID_FIELD",
      400,
    );
    expect((badProgress.body as { field?: string }).field).toBe("progress");

    await expectApiError(
      server.client.request("/api/collab/v1/stories", {
        method: "POST",
        headers: { "Idempotency-Key": "raw-key-1" },
        body: JSON.stringify({
          scope: SCOPE,
          epic: IDS.epic1,
          epic_id: IDS.epic1,
          title: "Legacy field",
          type: "user_story",
        }),
      }),
      "INVALID_FIELD",
      400,
    );
    expect(server.stories).toHaveLength(createSeedStories().length);
  });

  it("updates with If-Match rev, reports REV_CONFLICT, and supports null clearing", async () => {
    const server = install(createCollabMockServer());
    const loaded = await collabStoriesApi.get(IDS.story101);
    expect(loaded.story.rev).toBe(3);
    expect(loaded.allowed_actions).toEqual(["update", "archive", "dispatch"]);
    expect(loaded.story.links.length).toBeGreaterThan(0);
    expect(loaded.story.evidence.length).toBeGreaterThan(0);
    expect(loaded.story.trace?.requirement_id).toBe(IDS.requirement1);
    const updated = await collabStoriesApi.update(
      IDS.story101,
      {
        title: "Updated title",
        description: "Updated description",
        criteria: ["One", "Two"],
        state: "review",
        progress: 80,
        state_linkage: { review: "active" },
      },
      loaded.story.rev,
      { idempotencyKey: "key-update-1" },
    );
    expect(updated.story.title).toBe("Updated title");
    expect(updated.story.description).toBe("Updated description");
    expect(updated.story.rev).toBe(4);
    expect(updated.story.progress).toBe(80);
    expect(updated.story.state_linkage).toEqual({ review: "active" });
    expect(server.requests.at(-1)?.ifMatch).toBe("3");
    expect(server.requests.at(-1)?.body).not.toHaveProperty("epic");

    const conflict = await expectApiError(
      collabStoriesApi.update(IDS.story101, { title: "Stale" }, 3, {
        idempotencyKey: "key-update-2",
      }),
      "REV_CONFLICT",
      409,
    );
    expect(isRevisionConflict(conflict)).toBe(true);

    const cleared = await collabStoriesApi.update(
      IDS.story101,
      {
        owner: null,
        state_linkage: null,
        description: "",
      },
      updated.story.rev,
      { idempotencyKey: "key-update-3" },
    );
    expect(cleared.story.owner_type).toBeNull();
    expect(cleared.story.owner_id).toBeNull();
    expect(cleared.story.state_linkage).toEqual({});
    expect(cleared.story.description).toBe("");

    await expectApiError(
      collabStoriesApi.update(
        IDS.story101,
        { description: null as unknown as string },
        5,
        { idempotencyKey: "key-update-4" },
      ),
      "INVALID_FIELD",
      400,
    );
    const immutable = await expectApiError(
      server.client.request(`/api/collab/v1/stories/${IDS.story101}`, {
        method: "PATCH",
        headers: { "Idempotency-Key": "raw-key-2", "If-Match": "5" },
        body: JSON.stringify({ epic: IDS.epic2 }),
      }),
      "INVALID_FIELD",
      400,
    );
    expect((immutable.body as { field?: string }).field).toBe("epic");
  });

  it("links issues, iteration, release, and evidence, enforcing evidence edge and clearing", async () => {
    install(createCollabMockServer());
    const loaded = await collabStoriesApi.get(IDS.story102);

    const linked = await collabStoriesApi.link(
      IDS.story102,
      { issue: IDS.issue102, iteration: IDS.iteration1, release: IDS.release1, primary: true },
      loaded.story.rev,
      { idempotencyKey: "key-link-1" },
    );
    const issueLink = linked.story.links.find((link) => link.kind === "issue");
    expect(issueLink?.issue_id).toBe(IDS.issue102);
    expect(issueLink?.primary).toBe(true);
    expect(issueLink?.issue_number).toBe(102);
    expect(linked.story.links.find((link) => link.kind === "iteration")?.iteration_id).toBe(
      IDS.iteration1,
    );
    expect(linked.story.links.find((link) => link.kind === "release")?.release_id).toBe(
      IDS.release1,
    );
    expect(linked.story.trace?.iteration).toBe(IDS.iteration1);
    expect(linked.story.trace?.release).toBe(IDS.release1);

    const evidence = await collabStoriesApi.link(
      IDS.story102,
      { evidence: { issue: IDS.issue102, test: "go test ./internal/collabv1" } },
      linked.story.rev,
      { idempotencyKey: "key-link-evidence-1" },
    );
    expect(evidence.story.evidence.some((item) => item.kind === "test")).toBe(true);
    expect(evidence.story.missing_evidence).toEqual(["run", "pr", "delivery"]);

    const other = await collabStoriesApi.get(IDS.story103);
    const edge = await expectApiError(
      collabStoriesApi.link(
        IDS.story103,
        { evidence: { issue: IDS.issue102, delivery: "Unlinked issue" } },
        other.story.rev,
        { idempotencyKey: "key-link-evidence-2" },
      ),
      "INVALID_EDGE",
      422,
    );
    expect((edge.body as { field?: string }).field).toBe("evidence.issue");

    await expectApiError(
      collabStoriesApi.link(IDS.story103, {}, other.story.rev, {
        idempotencyKey: "key-link-empty",
      }),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabStoriesApi.link(IDS.story103, { primary: true }, other.story.rev, {
        idempotencyKey: "key-link-primary",
      }),
      "INVALID_FIELD",
      400,
    );

    const cleared = await collabStoriesApi.link(
      IDS.story102,
      { issue: null, iteration: null, release: null },
      evidence.story.rev,
      { idempotencyKey: "key-link-clear" },
    );
    expect(cleared.story.links.some((link) => link.kind === "issue")).toBe(false);
    expect(cleared.story.links.some((link) => link.kind === "iteration")).toBe(false);
    expect(cleared.story.links.some((link) => link.kind === "release")).toBe(false);
    expect(cleared.story.evidence.some((item) => item.source === "upstream")).toBe(false);
  });

  it("dispatches issue, sub-issues, assignee, and stage with wire receiver fields", async () => {
    const server = install(createCollabMockServer());
    const loaded = await collabStoriesApi.get(IDS.story102);
    const dispatched = await collabStoriesApi.dispatch(
      IDS.story102,
      {
        issue: IDS.issue102,
        sub_issues: [IDS.issue103],
        assignee: { kind: "agent", id: IDS.agent1, name: null, email: null },
        stage: "execution",
      },
      loaded.story.rev,
      { idempotencyKey: "key-dispatch-1" },
    );
    expect(dispatched.story.dispatch.assignee_type).toBe("agent");
    expect(dispatched.story.dispatch.assignee_id).toBe(IDS.agent1);
    expect(dispatched.story.dispatch.stage).toBe("execution");
    expect(dispatched.story.dispatch.dispatched_at).toBeTruthy();
    expect(dispatched.story.links.filter((link) => link.kind === "issue")).toHaveLength(2);
    expect(dispatched.story.links.find((link) => link.issue_id === IDS.issue102)?.primary).toBe(
      true,
    );
    expect(dispatched.story.rev).toBe(loaded.story.rev + 1);
    const body = server.requests.at(-1)?.body as Record<string, unknown>;
    expect(body.assignee).toEqual({ type: "agent", id: IDS.agent1 });
    expect(body.issue).toBe(IDS.issue102);
    expect(body.sub_issues).toEqual([IDS.issue103]);

    await expectApiError(
      collabStoriesApi.dispatch(IDS.story102, {}, dispatched.story.rev, {
        idempotencyKey: "key-dispatch-2",
      }),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      server.client.request(`/api/collab/v1/stories/${IDS.story102}/dispatch`, {
        method: "POST",
        headers: {
          "Idempotency-Key": "raw-key-dispatch",
          "If-Match": String(dispatched.story.rev),
        },
        body: JSON.stringify({ generate_issue: true }),
      }),
      "INVALID_FIELD",
      400,
    );
  });

  it("archives with If-Match returning an envelope with empty allowed_actions, then hides it from active lists only", async () => {
    const server = install(createCollabMockServer());
    const result = await collabStoriesApi.archive(IDS.story103, 2, {
      idempotencyKey: "key-archive-1",
    });
    expect(result).not.toBeNull();
    expect(result?.story.rev).toBe(3);
    expect(result?.story.archived_at).toBeTruthy();
    expect(result?.allowed_actions).toEqual([]);
    expect(result?.story.allowed_actions).toEqual([]);

    // Replaying the same idempotency key returns the stored response without bumping rev again.
    const replay = await collabStoriesApi.archive(IDS.story103, 2, {
      idempotencyKey: "key-archive-1",
    });
    expect(replay?.story.rev).toBe(3);
    expect(replay?.story.archived_at).toBe(result?.story.archived_at);
    expect(server.requests.at(-1)?.replayed).toBe(true);

    // Default list hides archived stories, while include_archived still returns them.
    const list = await collabStoriesApi.list(SCOPE_QUERY);
    expect(list.items.map((item) => item.id)).not.toContain(IDS.story103);
    const archivedList = (await server.client.request(
      `/api/collab/v1/stories?scope_kind=workspace&tenant_id=${IDS.tenant}&workspace_id=${IDS.workspace}&include_archived=true`,
    )) as { items: Record<string, unknown>[] };
    const archivedItem = archivedList.items.find((item) => item.id === IDS.story103);
    expect(archivedItem?.rev).toBe(3);
    expect(archivedItem?.archived_at).toBe(result?.story.archived_at);

    // Archived detail stays readable with empty allowed_actions.
    const detail = await collabStoriesApi.get(IDS.story103);
    expect(detail.story.rev).toBe(3);
    expect(detail.story.archived_at).toBe(result?.story.archived_at);
    expect(detail.allowed_actions).toEqual([]);
    expect(detail.story.allowed_actions).toEqual([]);

    // New keys with the current rev reject every mutation as INVALID_EDGE rather than NOT_FOUND.
    await expectApiError(
      collabStoriesApi.update(IDS.story103, { title: "Nope" }, 3, {
        idempotencyKey: "key-archive-patch",
      }),
      "INVALID_EDGE",
      422,
    );
    await expectApiError(
      collabStoriesApi.link(IDS.story103, { release: IDS.release1 }, 3, {
        idempotencyKey: "key-archive-links",
      }),
      "INVALID_EDGE",
      422,
    );
    await expectApiError(
      collabStoriesApi.dispatch(
        IDS.story103,
        { assignee: { kind: "agent", id: IDS.agent1, name: null, email: null }, stage: "review" },
        3,
        { idempotencyKey: "key-archive-dispatch" },
      ),
      "INVALID_EDGE",
      422,
    );
    await expectApiError(
      collabStoriesApi.archive(IDS.story103, 3, { idempotencyKey: "key-archive-again" }),
      "INVALID_EDGE",
      422,
    );

    // Stale If-Match on an active story remains REV_CONFLICT (409), not INVALID_EDGE.
    await expectApiError(
      collabStoriesApi.update(IDS.story102, { title: "Stale" }, 0, {
        idempotencyKey: "key-stale-patch",
      }),
      "REV_CONFLICT",
      409,
    );
    await expectApiError(
      collabStoriesApi.archive(IDS.story102, 0, { idempotencyKey: "key-stale-archive" }),
      "REV_CONFLICT",
      409,
    );
  });

  it("preserves explicit non-primary issue links and promotes exactly one primary on request", async () => {
    install(createCollabMockServer());
    const loaded = await collabStoriesApi.get(IDS.story102);
    const first = await collabStoriesApi.link(
      IDS.story102,
      { issue: IDS.issue102, primary: false },
      loaded.story.rev,
      { idempotencyKey: "key-nonprimary-1" },
    );
    expect(first.story.links).toHaveLength(1);
    expect(first.story.links[0]).toMatchObject({
      kind: "issue",
      issue_id: IDS.issue102,
      primary: false,
    });

    const second = await collabStoriesApi.link(
      IDS.story102,
      { issue: IDS.issue103, primary: false },
      first.story.rev,
      { idempotencyKey: "key-nonprimary-2" },
    );
    const nonPrimaryIssues = second.story.links.filter((link) => link.kind === "issue");
    expect(nonPrimaryIssues).toHaveLength(2);
    expect(nonPrimaryIssues.every((link) => !link.primary)).toBe(true);
    expect(second.story.trace?.issues).toEqual([IDS.issue102, IDS.issue103]);

    const promoted = await collabStoriesApi.link(
      IDS.story102,
      { issue: IDS.issue103, primary: true },
      second.story.rev,
      { idempotencyKey: "key-nonprimary-promote" },
    );
    expect(promoted.story.links.filter((link) => link.kind === "issue" && link.primary)).toHaveLength(1);
    expect(
      promoted.story.links.find((link) => link.kind === "issue" && link.issue_id === IDS.issue103)
        ?.primary,
    ).toBe(true);
    expect(
      promoted.story.links.find((link) => link.kind === "issue" && link.issue_id === IDS.issue102)
        ?.primary,
    ).toBe(false);

    const switched = await collabStoriesApi.link(
      IDS.story102,
      { issue: IDS.issue102, primary: true },
      promoted.story.rev,
      { idempotencyKey: "key-nonprimary-switch" },
    );
    const refreshed = await collabStoriesApi.get(IDS.story102);
    expect(switched.story.rev).toBe(refreshed.story.rev);
    const primaries = refreshed.story.links.filter((link) => link.kind === "issue" && link.primary);
    expect(primaries).toHaveLength(1);
    expect(primaries[0]?.issue_id).toBe(IDS.issue102);
    expect(
      refreshed.story.links.find((link) => link.kind === "issue" && link.issue_id === IDS.issue103)
        ?.primary,
    ).toBe(false);
  });

  it("returns DENIED when the permission set omits the action and UNAUTHENTICATED without identity", async () => {
    const server = install(createCollabMockServer({ allowedActions: ["story.read"] }));
    const detail = await collabStoriesApi.get(IDS.story102);
    expect(detail.allowed_actions).toEqual([]);
    const list = await collabStoriesApi.list(SCOPE_QUERY);
    expect("allowed_actions" in list).toBe(false);
    const denied = await expectApiError(
      collabStoriesApi.create({
        scope: SCOPE,
        epic: IDS.epic1,
        title: "Nope",
        type: "user_story",
      }),
      "DENIED",
      403,
    );
    expect(isPermissionError(denied)).toBe(true);

    server.setUnauthenticated(true);
    await expectApiError(collabStoriesApi.list(SCOPE_QUERY), "UNAUTHENTICATED", 401);
  });

  it("serves the execution-side projection from /execution/stories", async () => {
    const server = install(createCollabMockServer());
    const projection = await collabStoriesApi.listExecution({
      ...SCOPE_QUERY,
      type: "enabler_story",
    });
    expect(projection.items.map((item) => item.id)).toEqual([IDS.story102]);
    expect(server.requests[0]?.path).toBe("/api/collab/v1/execution/stories");
    const rawProjection = (await server.client.request(
      `/api/collab/v1/execution/stories?scope_kind=workspace&tenant_id=${IDS.tenant}&workspace_id=${IDS.workspace}`,
    )) as { items: Record<string, unknown>[] };
    expect(rawProjection.items[0]).not.toHaveProperty("trace");
  });

  it("falls back to an empty page when the response body is malformed", async () => {
    setApiInstance({
      request: async () => ({ items: "corrupt" }),
    } as unknown as ApiClient);
    const result = await collabStoriesApi.list(SCOPE_QUERY);
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBeNull();
  });
});
