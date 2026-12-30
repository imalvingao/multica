// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../../api/client";
import { setApiInstance } from "../../api";
import { collabApi, newCollabIdempotencyKey } from "./api";
import {
  collabErrorInfo,
  collabErrorKey,
  isCollabConflictError,
  isCollabPermissionError,
  isCollabRoleBlockedError,
} from "./errors";
import {
  buildCollabScope,
  collabScopeQuery,
  CollabErrorEnvelopeSchemaStrict,
  CollabOrgMemberSchema,
  CollabOrgSchema,
  CollabRequirementSchema,
  CollabResolveResultSchema,
  collabScopesEqual,
  missingScopeFields,
  parseCollabErrorEnvelope,
  scopeLabelKey,
} from "./schema";
import {
  createCollabFetch,
  createCollabMockServer,
  type CollabMockSeed,
  type CollabMockServer,
} from "./contract-mock";

const TENANT = "11111111-1111-4111-8111-111111111111";
const WS = "22222222-2222-4222-8222-222222222222";
const OTHER_WS = "33333333-3333-4333-8333-333333333333";
const PROJECT = "44444444-4444-4444-8444-444444444444";
const ORG = "55555555-5555-4555-8555-555555555555";
const ORG_OTHER = "66666666-6666-4666-8666-666666666666";
const USER_A = "77777777-7777-4777-8777-777777777771";
const USER_B = "77777777-7777-4777-8777-777777777772";
const USER_C = "77777777-7777-4777-8777-777777777773";
const REQ = "88888888-8888-4888-8888-888888888888";
const BINDING_PROJECT = "99999999-9999-4999-8999-999999999991";
const BINDING_WORKSPACE = "99999999-9999-4999-8999-999999999992";
const BINDING_TENANT = "99999999-9999-4999-8999-999999999993";

const tenantScope = { kind: "tenant" as const, tenant_id: TENANT, workspace_id: null, project_id: null };
const workspaceScope = {
  kind: "workspace" as const,
  tenant_id: TENANT,
  workspace_id: WS,
  project_id: null,
};
const projectScope = {
  kind: "project" as const,
  tenant_id: TENANT,
  workspace_id: WS,
  project_id: PROJECT,
};

function baseSeed(overrides: Partial<CollabMockSeed> = {}): CollabMockSeed {
  return {
    tenantId: TENANT,
    workspaces: [
      { id: WS, tenant_id: TENANT, name: "Main" },
      { id: OTHER_WS, tenant_id: TENANT, name: "Other" },
    ],
    projects: [{ id: PROJECT, tenant_id: TENANT, workspace_id: WS, title: "Apollo" }],
    users: [
      { id: USER_A, name: "Ada", email: "ada@example.test" },
      { id: USER_B, name: "Bo", email: "bo@example.test" },
      { id: USER_C, name: "Cy", email: "cy@example.test" },
    ],
    orgs: [
      { id: ORG, name: "Quality Group", scope: workspaceScope },
      { id: ORG_OTHER, name: "Design Group", scope: workspaceScope },
    ],
    members: [
      { org: ORG, user: USER_A, role: "reviewer", rank: 1, primary: true },
      { org: ORG, user: USER_B, role: "reviewer", rank: 2, primary: false },
    ],
    bindings: [
      { id: BINDING_PROJECT, scope: projectScope, org: ORG, role: "reviewer", mode: "all" },
      { id: BINDING_WORKSPACE, scope: workspaceScope, org: ORG, role: "reviewer", mode: "primary" },
      { id: BINDING_TENANT, scope: tenantScope, org: ORG, role: "reviewer", mode: "all" },
    ],
    requirements: [
      {
        id: REQ,
        scope: projectScope,
        title: "Checkout flow",
        roles: [{ role: "owner", users: [USER_C], mode: null }],
      },
    ],
    ...overrides,
  };
}

