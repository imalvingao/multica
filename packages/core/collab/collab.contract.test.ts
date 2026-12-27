// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { ApiError, errorCode } from "../api/errors";
import { setApiInstance } from "../api";
import { collabStoriesApi } from "./api";
import { collabErrorKey, isPermissionError, isRevisionConflict } from "./errors";
import { createCollabMockServer, createSeedStories } from "./mock";
import {
  EMPTY_STORY_FALLBACK,
  StoryEnvelopeSchema,
  StoryListSchema,
  StorySchema,
  parseCustomFields,
  parseSolutionRefLines,
} from "./schema";
import type { ApiClient } from "../api/client";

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

describe("collab story schemas", () => {
  it("fills defaults and degrades unknown enums", () => {
    const story = StorySchema.parse({
      id: "s1",
      title: "Story",
      type: "unexpected",
      owner: { kind: "squad", id: "x" },
      solution_refs: ["sol-1", { solution_id: "sol-2", active: false }],
      criteria: [{ text: "criterion one" }, "criterion two"],
      custom: "not-an-object",
      links: { issue: { key: "MUL-9" }, sub_issues: "nope" },
      state_options: [{ key: "draft" }],
    });
    expect(story.type).toBe("user_story");
    expect(story.owner.kind).toBe("user");
    expect(story.solution_refs).toEqual([
      { id: "sol-1", type: null, no: null, tag: null, stale: false },
      { id: "sol-2", type: null, no: null, tag: null, stale: true },
    ]);
    expect(story.criteria).toEqual(["criterion one", "criterion two"]);
    expect(story.custom).toEqual({});
    expect(story.links.issue?.identifier).toBe("MUL-9");
    expect(story.links.sub_issues).toEqual([]);
    expect(story.rev).toBe(1);
    expect(story.allowed_actions).toEqual([]);
  });

  it("unwraps envelopes with data, story, or bare bodies and copies allowed_actions", () => {
    const wrapped = StoryEnvelopeSchema.parse({
      data: { id: "s1", title: "Wrapped" },
      allowed_actions: ["story.read"],
      trace_id: "trace-1",
    });
    expect(wrapped.story.id).toBe("s1");
    expect(wrapped.story.allowed_actions).toEqual(["story.read"]);
    expect(wrapped.trace_id).toBe("trace-1");

    const aliased = StoryEnvelopeSchema.parse({
      story: { id: "s2", title: "Aliased", allowed_actions: ["story.update"] },
      trace_id: "trace-2",
    });
    expect(aliased.allowed_actions).toEqual(["story.update"]);

    const bare = StoryEnvelopeSchema.parse({ id: "s3", title: "Bare" });
    expect(bare.story.id).toBe("s3");
    expect(bare.allowed_actions).toEqual([]);
  });

  it("normalizes malformed list payloads to an empty page", () => {
    expect(StoryListSchema.parse(null).items).toEqual([]);
    expect(StoryListSchema.parse({ items: "bad", next_cursor: "" })).toMatchObject({
      items: [],
      next_cursor: null,
      allowed_actions: [],
    });
    const arrayBody = StoryListSchema.parse([{ id: "s1" }]);
    expect(arrayBody.items).toHaveLength(1);
    expect(EMPTY_STORY_FALLBACK("fallback").id).toBe("fallback");
  });

  it("parses and formats solution reference and custom field form inputs", () => {
    expect(parseSolutionRefLines("sol-1 | product | 1 | v1.0\n\nsol-2")).toEqual([
      { id: "sol-1", type: "product", no: 1, tag: "v1.0", stale: false },
      { id: "sol-2", type: null, no: null, tag: null, stale: false },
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
  it("lists stories with scope query params and cursor pagination", async () => {
    const server = install(createCollabMockServer());
    const first = await collabStoriesApi.list({
      scope_kind: "workspace",
      workspace_id: "ws-1",
      limit: 1,
    });
    expect(first.items).toHaveLength(1);
    expect(first.next_cursor).toBeTruthy();
    expect(first.allowed_actions).toContain("story.read");
    expect(server.requests[0]?.path).toBe("/api/collab/v1/stories");
    expect(server.requests.length).toBe(1);

    const second = await collabStoriesApi.list({
      scope_kind: "workspace",
      workspace_id: "ws-1",
      limit: 1,
      cursor: first.next_cursor ?? undefined,
    });
    expect(second.items).toHaveLength(1);
    expect(second.items[0]?.id).not.toBe(first.items[0]?.id);

    const last = await collabStoriesApi.list({
      scope_kind: "workspace",
      workspace_id: "ws-1",
      limit: 2,
      cursor: second.next_cursor ?? undefined,
    });
    expect(last.items).toHaveLength(1);
    expect(last.next_cursor).toBeNull();
  });

  it("rejects a cursor reused with changed filters as INVALID_FIELD", async () => {
    install(createCollabMockServer());
    const page = await collabStoriesApi.list({ limit: 1 });
    const err = await expectApiError(
      collabStoriesApi.list({ limit: 1, type: "enabler_story", cursor: page.next_cursor ?? undefined }),
      "INVALID_FIELD",
      400,
    );
    expect((err.body as { field?: string }).field).toBe("cursor");
  });

  it("filters stories by type, owner kind, state, and epic", async () => {
    const server = install(createCollabMockServer());
    const enablers = await collabStoriesApi.list({ type: "enabler_story" });
    expect(enablers.items.map((item) => item.id)).toEqual(["story-102"]);
    const agents = await collabStoriesApi.list({ owner_kind: "agent" });
    expect(agents.items.map((item) => item.id)).toEqual(["story-102"]);
    const done = await collabStoriesApi.list({ state: "done" });
    expect(done.items.map((item) => item.id)).toEqual(["story-103"]);
    const epic = await collabStoriesApi.list({ epic_id: "epic-1" });
    expect(epic.items.map((item) => item.id)).toEqual(["story-101", "story-102"]);
    expect(server.requests.every((req) => req.method === "GET")).toBe(true);
  });

  it("creates a story with Idempotency-Key and replays the same key", async () => {
    const server = install(createCollabMockServer());
    const input = {
      title: "New story",
      type: "user_story" as const,
      epic_id: "epic-1",
      owner: { kind: "user" as const, id: "user-1", name: null, email: null },
      criteria: ["Works"],
    };
    const created = await collabStoriesApi.create(input, { idempotencyKey: "key-create-1" });
    expect(created.story.id).toBeTruthy();
    expect(created.story.title).toBe("New story");
    expect(created.story.rev).toBe(1);
    expect(created.story.state).toBe("draft");
    expect(server.requests[0]?.idempotencyKey).toBe("key-create-1");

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
      title: "Auto key",
      type: "user_story",
      epic_id: "epic-1",
      owner: { kind: "user", id: "user-1", name: null, email: null },
    });
    expect(server.requests[0]?.idempotencyKey).toBeTruthy();
    expect(server.requests[0]?.idempotencyKey?.length).toBeLessThanOrEqual(255);
  });

  it("validates required create fields as INVALID_FIELD", async () => {
    const server = install(createCollabMockServer());
    const err = await expectApiError(
      collabStoriesApi.create({
        title: " ",
        type: "user_story",
        epic_id: "epic-1",
        owner: { kind: "user", id: "user-1", name: null, email: null },
      }),
      "INVALID_FIELD",
      400,
    );
    expect((err.body as { field?: string }).field).toBe("title");
    expect(server.stories).toHaveLength(createSeedStories().length);
  });

  it("updates with If-Match rev and reports REV_CONFLICT on a stale revision", async () => {
    const server = install(createCollabMockServer());
    const loaded = await collabStoriesApi.get("story-101");
    expect(loaded.story.rev).toBe(3);
    const updated = await collabStoriesApi.update(
      "story-101",
      { title: "Updated title", criteria: ["One", "Two"], state: "review" },
      loaded.story.rev,
      { idempotencyKey: "key-update-1" },
    );
    expect(updated.story.title).toBe("Updated title");
    expect(updated.story.rev).toBe(4);
    expect(server.requests.at(-1)?.ifMatch).toBe("3");

    const conflict = await expectApiError(
      collabStoriesApi.update("story-101", { title: "Stale" }, 3, { idempotencyKey: "key-update-2" }),
      "REV_CONFLICT",
      409,
    );
    expect(isRevisionConflict(conflict)).toBe(true);
  });

  it("links issues, iterations, and releases and dispatches with assignee and stage", async () => {
    install(createCollabMockServer());
    const loaded = await collabStoriesApi.get("story-102");
    const linked = await collabStoriesApi.link(
      "story-102",
      { issue: "MUL-777", iteration: "iter-9", release: "rel-9", primary: true },
      loaded.story.rev,
      { idempotencyKey: "key-link-1" },
    );
    expect(linked.story.links.issue?.identifier).toBe("MUL-777");
    expect(linked.story.links.iteration?.id).toBe("iter-9");
    expect(linked.story.links.release?.id).toBe("rel-9");
    expect(linked.story.iteration_id).toBe("iter-9");
    expect(linked.story.release_id).toBe("rel-9");

    const dispatched = await collabStoriesApi.dispatch(
      "story-102",
      { assignee: { kind: "agent", id: "agent-9", name: null, email: null }, stage: "execution" },
      linked.story.rev,
      { idempotencyKey: "key-dispatch-1" },
    );
    expect(dispatched.story.dispatch?.assignee?.id).toBe("agent-9");
    expect(dispatched.story.dispatch?.stage).toBe("execution");
    expect(dispatched.story.dispatch?.main_issue?.identifier).toBe("MUL-777");
    expect(dispatched.story.rev).toBe(linked.story.rev + 1);

    await expectApiError(
      collabStoriesApi.link("story-102", {}, dispatched.story.rev, { idempotencyKey: "key-link-2" }),
      "INVALID_FIELD",
      400,
    );
  });

  it("archives with If-Match, then hides the story and lists without it", async () => {
    install(createCollabMockServer());
    const result = await collabStoriesApi.archive("story-103", 2, { idempotencyKey: "key-archive-1" });
    expect(result).toBeNull();
    await expectApiError(collabStoriesApi.get("story-103"), "NOT_FOUND", 404);
    const list = await collabStoriesApi.list();
    expect(list.items.map((item) => item.id)).not.toContain("story-103");
    await expectApiError(
      collabStoriesApi.archive("story-103", 2, { idempotencyKey: "key-archive-2" }),
      "NOT_FOUND",
      404,
    );
  });

  it("returns DENIED when the permission set omits the action and UNAUTHENTICATED without identity", async () => {
    const server = install(createCollabMockServer({ allowedActions: ["story.read"] }));
    const list = await collabStoriesApi.list();
    expect(list.allowed_actions).toEqual(["story.read"]);
    const denied = await expectApiError(
      collabStoriesApi.create({
        title: "Nope",
        type: "user_story",
        epic_id: "epic-1",
        owner: { kind: "user", id: "user-1", name: null, email: null },
      }),
      "DENIED",
      403,
    );
    expect(isPermissionError(denied)).toBe(true);

    server.setUnauthenticated(true);
    await expectApiError(collabStoriesApi.list(), "UNAUTHENTICATED", 401);
  });

  it("serves the execution-side projection from /execution/stories", async () => {
    const server = install(createCollabMockServer());
    const projection = await collabStoriesApi.listExecution({ type: "enabler_story" });
    expect(projection.items.map((item) => item.id)).toEqual(["story-102"]);
    expect(server.requests[0]?.path).toBe("/api/collab/v1/execution/stories");
  });

  it("falls back to an empty page when the response body is malformed", async () => {
    setApiInstance({
      request: async () => ({ items: "corrupt" }),
    } as unknown as ApiClient);
    const result = await collabStoriesApi.list();
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBeNull();
  });
});
