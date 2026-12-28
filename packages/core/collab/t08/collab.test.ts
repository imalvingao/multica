// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../../api/client";
import { CollabClient, CollabError, collabQuery, createCollabClient, validateAttachmentFile } from "./api";
import { CollabContractSimulator } from "./contract-sim";
import { canCollabAction, roleAllowsCollabAction } from "./permissions";
import {
  parseEpicEnvelope,
  parseEpicList,
  parseSolutionEnvelope,
  parseSolutionList,
  parseStoryList,
} from "./schema";
import { workspaceScope } from "./mutations";

const WS = "ws-1";
const REQUIREMENT_EPIC = "33333333-3333-4333-8333-333333333333";
const CONFIRMED_BASELINE = "22222222-2222-4222-8222-222222222222";
const DRAFT_BASELINE = "22222222-2222-4222-8222-222222222999";

function setup(options?: ConstructorParameters<typeof CollabContractSimulator>[0]) {
  const sim = new CollabContractSimulator(options);
  vi.stubGlobal("fetch", sim.fetch);
  const http = new ApiClient("http://sim.local");
  const client = new CollabClient(http);
  return { sim, http, client };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("collab contract simulation — epics", () => {
  it("rejects an epic whose baseline is unconfirmed with BASELINE_REQUIRED", async () => {
    const { client } = setup();
    await expect(
      client.createEpic({
        scope: workspaceScope(WS),
        title: "史诗 A",
        baseline: DRAFT_BASELINE,
      }),
    ).rejects.toMatchObject({
      name: "CollabError",
      info: { code: "BASELINE_REQUIRED", status: 409, field: "baseline", retryable: false },
    });
  });

  it("creates, lists and reads epics within the workspace scope", async () => {
    const { client } = setup();
    const created = await client.createEpic({
      scope: workspaceScope(WS),
      title: "史诗 A",
      baseline: CONFIRMED_BASELINE,
      owner: "user-1",
      followers: ["user-2"],
    });
    expect(created.id).toBeTruthy();
    expect(created.title).toBe("史诗 A");
    expect(created.baselineId).toBe(CONFIRMED_BASELINE);
    expect(created.requirementId).toBe("33333333-3333-4333-8333-333333333333");
    expect(created.requirementTitle).toBe("史诗与方案版本管理");
    expect(created.followers).toEqual(["user-2"]);
    expect(created.rev).toBe(1);
    expect(created.allowedActions).toContain("update");

    const list = await client.listEpics({ scope_kind: "workspace", workspace_id: WS });
    expect(list.items.map((e) => e.id)).toEqual([created.id]);
    expect(list.items[0]?.baselineId).toBe(CONFIRMED_BASELINE);
    // Other workspaces stay isolated.
    const other = await client.listEpics({ scope_kind: "workspace", workspace_id: "ws-other" });
    expect(other.items).toEqual([]);

    const fetched = await client.getEpic(created.id);
    expect(fetched.id).toBe(created.id);
    expect(fetched.allowedActions).toEqual(expect.arrayContaining(["update"]));
  });

  it("updates with If-Match and rejects stale rev with REV_CONFLICT", async () => {
    const { client } = setup();
    const epic = await client.createEpic({ scope: workspaceScope(WS), title: "初始", baseline: CONFIRMED_BASELINE });
    const updated = await client.updateEpic(epic.id, epic.rev, { title: "改名" });
    expect(updated.title).toBe("改名");
    expect(updated.rev).toBe(2);
    await expect(client.updateEpic(epic.id, 1, { title: "过期 rev" })).rejects.toMatchObject({
      info: { code: "REV_CONFLICT", status: 409 },
    });
    await expect(client.updateEpic(epic.id, updated.rev, { title: " " })).rejects.toMatchObject({
      info: { code: "INVALID_FIELD", status: 400, field: "title" },
    });
  });

  it("rejects unknown fields, missing Idempotency-Key and weak If-Match at the contract boundary", async () => {
    const { http } = setup();
    await expect(
      http.request("/api/collab/v1/epics", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ scope: workspaceScope(WS), title: "x", baseline: CONFIRMED_BASELINE }),
      }),
    ).rejects.toMatchObject({ status: 400, body: { code: "INVALID_FIELD", field: "Idempotency-Key" } });

    await expect(
      http.request("/api/collab/v1/epics", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": "k-1" },
        body: JSON.stringify({ scope: workspaceScope(WS), title: "x", baseline: CONFIRMED_BASELINE, extra: true }),
      }),
    ).rejects.toMatchObject({ status: 400, body: { code: "INVALID_FIELD", field: "extra" } });

    const created = await http.request("/api/collab/v1/epics", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Idempotency-Key": "k-2" },
      body: JSON.stringify({ scope: workspaceScope(WS), title: "x", baseline: CONFIRMED_BASELINE }),
    }) as { data: { id: string; rev: number } };

    await expect(
      http.request(`/api/collab/v1/epics/${created.data.id}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json", "Idempotency-Key": "k-3", "If-Match": "W/1" },
        body: JSON.stringify({ title: "y" }),
      }),
    ).rejects.toMatchObject({ status: 400, body: { code: "INVALID_FIELD", field: "If-Match" } });

    // Same key + same body replays the stored response instead of re-running.
    const replay = await http.request("/api/collab/v1/epics", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Idempotency-Key": "k-2" },
      body: JSON.stringify({ scope: workspaceScope(WS), title: "x", baseline: CONFIRMED_BASELINE }),
    }) as { data: { id: string } };
    expect(replay.data.id).toBe(created.data.id);

    // Same key + different body is KEY_REUSED.
    await expect(
      http.request("/api/collab/v1/epics", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": "k-2" },
        body: JSON.stringify({ scope: workspaceScope(WS), title: "different", baseline: CONFIRMED_BASELINE }),
      }),
    ).rejects.toMatchObject({ status: 409, body: { code: "KEY_REUSED", field: "Idempotency-Key" } });
  });
});

describe("collab contract simulation — solution versions", () => {
  async function seedEpic(client: CollabClient) {
    return client.createEpic({ scope: workspaceScope(WS), title: "史诗方案", baseline: CONFIRMED_BASELINE });
  }

  it("keeps one active version per epic+type and marks referenced non-current versions stale", async () => {
    const { sim, client } = setup();
    const epic = await seedEpic(client);
    const v1 = await client.createSolution({
      scope: workspaceScope(WS),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "初稿",
      reason: "首版产品方案",
    });
    const v2 = await client.createSolution({
      scope: workspaceScope(WS),
      epic: epic.id,
      type: "product",
      no: "v2",
      tag: "评审版",
      reason: "补充交互流程",
    });
    const tech1 = await client.createSolution({
      scope: workspaceScope(WS),
      epic: epic.id,
      type: "tech",
      no: "v1",
      tag: "架构稿",
      reason: "技术方案首版",
    });
    expect(v1.active).toBe(false);

    const activated = await client.activateSolution(v1.id, v1.rev, "初始生效");
    expect(activated.active).toBe(true);

    // A story references v1, then v2 becomes current for product.
    sim.seedStory({ epic: epic.id, title: "用户故事 1", solution_refs: [v1.id] });

    let product = (await client.listSolutions({ workspace_id: WS, epic: epic.id, type: "product" })).items;
    expect(product.find((s) => s.id === v1.id)).toMatchObject({ active: true, stale: false, staleReason: null });
    expect(product.find((s) => s.id === v2.id)).toMatchObject({ active: false, stale: false });

    await client.activateSolution(v2.id, v2.rev, "评审通过，切换生效");
    product = (await client.listSolutions({ workspace_id: WS, epic: epic.id, type: "product" })).items;
    expect(product.find((s) => s.id === v2.id)).toMatchObject({ active: true });
    expect(product.find((s) => s.id === v1.id)).toMatchObject({
      active: false,
      stale: true,
      staleReason: "non_current_reference",
    });
    // The tech solution stays unaffected by switching the product type.
    const tech = (await client.listSolutions({ workspace_id: WS, epic: epic.id, type: "tech" })).items;
    expect(tech).toHaveLength(1);
    expect(tech[0]?.id).toBe(tech1.id);
    expect(tech[0]?.active).toBe(false);

    // Story reference is marked stale and keeps its pinned version id.
    const stories = await client.listStories({ workspace_id: WS, epic: epic.id });
    expect(stories.items).toHaveLength(1);
    expect(stories.items[0]).toMatchObject({
      solutionRefs: [v1.id],
      stale: true,
      staleReason: "non_current_reference",
    });

    // Referenced versions cannot be archived; unreferenced ones can.
    const v1Fresh = product.find((s) => s.id === v1.id)!;
    const techFresh = tech[0]!;
    await expect(client.archiveSolution(v1Fresh.id, v1Fresh.rev)).rejects.toMatchObject({
      info: { code: "INVALID_EDGE", status: 422 },
    });
    await client.archiveSolution(techFresh.id, techFresh.rev);
    const afterArchive = await client.listSolutions({ workspace_id: WS, epic: epic.id });
    expect(afterArchive.items.map((s) => s.id)).not.toContain(tech1.id);
  });

  it("rejects archiving active or previously activated versions with INVALID_EDGE", async () => {
    const { client } = setup();
    const epic = await seedEpic(client);
    const v1 = await client.createSolution({
      scope: workspaceScope(WS), epic: epic.id, type: "product", no: "v1", tag: "t", reason: "r",
    });
    const v2 = await client.createSolution({
      scope: workspaceScope(WS), epic: epic.id, type: "product", no: "v2", tag: "t", reason: "r",
    });
    await client.activateSolution(v1.id, v1.rev, "first");
    const active = (await client.listSolutions({ workspace_id: WS, epic: epic.id })).items.find((s) => s.id === v1.id)!;
    await expect(client.archiveSolution(active.id, active.rev)).rejects.toMatchObject({
      info: { code: "INVALID_EDGE", status: 422 },
    });
    await client.activateSolution(v2.id, v2.rev, "switch");
    const previous = (await client.listSolutions({ workspace_id: WS, epic: epic.id })).items.find((s) => s.id === v1.id)!;
    expect(previous).toMatchObject({ active: false, state: "inactive" });
    expect(previous.activatedAt).toBeTruthy();
    await expect(client.archiveSolution(previous.id, previous.rev)).rejects.toMatchObject({
      info: { code: "INVALID_EDGE", status: 422 },
    });
  });

  it("requires a non-empty reason to activate and validates solution fields", async () => {
    const { client } = setup();
    const epic = await seedEpic(client);
    const sol = await client.createSolution({
      scope: workspaceScope(WS),
      epic: epic.id,
      type: "tech",
      no: "v1",
      tag: "t",
      reason: "初始",
    });
    await expect(client.activateSolution(sol.id, sol.rev, "")).rejects.toMatchObject({
      info: { code: "INVALID_FIELD", field: "reason", status: 400 },
    });
    await expect(
      client.createSolution({
        scope: workspaceScope(WS),
        epic: epic.id,
        type: "tech",
        no: "",
        tag: "t",
        reason: "r",
      }),
    ).rejects.toMatchObject({ info: { code: "INVALID_FIELD", field: "no" } });
  });
});

describe("collab contract simulation — attachments and permissions", () => {
  it("uploads and downloads an attachment through the contract boundary", async () => {
    const { sim, client } = setup();
    const file = new File(["方案正文内容"], "solution.md", { type: "text/markdown" });
    const uploaded = await client.uploadAttachment(file, workspaceScope(WS), REQUIREMENT_EPIC);
    expect(uploaded).toMatchObject({ name: "solution.md", contentType: "text/markdown", size: file.size });
    const upload = [...sim.requests].reverse().find((r) => r.method === "POST" && r.path === "/attachments");
    expect(upload?.form?.get("requirement_id")).toBe(REQUIREMENT_EPIC);
    expect(upload?.form?.has("scope")).toBe(false);
    const blob = await client.downloadAttachment(uploaded.id);
    expect(await blob.text()).toBe("方案正文内容");

    const epic = await client.createEpic({ scope: workspaceScope(WS), title: "带附件的史诗", baseline: CONFIRMED_BASELINE });
    const sol = await client.createSolution({
      scope: workspaceScope(WS),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "带文件",
      reason: "上传文档",
      file: uploaded.id,
    });
    expect(sol.fileId).toBe(uploaded.id);
    expect(sol.fileName).toBe("solution.md");
    expect(sol.fileSize).toBe(file.size);
  });

  it("rejects SVG and oversized files before sending, and maps server errors", async () => {
    const { client, sim } = setup({ allow: (p) => p !== "solution.create" });
    expect(validateAttachmentFile(new File(["<svg/>"], "a.svg", { type: "image/svg+xml" }))).toEqual({ ok: false, reason: "svg" });
    expect(validateAttachmentFile({ name: "big.zip", type: "application/zip", size: 50 * 1024 * 1024 + 1 } as File)).toEqual({ ok: false, reason: "too_large" });

    await expect(
      client.uploadAttachment(new File(["<svg/>"], "a.svg", { type: "image/svg+xml" }), workspaceScope(WS), REQUIREMENT_EPIC),
    ).rejects.toMatchObject({
      info: { code: "INVALID_FIELD", field: "file" },
    });

    const epic = await client.createEpic({ scope: workspaceScope(WS), title: "权限", baseline: CONFIRMED_BASELINE });
    await expect(
      client.createSolution({ scope: workspaceScope(WS), epic: epic.id, type: "product", no: "v1", tag: "t", reason: "r" }),
    ).rejects.toMatchObject({ info: { code: "DENIED", status: 403 } });
    expect(sim.requests.some((r) => r.path === "/solutions" && r.method === "POST")).toBe(true);
  });

  it("passes through HUMAN_REQUIRED and records trace ids", async () => {
    const { client } = setup({
      allow: () => false,
      denyCode: () => "HUMAN_REQUIRED",
    });
    try {
      await client.listEpics({ workspace_id: WS });
      expect.unreachable("expected denial");
    } catch (err) {
      expect(err).toBeInstanceOf(CollabError);
      const info = (err as CollabError).info;
      expect(info.code).toBe("HUMAN_REQUIRED");
      expect(info.status).toBe(403);
      expect(info.traceId).toMatch(/^sim-trace-/);
    }
  });
});

describe("collab request building and lenient schemas", () => {
  it("omits empty scope values and sends Idempotency-Key on writes", async () => {
    expect(collabQuery({ scope_kind: "workspace", workspace_id: "ws-1", project_id: null, cursor: "" })).toBe(
      "?scope_kind=workspace&workspace_id=ws-1",
    );
    const { sim, client } = setup();
    await client.createEpic({ scope: workspaceScope(WS), title: "头检查", baseline: CONFIRMED_BASELINE });
    const write = sim.requests.find((r) => r.method === "POST" && r.path === "/epics");
    expect(write?.headers["idempotency-key"]).toMatch(/[a-zA-Z0-9-]{8,}/);
    expect(write?.headers["idempotency-key"]?.length ?? 0).toBeLessThanOrEqual(255);
  });

  it("falls back on malformed responses instead of throwing", () => {
    expect(parseEpicEnvelope({ foo: 1 }, "test")).toMatchObject({ id: "", title: "", followers: [] });
    expect(parseEpicList({ items: "nope" }, "test")).toMatchObject({ items: [], nextCursor: null });
    expect(parseSolutionList({ items: [{ id: "s1", epic: "e1", type: "product", active: true, state: "active" }] }, "test").items[0]).toMatchObject({
      id: "s1",
      epicId: "e1",
      type: "product",
      active: true,
      stale: false,
    });
    expect(parseSolutionList({ items: [{ id: "s2", is_active: true, version_no: 2, change_note: "变更" }] }, "test").items[0]).toMatchObject({
      active: true,
      no: "2",
      reason: "变更",
      type: "tech",
    });
    expect(parseStoryList({ items: [{ id: "st1", epic_id: "e1", solution_refs: [{ id: "sol-1" }], stale_reason: "x" }] }, "test").items[0]).toMatchObject({
      solutionRefs: ["sol-1"],
      stale: true,
    });
    // An unknown enum never throws; unknown solution type degrades to tech.
    expect(parseSolutionList({ items: [{ id: "s3", type: "brand-new" }] }, "test").items[0]?.type).toBe("tech");
  });

  it("keeps explicit allowed_actions arrays distinct from missing ones and parses archived_at", () => {
    const explicitDeny = parseEpicEnvelope(
      {
        data: { id: "e1", title: "史诗", archived_at: "2026-01-02T03:04:05Z" },
        allowed_actions: [],
        trace_id: "t-1",
      },
      "test",
    );
    expect(explicitDeny.allowedActions).toEqual([]);
    expect(explicitDeny.archivedAt).toBe("2026-01-02T03:04:05Z");

    const missingActions = parseEpicEnvelope(
      { data: { id: "e2", title: "史诗" }, trace_id: "t-2" },
      "test",
    );
    expect(missingActions.allowedActions).toBeNull();
    expect(missingActions.archivedAt).toBeNull();

    const solutionDeny = parseSolutionEnvelope(
      { data: { id: "s1", epic_id: "e1", type: "product" }, allowed_actions: [] },
      "test",
    );
    expect(solutionDeny?.allowedActions).toEqual([]);
    const solutionMissing = parseSolutionEnvelope(
      { data: { id: "s2", epic_id: "e1", type: "product" } },
      "test",
    );
    expect(solutionMissing?.allowedActions).toBeNull();

    // List items omit allowed_actions by default (role fallback), but an
    // explicit per-item array is preserved.
    const list = parseSolutionList(
      {
        items: [
          { id: "s3", epic_id: "e1", type: "product" },
          { id: "s4", epic_id: "e1", type: "product", allowed_actions: [] },
        ],
      },
      "test",
    );
    expect(list.items[0]?.allowedActions).toBeNull();
    expect(list.items[1]?.allowedActions).toEqual([]);

    const epicList = parseEpicList(
      {
        items: [
          { id: "e3", archived_at: "2026-02-03T00:00:00Z" },
          { id: "e4", allowed_actions: [] },
        ],
      },
      "test",
    );
    expect(epicList.items[0]?.archivedAt).toBe("2026-02-03T00:00:00Z");
    expect(epicList.items[0]?.allowedActions).toBeNull();
    expect(epicList.items[1]?.allowedActions).toEqual([]);

    const stories = parseStoryList({ items: [{ id: "st1" }] }, "test");
    expect(stories.items[0]?.allowedActions).toBeNull();
  });

  it("downgrades cleanly when only request/fetchBlob are available", async () => {
    const sim = new CollabContractSimulator();
    const fake = {
      request: async (path: string, init?: RequestInit) => {
        const res = await sim.fetch(`http://sim.local${path}`, init);
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        return res.json();
      },
      fetchBlob: async () => new Blob([]),
    };
    const client = createCollabClient(fake);
    const list = await client.listEpics({ workspace_id: WS });
    expect(list.items).toEqual([]);
  });
});

