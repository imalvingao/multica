// @vitest-environment node
// Live HTTP contract test against the real T-04a collabv1 handler.
// Opt in with COLLAB_LIVE_URL (see the T-04b integration report).
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../../api/client";
import { setApiInstance } from "../../api";
import { collabApi } from "./api";
import { collabErrorInfo } from "./errors";
import type { CollabScope } from "./schema";

const LIVE_URL = process.env.COLLAB_LIVE_URL;
const realFetch = globalThis.fetch.bind(globalThis);

const TENANT = "00000000-0000-4000-8000-000000000001";
const WS = "00000000-0000-4000-8000-000000000010";
const PROJECT = "00000000-0000-4000-8000-000000000020";
const ADMIN = "00000000-0000-4000-8000-000000000030";
const MEMBER = "00000000-0000-4000-8000-000000000031";
const LEAD = "00000000-0000-4000-8000-000000000033";
const REQ = "00000000-0000-4000-8000-000000000100";

const workspaceScope: CollabScope = { kind: "workspace", tenant_id: TENANT, workspace_id: WS, project_id: null };
const projectScope: CollabScope = { kind: "project", tenant_id: TENANT, workspace_id: WS, project_id: PROJECT };

let liveUser = ADMIN;

describe.skipIf(!LIVE_URL)("collab live T-04a HTTP contract", () => {
  let client: ApiClient;

  beforeAll(() => {
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      headers.set("X-Test-User", liveUser);
      return realFetch(input, { ...init, headers });
    });
    client = new ApiClient(LIVE_URL!);
    client.setToken("live-test-token");
    client.setTenantId(TENANT);
    setApiInstance(client);
  });

  afterAll(() => {
    vi.unstubAllGlobals();
  });

  const expectError = async (run: Promise<unknown>, code: string, status: number, field?: string) => {
    await expect(run).rejects.toSatisfy((error: unknown) => {
      const info = collabErrorInfo(error);
      return info.code === code && info.status === status && (field === undefined || info.field === field);
    });
  };

  it("runs org, member, binding, nomination and resolve flows over real HTTP", async () => {
    liveUser = ADMIN;

    const createdOrg = await collabApi.createOrg({ name: "Live Quality Group", scope: workspaceScope });
    expect(createdOrg.data.rev).toBe(1);
    expect(createdOrg.allowed_actions).toEqual([]);
    const orgId = createdOrg.data.id;
    expect(orgId).toBeTruthy();

    const addReviewer = await collabApi.addMember(orgId, createdOrg.data.rev, {
      user: MEMBER, role: "reviewer", rank: 1, primary: true,
    });
    expect(addReviewer.data.user).toBe(MEMBER);
    expect(addReviewer.data.role).toBe("reviewer");
    expect(addReviewer.allowed_actions).toEqual([]);

    const orgAfterAdd = await collabApi.getOrg(orgId);
    for (const member of [
      { user: MEMBER, role: "approver", rank: 2, primary: false },
      { user: ADMIN, role: "approver", rank: 3, primary: false },
    ]) {
      const current = await collabApi.getOrg(orgId);
      await collabApi.addMember(orgId, current.data.rev, member);
    }

    // Primary uniqueness is enforced by the server without auto-clearing.
    const beforeApproverPrimary = await collabApi.getOrg(orgId);
    const approverPrimary = await collabApi.updateMember(orgId, ADMIN, beforeApproverPrimary.data.rev, {
      role: "approver", primary: true,
    });
    expect(approverPrimary.data.primary).toBe(true);
    const beforeConflict = await collabApi.getOrg(orgId);
    await expectError(
      collabApi.updateMember(orgId, MEMBER, beforeConflict.data.rev, { role: "approver", primary: true }),
      "INVALID_FIELD",
      400,
      "primary",
    );

    // Deleting a multi-role member requires the role selector.
    const beforeDelete = await collabApi.getOrg(orgId);
    await expectError(
      collabApi.removeMember(orgId, MEMBER, beforeDelete.data.rev),
      "INVALID_FIELD",
      400,
      "role",
    );
    const afterRoleDelete = await collabApi.removeMember(orgId, MEMBER, beforeDelete.data.rev, "approver");
    expect(afterRoleDelete.data.rev).toBe(beforeDelete.data.rev + 1);
    const remaining = await collabApi.listMembers(orgId, { role: "approver" });
    expect(remaining.items.map((item) => item.user)).toEqual([ADMIN]);
    const reviewerRows = await collabApi.listMembers(orgId, { role: "reviewer" });
    expect(reviewerRows.items.map((item) => item.user)).toEqual([MEMBER]);
    expect(orgAfterAdd.data.rev).toBeGreaterThan(1);

    // Workspace-scoped org covers project-scoped binding creation.
    const binding = await collabApi.createBinding({
      scope: projectScope, org: orgId, role: "reviewer", mode: "all",
    });
    expect(binding.data.org).toBe(orgId);
    expect((binding.data as Record<string, unknown>).org_name).toBeUndefined();
    expect(binding.allowed_actions).toEqual([]);

    // Narrower project-scoped org cannot bind at workspace scope.
    const projectOrg = await collabApi.createOrg({ name: "Project Only Org", scope: projectScope });
    await expectError(
      collabApi.createBinding({ scope: workspaceScope, org: projectOrg.data.id, role: "reviewer", mode: "all" }),
      "SCOPE_MISMATCH",
      422,
    );

    // Nominations: GET fresh, PUT with If-Match, stale conflict, revoke.
    const initial = await collabApi.getNomination(REQ, "owner");
    expect(initial.data).toEqual({ role: "owner", users: [], rev: 0 });
    const saved = await collabApi.putNomination(REQ, "owner", initial.data.rev, [MEMBER, LEAD]);
    expect(saved.data).toEqual({ role: "owner", users: [MEMBER, LEAD], rev: 1 });
    await expectError(
      collabApi.putNomination(REQ, "owner", initial.data.rev, [MEMBER]),
      "REV_CONFLICT",
      409,
    );

    // Resolve: nomination beats binding; executors beat nomination.
    const fromNomination = await collabApi.resolveRole({
      scope: projectScope, req: REQ, stage: "S2", role: "owner", executors: [],
    });
    expect(fromNomination.data.users).toEqual([MEMBER, LEAD]);
    expect(fromNomination.data.source).toBe("requirement");
    expect(fromNomination.data.allow_basis).toBe("resolved");
    expect(fromNomination.allowed_actions).toEqual([]);

    const fromExecutors = await collabApi.resolveRole({
      scope: projectScope, req: REQ, stage: "S2", role: "owner", executors: [ADMIN],
    });
    expect(fromExecutors.data.users).toEqual([ADMIN]);
    expect(fromExecutors.data.allow_basis).toBe("resolved");

    // Exact requirement scope is required.
    await expectError(
      collabApi.resolveRole({ scope: workspaceScope, req: REQ, stage: "S2", role: "owner", executors: [] }),
      "SCOPE_MISMATCH",
      422,
    );

    const revoked = await collabApi.putNomination(REQ, "owner", saved.data.rev, []);
    expect(revoked.data).toEqual({ role: "owner", users: [], rev: 2 });
    const fromBinding = await collabApi.resolveRole({
      scope: projectScope, req: REQ, stage: "S2", role: "reviewer", executors: [],
    });
    expect(fromBinding.data.users).toEqual([MEMBER]);
    expect(fromBinding.data.source).toBe("project");

    // Deleting a member row with role selector leaves the org active.
    const beforeFinalDelete = await collabApi.getOrg(orgId);
    const afterFinalDelete = await collabApi.removeMember(orgId, MEMBER, beforeFinalDelete.data.rev, "reviewer");
    expect(afterFinalDelete.data.state).toBe("active");
    expect(afterFinalDelete.data.rev).toBe(beforeFinalDelete.data.rev + 1);

    // Non-admin writes are rejected by the server even though allowed_actions is [].
    liveUser = MEMBER;
    const beforeDenied = await collabApi.getOrg(orgId);
    await expectError(
      collabApi.updateOrg(orgId, beforeDenied.data.rev, { name: "Denied rename" }),
      "DENIED",
      403,
    );
  });
});