function useMock(seed: Partial<CollabMockSeed> = {}): CollabMockServer {
  const server = createCollabMockServer(baseSeed(seed));
  const client = new ApiClient("http://collab.test");
  client.setToken("test-token");
  client.setTenantId(TENANT);
  setApiInstance(client);
  vi.stubGlobal("fetch", createCollabFetch(server));
  return server;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("collab schemas", () => {
  it("tolerates malformed and unknown organization fields", () => {
    const parsed = CollabOrgSchema.parse({
      id: "x",
      name: 42,
      rev: "not-a-number",
      extra_field: "kept",
    });
    expect(parsed.id).toBe("x");
    expect(parsed.name).toBe("42");
    expect(parsed.rev).toBe(0);
    expect(parsed.scope.kind).toBe("tenant");
    expect(parsed.state).toBe("active");
  });

  it("normalizes member aliases and defaults", () => {
    const parsed = CollabOrgMemberSchema.parse({ user_id: USER_A, role: "reviewer", rank: "2" });
    expect(parsed.user).toBe(USER_A);
    expect(parsed.user_id).toBe(USER_A);
    expect(parsed.rank).toBe(2);
    expect(parsed.primary).toBe(false);
    expect(parsed.name).toBe("");
  });

  it("accepts exempt/exemption basis aliases on resolve results", () => {
    const exemption = CollabResolveResultSchema.parse({
      users: [],
      source: null,
      mode: null,
      blocked_reason: null,
      policy_rev: 4,
      exempt: true,
      exemption_basis: "legal hold",
    });
    expect(exemption.exempt_basis).toBe("legal hold");
    const canonical = CollabResolveResultSchema.parse({
      users: [USER_A],
      source: "project",
      mode: "all",
      blocked_reason: null,
      policy_rev: 7,
      exempt: false,
      exempt_basis: null,
    });
    expect(canonical.users).toEqual([USER_A]);
    expect(canonical.source).toBe("project");
  });

  it("parses requirement roles from object lists and legacy single user", () => {
    const parsed = CollabRequirementSchema.parse({
      id: REQ,
      scope: projectScope,
      rev: 3,
      state: "draft",
      roles: [
        { role: "owner", users: [USER_A] },
        { role: "reviewer", user: USER_B, mode: "PRIMARY" },
      ],
    });
    expect(parsed.roles[0]).toEqual({ role: "owner", users: [USER_A], mode: null });
    expect(parsed.roles[1]).toEqual({ role: "reviewer", users: [USER_B], mode: "primary" });
  });

  it("parses structured error envelopes with defaults", () => {
    const parsed = CollabErrorEnvelopeSchemaStrict.parse({
      code: "REV_CONFLICT",
      message: "stale",
      field: "If-Match",
      trace_id: "t-1",
      retryable: false,
      future: true,
    });
    expect(parsed.code).toBe("REV_CONFLICT");
    expect(parseCollabErrorEnvelope({ code: "DENIED" })).toEqual({
      code: "DENIED",
      message: "",
      field: undefined,
      trace_id: undefined,
      retryable: false,
    });
    expect(parseCollabErrorEnvelope({ nope: true })).toBeNull();
    expect(collabErrorKey("ROLE_UNMAPPED")).toBe("errors.ROLE_UNMAPPED");
    expect(collabErrorKey("SOMETHING_NEW")).toBe("errors.UNKNOWN");
  });

  it("builds and validates canonical scopes", () => {
    expect(buildCollabScope({ kind: "project", tenant_id: TENANT, workspace_id: WS, project_id: PROJECT })).toEqual(
      projectScope,
    );
    expect(buildCollabScope({ kind: "workspace", tenant_id: TENANT, workspace_id: WS, project_id: PROJECT })).toEqual(
      workspaceScope,
    );
    expect(missingScopeFields({ kind: "project", tenant_id: TENANT })).toEqual([
      "workspace_id",
      "project_id",
    ]);
    expect(missingScopeFields({ kind: "workspace", tenant_id: TENANT, workspace_id: WS })).toEqual([]);
    expect(collabScopeQuery(projectScope)).toEqual({
      scope_kind: "project",
      tenant_id: TENANT,
      workspace_id: WS,
      project_id: PROJECT,
    });
    expect(collabScopesEqual(workspaceScope, { ...workspaceScope })).toBe(true);
    expect(collabScopesEqual(tenantScope, workspaceScope)).toBe(false);
    expect(scopeLabelKey("project")).toBe("scope.project");
    expect(scopeLabelKey("mystery")).toBe("scope.unknown");
  });

  it("generates opaque idempotency keys within the contract length", () => {
    const key = newCollabIdempotencyKey();
    expect(key.length).toBeGreaterThanOrEqual(1);
    expect(key.length).toBeLessThanOrEqual(255);
    expect(newCollabIdempotencyKey()).not.toBe(key);
  });
});

describe("collab api + contract mock", () => {
  it("lists organizations with scope query params and no write headers", async () => {
    const server = useMock();
    const result = await collabApi.listOrgs({ scope: workspaceScope });
    expect(result.items.map((item) => item.name)).toEqual(["Quality Group", "Design Group"]);
    const call = server.calls()[0];
    expect(call?.method).toBe("GET");
    expect(call?.path).toContain("/api/collab/v1/orgs?");
    expect(call?.path).toContain("scope_kind=workspace");
    expect(call?.path).toContain(`workspace_id=${WS}`);
    expect(call?.headers?.["idempotency-key"]).toBeUndefined();
    expect(call?.headers?.["if-match"]).toBeUndefined();
  });

  it("creates, updates and archives organizations with Idempotency-Key and If-Match", async () => {
    const server = useMock();
    const created = await collabApi.createOrg({ name: " Platform Group ", scope: projectScope });
    expect(created.data.name).toBe("Platform Group");
    expect(created.data.rev).toBe(1);
    expect(created.data.scope).toEqual(projectScope);

    const updated = await collabApi.updateOrg(created.data.id, created.data.rev, { name: "Platform Guild" });
    expect(updated.data.name).toBe("Platform Guild");
    expect(updated.data.rev).toBe(2);

    const createCall = server.calls().find((call) => call.method === "POST" && call.path.endsWith("/orgs"));
    expect(createCall?.headers?.["idempotency-key"]).toBeTruthy();
    expect(createCall?.headers?.["if-match"]).toBeUndefined();
    expect(JSON.parse(createCall?.body ?? "{}")).toEqual({
      name: "Platform Group",
      scope: projectScope,
    });
    const patchCall = server.calls().find((call) => call.method === "PATCH");
    expect(patchCall?.headers?.["if-match"]).toBe("1");
    expect(patchCall?.headers?.["idempotency-key"]).toBeTruthy();

    await collabApi.archiveOrg(updated.data.id, updated.data.rev);
    const remaining = await collabApi.listOrgs({ scope: projectScope });
    expect(remaining.items).toEqual([]);
    const archived = await collabApi.getOrg(updated.data.id);
    expect(archived.data.state).toBe("archived");
    expect(archived.data.rev).toBe(3);
  });

  it("replays the same Idempotency-Key + body and rejects a reused key with another body", async () => {
    const server = useMock();
    const first = await collabApi.createOrg(
      { name: "Replay Group", scope: workspaceScope },
      { idempotencyKey: "idem-replay-1" },
    );
    await expect(
      collabApi.createOrg({ name: "Replay Group", scope: workspaceScope }, { idempotencyKey: "idem-replay-1" }),
    ).resolves.toEqual(first);
    expect(server.snapshot().orgs.filter((org) => org.name === "Replay Group")).toHaveLength(1);

    await expect(
      collabApi.createOrg({ name: "Different Group", scope: workspaceScope }, { idempotencyKey: "idem-replay-1" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "KEY_REUSED" && info.field === "Idempotency-Key" && info.status === 409;
    });
  });

  it("surfaces 409 REV_CONFLICT on stale If-Match and lets the same key replay before If-Match", async () => {
    const server = useMock();
    const org = await collabApi.getOrg(ORG);
    await expect(
      collabApi.updateOrg(ORG, org.data.rev - 1, { name: "Stale" }, { idempotencyKey: "idem-stale-1" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "REV_CONFLICT" && info.status === 409 && isCollabConflictError(error);
    });
    // The failed write was not stored: reusing the key with the same payload
    // retries against current rev instead of replaying an error.
    const updated = await collabApi.updateOrg(
      ORG,
      org.data.rev,
      { name: "Fresh" },
      { idempotencyKey: "idem-stale-1" },
    );
    expect(updated.data.rev).toBe(org.data.rev + 1);
    expect(server.snapshot().orgs.find((row) => row.id === ORG)?.name).toBe("Fresh");
  });

  it("supports multiple roles per person with role-scoped PATCH/DELETE and primary conflicts", async () => {
    const server = useMock();
    const org = await collabApi.getOrg(ORG);
    const added = await collabApi.addMember(ORG, org.data.rev, {
      user: USER_A,
      role: "approver",
      rank: 2,
      primary: true,
    });
    expect(added.data.role).toBe("approver");
    const members = await collabApi.listMembers(ORG);
    const adaRoles = members.items.filter((member) => member.user === USER_A).map((member) => member.role);
    expect(adaRoles.sort()).toEqual(["approver", "reviewer"]);
    expect(members.items.filter((member) => member.role === "reviewer")).toHaveLength(2);

    // Switching primary to Bo conflicts with Ada's existing reviewer primary.
    let refreshed = await collabApi.getOrg(ORG);
    await expect(
      collabApi.updateMember(ORG, USER_B, refreshed.data.rev, { role: "reviewer", primary: true }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "primary";
    });

    // Clear Ada's reviewer primary by selecting that role row via query string.
    refreshed = await collabApi.getOrg(ORG);
    const cleared = await collabApi.updateMember(ORG, USER_A, refreshed.data.rev, {
      role: "reviewer",
      primary: false,
    });
    expect(cleared.data.role).toBe("reviewer");
    expect(cleared.data.primary).toBe(false);
    const patchCall = server.calls().at(-1);
    expect(patchCall?.path).toContain(`/orgs/${ORG}/members/${USER_A}?role=reviewer`);
    expect(JSON.parse(patchCall?.body ?? "{}")).toEqual({ primary: false });

    refreshed = await collabApi.getOrg(ORG);
    const updated = await collabApi.updateMember(ORG, USER_B, refreshed.data.rev, {
      role: "reviewer",
      primary: true,
    });
    expect(updated.data.primary).toBe(true);

    // Omitting role for a multi-role member is rejected by the server contract.
    refreshed = await collabApi.getOrg(ORG);
    await expect(collabApi.removeMember(ORG, USER_A, refreshed.data.rev)).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "role";
    });

    // DELETE with role removes only the selected role row and returns the org view.
    refreshed = await collabApi.getOrg(ORG);
    const afterRemove = await collabApi.removeMember(ORG, USER_A, refreshed.data.rev, "approver");
    expect(afterRemove.data.id).toBe(ORG);
    expect(afterRemove.data.rev).toBe(refreshed.data.rev + 1);
    const removeCall = server.calls().at(-1);
    expect(removeCall?.method).toBe("DELETE");
    expect(removeCall?.path).toContain(`?role=approver`);
    const remaining = await collabApi.listMembers(ORG);
    expect(remaining.items.filter((member) => member.user === USER_A).map((member) => member.role)).toEqual([
      "reviewer",
    ]);
  });

  it("enforces request validation: unknown fields, weak If-Match, missing Idempotency-Key", async () => {
    const server = useMock();
    const client = new ApiClient("http://collab.test");
    client.setTenantId(TENANT);
    setApiInstance(client);

    await expect(
      client.request(`/api/collab/v1/orgs`, {
        method: "POST",
        headers: { "Idempotency-Key": "idem-unknown-field" },
        body: JSON.stringify({ name: "X", scope: workspaceScope, extra: true }),
      }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "extra" && info.status === 400;
    });

    await expect(
      client.request(`/api/collab/v1/orgs/${ORG}`, {
        method: "PATCH",
        headers: { "Idempotency-Key": "idem-weak-etag", "If-Match": "W/1" },
        body: JSON.stringify({ name: "Weak" }),
      }),
    ).rejects.toSatisfy((error: unknown) => collabErrorInfo(error).field === "If-Match");

    await expect(
      client.request(`/api/collab/v1/orgs/${ORG}`, {
        method: "PATCH",
        headers: { "If-Match": "1" },
        body: JSON.stringify({ name: "No Key" }),
      }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "Idempotency-Key";
    });
    expect(server.snapshot().orgs.find((row) => row.id === ORG)?.name).toBe("Quality Group");
  });

  it("resolves requirement-designated candidates before scope bindings", async () => {
    const server = useMock();
    const res = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "review",
      role: "owner",
      executors: [],
    });
    expect(res.data).toEqual({
      users: [USER_C],
      source: "requirement",
      mode: "all",
      blocked_reason: null,
      policy_rev: 1,
      exempt: false,
      allow_basis: "resolved",
      exempt_basis: null,
    });
    const resolveCall = server.calls().at(-1);
    expect(resolveCall?.headers?.["idempotency-key"]).toBeUndefined();
    expect(resolveCall?.headers?.["if-match"]).toBeUndefined();
  });

  it("falls back project -> workspace -> tenant for the exact requirement scope", async () => {
    useMock();
    const project = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "review",
      role: "reviewer",
    });
    expect(project.data.users).toEqual([USER_A, USER_B]);
    expect(project.data.source).toBe("project");
    expect(project.data.mode).toBe("all");
    expect(project.data.allow_basis).toBe("resolved");

    // Broader parent scopes never substitute for the requirement scope.
    await expect(
      collabApi.resolveRole({ scope: workspaceScope, req: REQ, stage: "review", role: "reviewer" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "SCOPE_MISMATCH" && info.status === 422;
    });
    await expect(
      collabApi.resolveRole({ scope: tenantScope, req: REQ, stage: "review", role: "reviewer" }),
    ).rejects.toSatisfy((error: unknown) => collabErrorInfo(error).code === "SCOPE_MISMATCH");

    useMock({
      bindings: [
        { id: BINDING_WORKSPACE, scope: workspaceScope, org: ORG, role: "reviewer", mode: "primary" },
        { id: BINDING_TENANT, scope: tenantScope, org: ORG, role: "reviewer", mode: "all" },
      ],
    });
    const workspace = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "review",
      role: "reviewer",
    });
    expect(workspace.data.users).toEqual([USER_A]);
    expect(workspace.data.source).toBe("workspace");
    expect(workspace.data.mode).toBe("primary");

    useMock({
      bindings: [{ id: BINDING_TENANT, scope: tenantScope, org: ORG, role: "reviewer", mode: "all" }],
    });
    const tenant = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "review",
      role: "reviewer",
    });
    expect(tenant.data.users).toEqual([USER_A, USER_B]);
    expect(tenant.data.source).toBe("tenant");
  });

  it("stops at the first active binding and returns ROLE_UNMAPPED when its org has no members", async () => {
    useMock({
      bindings: [
        { id: BINDING_PROJECT, scope: projectScope, org: ORG_OTHER, role: "reviewer", mode: "all" },
        { id: BINDING_WORKSPACE, scope: workspaceScope, org: ORG, role: "reviewer", mode: "all" },
      ],
    });
    await expect(
      collabApi.resolveRole({ scope: projectScope, req: REQ, stage: "review", role: "reviewer" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "ROLE_UNMAPPED" && info.status === 422 && isCollabRoleBlockedError(error);
    });

    await expect(
      collabApi.resolveRole({ scope: projectScope, req: REQ, stage: "review", role: "nobody-role" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "ROLE_UNMAPPED" && info.status === 422 && isCollabRoleBlockedError(error);
    });
  });

  it("prefers request executors over nominations and bindings and reports allow basis", async () => {
    useMock();
    const res = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "review",
      role: "reviewer",
      executors: [USER_C],
    });
    expect(res.data.users).toEqual([USER_C]);
    expect(res.data.source).toBe("requirement");
    expect(res.data.mode).toBe("all");
    expect(res.data.allow_basis).toBe("resolved");
  });

  it("returns blocked_reason in data style for servers that encode blocking in the payload", async () => {
    useMock({ resolve_blocked_style: "data" });
    const res = await collabApi.resolveRole({ scope: projectScope, req: REQ, stage: "review", role: "nobody-role" });
    expect(res.data.users).toEqual([]);
    expect(res.data.blocked_reason).toBe("ROLE_UNMAPPED");
    expect(res.data.source).toBeNull();
  });

  it("treats a candidate without scope RBAC as ROLE_FORBIDDEN", async () => {
    useMock({
      users: [
        { id: USER_A, name: "Ada", allowed_roles: ["reviewer"], allowed_scopes: [WORKSPACE_RBAC_KEY()] },
        { id: USER_B, name: "Bo", allowed_roles: ["reviewer"] },
      ],
    });
    await expect(
      collabApi.resolveRole({ scope: projectScope, req: REQ, stage: "review", role: "reviewer" }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "ROLE_FORBIDDEN" && info.status === 422 && isCollabRoleBlockedError(error);
    });
  });

  it("recognizes exempt stages with the T-04a allow basis shape", async () => {
    useMock({ exempt: [{ stage: "emergency", basis: "incident policy" }] });
    const res = await collabApi.resolveRole({
      scope: projectScope,
      req: REQ,
      stage: "emergency",
      role: "reviewer",
    });
    expect(res.data.exempt).toBe(true);
    expect(res.data.allow_basis).toBe("exempt");
    expect(res.data.source).toBe("exempt");
    expect(res.data.mode).toBe("all");
    expect(res.data.exempt_basis).toBeNull();
    expect(res.data.users).toEqual([]);
  });

  it("validates scope ownership on binding create and surfaces SCOPE_MISMATCH", async () => {
    useMock();
    await expect(
      collabApi.createBinding({
        scope: { kind: "project", tenant_id: TENANT, workspace_id: OTHER_WS, project_id: PROJECT },
        org: ORG,
        role: "reviewer",
        mode: "all",
      }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "SCOPE_MISMATCH" && info.status === 422;
    });

    const binding = await collabApi.createBinding({
      scope: projectScope,
      org: ORG_OTHER,
      role: "approver",
      mode: "sequential",
    });
    expect(binding.data.mode).toBe("sequential");
    expect(binding.data.org).toBe(ORG_OTHER);
    // T-04a BindingView has no org_name; callers resolve organization names separately.
    expect(binding.data.org_name).toBeUndefined();
    const updated = await collabApi.updateBinding(binding.data.id, binding.data.rev, { mode: "any" });
    expect(updated.data.rev).toBe(2);
    await collabApi.archiveBinding(updated.data.id, updated.data.rev);
    const list = await collabApi.listBindings({ scope: projectScope });
    expect(list.items.map((item) => item.id)).not.toContain(binding.data.id);
  });

  it("binds cursors to path, scope and filters", async () => {
    useMock();
    const first = await collabApi.listOrgs({ scope: workspaceScope, limit: 1 });
    expect(first.items).toHaveLength(1);
    expect(first.next_cursor).toBeTruthy();
    const second = await collabApi.listOrgs({ scope: workspaceScope, limit: 1, cursor: first.next_cursor });
    expect(second.items).toHaveLength(1);
    expect(second.items[0]?.id).not.toBe(first.items[0]?.id);
    expect(second.next_cursor).toBeNull();

    await expect(
      collabApi.listOrgs({ scope: tenantScope, limit: 1, cursor: first.next_cursor }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "cursor";
    });
  });

  it("reads and writes requirement nominations with If-Match and Idempotency-Key", async () => {
    const server = useMock();
    const req = await collabApi.getRequirement(REQ);
    expect(req.data.roles).toEqual([{ role: "owner", users: [USER_C], mode: null }]);

    const owner = await collabApi.getNomination(REQ, "owner");
    expect(owner.data).toEqual({ role: "owner", users: [USER_C], rev: 1 });
    expect(owner.allowed_actions).toEqual([]);
    const approver = await collabApi.getNomination(REQ, "approver");
    expect(approver.data).toEqual({ role: "approver", users: [], rev: 0 });

    const savedOwner = await collabApi.putNomination(REQ, "owner", owner.data.rev, [USER_C]);
    expect(savedOwner.data).toEqual({ role: "owner", users: [USER_C], rev: 2 });
    const putOwner = server.calls().at(-1);
    expect(putOwner?.headers?.["if-match"]).toBe("1");
    expect(putOwner?.headers?.["idempotency-key"]).toBeTruthy();
    expect(JSON.parse(putOwner?.body ?? "{}")).toEqual({ users: [USER_C] });

    const savedApprover = await collabApi.putNomination(REQ, "approver", 0, [USER_A, USER_B, USER_A]);
    expect(savedApprover.data).toEqual({ role: "approver", users: [USER_A, USER_B], rev: 1 });

    // Stale If-Match surfaces REV_CONFLICT.
    await expect(collabApi.putNomination(REQ, "approver", 0, [USER_A])).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "REV_CONFLICT" && info.status === 409;
    });

    // Empty users revokes the set while retaining its revision history.
    const revoked = await collabApi.putNomination(REQ, "approver", 1, []);
    expect(revoked.data).toEqual({ role: "approver", users: [], rev: 2 });

    const client = new ApiClient("http://collab.test");
    client.setToken("test-token");
    client.setTenantId(TENANT);
    const nominationPath = `/api/collab/v1/requirements/${REQ}/nominations/approver`;
    const rawPut = (body: unknown, rev: number) =>
      client.request(nominationPath, {
        method: "PUT",
        headers: { "If-Match": String(rev), "Idempotency-Key": `raw-${rev}-${Math.random()}` },
        body: JSON.stringify(body),
      });

    // Strict body validation: users is required and unknown fields are rejected.
    await expect(rawPut({}, 2)).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "users";
    });
    await expect(rawPut({ users: null }, 2)).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD" && info.field === "users";
    });
    await expect(rawPut({ users: [USER_A], extra: true }, 2)).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "INVALID_FIELD";
    });

    const savedEmpty = await collabApi.putNomination(REQ, "approver", 2, []);
    expect(savedEmpty.data).toEqual({ role: "approver", users: [], rev: 3 });
    await expect(collabApi.getNomination(REQ, "approver")).resolves.toSatisfy(
      (value: { data: { users: string[]; rev: number } }) =>
        value.data.users.length === 0 && value.data.rev === 3,
    );
  });

  it("maps permission errors and status fallback codes", async () => {
    const server = useMock();
    server.setCaller("member");
    await expect(
      collabApi.createOrg({ name: "Nope", scope: tenantScope }),
    ).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === "DENIED" && info.status === 403 && isCollabPermissionError(error);
    });
    const org = await collabApi.getOrg(ORG);
    expect(org.allowed_actions).toEqual([]);
    server.setCaller("admin");
    const adminOrg = await collabApi.getOrg(ORG);
    // T-04a people routes always return an empty allowed_actions array.
    expect(adminOrg.allowed_actions).toEqual([]);
  });
});

function WORKSPACE_RBAC_KEY(): string {
  return `workspace:${TENANT}:${WS}:`;
}