describe("collab permissions", () => {
  it("uses role defaults for list projections and allowed_actions when present", () => {
    expect(roleAllowsCollabAction("epic.create", "member")).toBe(true);
    expect(roleAllowsCollabAction("epic.archive", "member")).toBe(false);
    expect(roleAllowsCollabAction("epic.archive", "admin")).toBe(true);
    expect(roleAllowsCollabAction("solution.update", "guest")).toBe(false);

    const admin = { userId: "u1", role: "admin" as const };
    const member = { userId: "u3", role: "member" as const };
    const guest = { userId: "u2", role: "guest" as const };
    // Missing allowed_actions (list projections) falls back to role defaults.
    for (const missing of [undefined, null] as const) {
      expect(canCollabAction(missing, "epic.create", admin).allowed).toBe(true);
      expect(canCollabAction(missing, "epic.archive", admin).allowed).toBe(true);
      expect(canCollabAction(missing, "epic.archive", member)).toMatchObject({
        allowed: false,
        reason: "not_admin_role",
      });
      expect(canCollabAction(missing, "epic.create", guest)).toMatchObject({
        allowed: false,
        reason: "guest_role",
      });
    }
    // An explicit empty array denies every action, even for admins.
    expect(canCollabAction([], "epic.create", admin)).toMatchObject({ allowed: false });
    expect(canCollabAction([], "epic.update", admin)).toMatchObject({ allowed: false });
    expect(canCollabAction([], "solution.archive", admin)).toMatchObject({ allowed: false });
    expect(canCollabAction([], "epic.create", guest)).toMatchObject({ allowed: false });
    expect(canCollabAction(["epic.read"], "epic.update", admin)).toMatchObject({ allowed: false });
    expect(canCollabAction(["epic.update"], "epic.update", guest).allowed).toBe(true);
    expect(canCollabAction(["read", "update"], "solution.update", admin).allowed).toBe(true);
  });
});
