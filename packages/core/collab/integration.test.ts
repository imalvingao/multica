// @vitest-environment node
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { ApiClient } from "../api/client";
import { setApiInstance } from "../api";
import { ApiError, errorCode } from "../api/errors";
import { collabTemplateApi, type CollabTemplateApi } from "./api";
import {
  makeCollabScope,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
} from "./schema";

/**
 * Live collab v1 integration test. It runs only when COLLAB_INTEGRATION_BASE_URL
 * points at an isolated backend with the simulated identities below (matching
 * the tenant -> workspace -> project scope fixture). Without the env var the
 * suite is skipped so unit tests stay hermetic.
 */
const BASE_URL = process.env.COLLAB_INTEGRATION_BASE_URL?.trim() ?? "";
const describeIntegration = BASE_URL ? describe : describe.skip;

const IDS = {
  tenantA: "00000000-0000-4000-8000-000000000101",
  tenantB: "00000000-0000-4000-8000-000000000102",
  wsA1: "00000000-0000-4000-8000-000000001101",
  wsA2: "00000000-0000-4000-8000-000000001102",
  projA1: "00000000-0000-4000-8000-000000001201",
  projA2: "00000000-0000-4000-8000-000000001202",
  adminA: "00000000-0000-4000-8000-000000002101",
  leadA: "00000000-0000-4000-8000-000000002102",
  memberA: "00000000-0000-4000-8000-000000002103",
  guestA: "00000000-0000-4000-8000-000000002104",
  adminB: "00000000-0000-4000-8000-000000002105",
} as const;

function useIdentity(userId: string, tenantId: string = IDS.tenantA): ApiClient {
  const client = new ApiClient(BASE_URL);
  client.setToken(userId);
  client.setTenantId(tenantId);
  setApiInstance(client);
  return client;
}

function scopeFor(
  kind: "tenant" | "workspace" | "project",
  workspaceId: string = IDS.wsA1,
  projectId: string = IDS.projA1,
): CollabScope {
  if (kind === "tenant") return makeCollabScope("tenant", IDS.tenantA);
  if (kind === "workspace") {
    return makeCollabScope("workspace", IDS.tenantA, workspaceId);
  }
  return makeCollabScope("project", IDS.tenantA, workspaceId, projectId);
}

function validConfig(scope: CollabScope, type: string, name: string): CollabTemplateConfig {
  return {
    scope: { ...scope },
    type,
    name,
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: true,
        default: "high",
        options: ["high", "low"],
      },
      {
        key: "summary",
        label: "Summary",
        type: "text",
        required: false,
        options: [],
      },
    ],
    states: [
      {
        code: "draft",
        name: "Draft",
        initial: true,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["summary"],
        visible_fields: ["summary", "impact"],
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: [],
        visible_fields: ["summary"],
      },
      {
        code: "done",
        name: "Done",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: [],
      },
    ],
    edges: [
      {
        from: "draft",
        to: "baselined",
        label: "Confirm",
        required_fields: ["summary"],
        defaults: { impact: "low" },
        editable_fields: ["summary"],
        comment_required: true,
        handover_required: true,
        receiver_scope: { kinds: ["user", "agent"], roles: ["owner"], user_ids: [] },
      },
      {
        from: "baselined",
        to: "done",
        label: "",
        required_fields: [],
        defaults: {},
        editable_fields: [],
        comment_required: false,
        handover_required: false,
        receiver_scope: { kinds: [], roles: [], user_ids: [] },
      },
    ],
    gates: [
      {
        stage: "baseline_review",
        name: "Baseline review",
        enabled: true,
        roles: ["reviewer"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: true,
        separation_of_duties: true,
        handover_required: false,
        return_to: "current",
      },
    ],
    acceptances: [
      {
        key: "final",
        name: "Final acceptance",
        kind: "user_final",
        roles: [],
        assignees: ["44444444-4444-4444-8444-444444444444"],
        criteria: "All acceptance criteria verified with evidence.",
        evidence_required: true,
        return_to: "baseline_review",
      },
    ],
  };
}

function jointWorkflowConfig(scope: CollabScope, type: string): CollabTemplateConfig {
  const emptyReceiverScope = { kinds: [], roles: [], user_ids: [] };
  return {
    scope: { ...scope },
    type,
    name: "Joint workflow",
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: false,
        default: "high",
        options: ["high", "low"],
      },
    ],
    states: [
      {
        code: "draft",
        name: "Draft",
        initial: true,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "goal", "scope", "impact", "owner", "priority"],
        visible_fields: ["title", "goal", "scope", "impact", "owner", "priority"],
      },
      {
        code: "reviewing",
        name: "Reviewing",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title", "scope"],
        visible_fields: ["title", "goal", "scope", "impact"],
      },
      {
        code: "approved",
        name: "Approved",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ["title"],
        visible_fields: ["title", "scope"],
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: ["title"],
        visible_fields: ["title"],
      },
      {
        code: "done",
        name: "Done",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: ["title"],
      },
    ],
    edges: [
      {
        from: "draft",
        to: "reviewing",
        label: "Start review",
        required_fields: ["owner", "goal"],
        defaults: { scope: "default scope" },
        editable_fields: ["title", "goal", "scope", "impact", "owner"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "draft",
        to: "baselined",
        label: "Direct baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "reviewing",
        to: "approved",
        label: "Approve",
        required_fields: ["scope"],
        defaults: {},
        editable_fields: ["title", "scope"],
        comment_required: true,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "reviewing",
        to: "draft",
        label: "Return to draft",
        required_fields: [],
        defaults: {},
        editable_fields: ["title", "goal"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "approved",
        to: "done",
        label: "Close",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ["title"],
        comment_required: true,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
      {
        from: "baselined",
        to: "done",
        label: "Finish baseline",
        required_fields: [],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
        receiver_scope: emptyReceiverScope,
      },
    ],
    gates: [],
    acceptances: [],
  };
}

type RawResponse = { status: number; body: Record<string, unknown> };

async function rawRequest(
  path: string,
  options: {
    method?: string;
    token: string;
    tenant?: string;
    body?: unknown;
    ifMatch?: number;
    idempotencyKey?: string;
  },
): Promise<RawResponse> {
  const method = options.method ?? "GET";
  const headers: Record<string, string> = {
    Authorization: `Bearer ${options.token}`,
    "X-Tenant-ID": options.tenant ?? IDS.tenantA,
  };
  if (options.body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET") {
    headers["Idempotency-Key"] =
      options.idempotencyKey ?? `joint-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
  }
  if (options.ifMatch !== undefined) headers["If-Match"] = String(options.ifMatch);
  const response = await fetch(`${BASE_URL}/api/collab/v1${path}`, {
    method,
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
  });
  const text = await response.text();
  return { status: response.status, body: text ? (JSON.parse(text) as Record<string, unknown>) : {} };
}

async function expectApiError(
  promise: Promise<unknown>,
  status: number,
  code: string,
): Promise<ApiError> {
  try {
    await promise;
  } catch (err) {
    expect(err).toBeInstanceOf(ApiError);
    const apiErr = err as ApiError;
    expect(apiErr.status).toBe(status);
    expect(errorCode(apiErr)).toBe(code);
    return apiErr;
  }
  throw new Error(`expected ApiError ${status} ${code}, request succeeded`);
}

describeIntegration("collab template API live integration", () => {
  const api: CollabTemplateApi = collabTemplateApi;

  beforeAll(() => {
    // Fail fast if the configured backend is unreachable before running tests.
    useIdentity(IDS.adminA);
  });

  afterAll(() => {
    setApiInstance(null as unknown as ApiClient);
  });

  it("configures scoped templates, resolves inheritance, and archives active versions", async () => {
    const type = `cfg_${Date.now().toString(36)}`;
    const tenant = scopeFor("tenant");
    const workspace = scopeFor("workspace");
    const siblingWorkspace = scopeFor("workspace", IDS.wsA2);
    const project = scopeFor("project");

    useIdentity(IDS.adminA);
    const tenantDraft = await api.createTemplate(validConfig(tenant, type, "Tenant baseline"));
    expect(tenantDraft).toMatchObject({
      type,
      name: "Tenant baseline",
      version: 1,
      state: "draft",
      rev: 1,
      scope: tenant,
    });
    expect(tenantDraft.allowed_actions).toEqual(["update", "activate", "archive"]);

    const tenantActive = await api.activateTemplate(tenantDraft.id, { rev: tenantDraft.rev });
    expect(tenantActive).toMatchObject({ state: "active", rev: 2 });
    expect(tenantActive.allowed_actions).toEqual(["archive"]);

    const adminRead = await api.getTemplate(tenantActive.id);
    expect(adminRead.allowed_actions).toEqual(["archive"]);

    useIdentity(IDS.leadA);
    const inherited = await api.listTemplates({ scope: project, view: "effective", type });
    expect(inherited.items).toHaveLength(1);
    expect(inherited.items[0]).toMatchObject({
      id: tenantActive.id,
      inherited: true,
      state: "active",
      scope: tenant,
      source_scope: tenant,
      shadowed: [],
    });
    expect(await api.listTemplates({ scope: project, view: "versions", type })).toMatchObject({
      items: [],
    });

    // Workspace override for the same type shadows the tenant default.
    useIdentity(IDS.adminA);
    const wsDraft = await api.createTemplate(
      validConfig(workspace, type, "Workspace baseline"),
    );
    expect(wsDraft.version).toBe(1);
    const wsUpdated = await api.updateTemplate(
      wsDraft.id,
      { ...validConfig(workspace, type, "Workspace baseline updated") },
      { rev: wsDraft.rev },
    );
    expect(wsUpdated).toMatchObject({ name: "Workspace baseline updated", rev: 2 });
    const wsActive = await api.activateTemplate(wsUpdated.id, { rev: wsUpdated.rev });
    expect(wsActive).toMatchObject({ state: "active", rev: 3 });

    useIdentity(IDS.leadA);
    const projectAfterWs = await api.listTemplates({ scope: project, view: "effective", type });
    expect(projectAfterWs.items).toHaveLength(1);
    expect(projectAfterWs.items[0]).toMatchObject({
      id: wsActive.id,
      inherited: true,
      scope: workspace,
      source_scope: workspace,
    });
    expect(projectAfterWs.items[0]!.shadowed).toEqual([
      { scope: tenant, template_id: tenantActive.id, version: tenantActive.version },
    ]);

    useIdentity(IDS.adminA);
    const sibling = await api.listTemplates({
      scope: siblingWorkspace,
      view: "effective",
      type,
    });
    expect(sibling.items[0]).toMatchObject({
      id: tenantActive.id,
      inherited: true,
      source_scope: tenant,
    });

    // Project lead creates a project override confined to this project.
    useIdentity(IDS.leadA);
    const projDraft = await api.createTemplate(validConfig(project, type, "Project baseline"));
    expect(projDraft.allowed_actions).toEqual(["update", "activate", "archive"]);
    const projActive = await api.activateTemplate(projDraft.id, { rev: projDraft.rev });
    expect(projActive.state).toBe("active");

    const projectOwn = await api.listTemplates({ scope: project, view: "effective", type });
    expect(projectOwn.items[0]).toMatchObject({
      id: projActive.id,
      inherited: false,
      scope: project,
      source_scope: project,
    });
    expect(projectOwn.items[0]!.shadowed.map((item) => item.template_id)).toEqual([
      wsActive.id,
      tenantActive.id,
    ]);

    const projectVersions = await api.listTemplates({
      scope: project,
      view: "versions",
      type,
    });
    expect(projectVersions.items.map((item) => item.id)).toEqual([projActive.id]);

    // A sibling project in the same workspace still inherits the workspace override.
    const siblingProject = scopeFor("project", IDS.wsA1, IDS.projA2);
    const siblingProjectEffective = await api.listTemplates({
      scope: siblingProject,
      view: "effective",
      type,
    });
    expect(siblingProjectEffective.items).toHaveLength(1);
    expect(siblingProjectEffective.items[0]).toMatchObject({
      id: wsActive.id,
      inherited: true,
      scope: workspace,
      source_scope: workspace,
    });
    expect(siblingProjectEffective.items[0]!.shadowed).toEqual([
      { scope: tenant, template_id: tenantActive.id, version: tenantActive.version },
    ]);
    const siblingProjectVersions = await api.listTemplates({
      scope: siblingProject,
      view: "versions",
      type,
    });
    expect(siblingProjectVersions.items).toEqual([]);

    // Deactivating the active project override falls back to the workspace override.
    const projArchived = await api.archiveActiveTemplate(projActive.id, {
      rev: projActive.rev,
    });
    expect(projArchived).toMatchObject({ state: "archived" });
    expect(projArchived?.allowed_actions).toEqual([]);

    const fallbackWorkspace = await api.listTemplates({
      scope: project,
      view: "effective",
      type,
    });
    expect(fallbackWorkspace.items[0]).toMatchObject({
      id: wsActive.id,
      inherited: true,
      source_scope: workspace,
    });
    expect(fallbackWorkspace.items[0]!.shadowed).toEqual([
      { scope: tenant, template_id: tenantActive.id, version: tenantActive.version },
    ]);

    // Deactivating the workspace override falls back to the tenant default.
    useIdentity(IDS.adminA);
    const wsArchived = await api.archiveActiveTemplate(wsActive.id, { rev: wsActive.rev });
    expect(wsArchived).toMatchObject({ state: "archived" });

    useIdentity(IDS.leadA);
    const fallbackTenant = await api.listTemplates({ scope: project, view: "effective", type });
    expect(fallbackTenant.items[0]).toMatchObject({
      id: tenantActive.id,
      inherited: true,
      source_scope: tenant,
    });
    expect(fallbackTenant.items[0]!.shadowed).toEqual([]);

    // Draft versions are archived via DELETE and remain in the exact-scope version list.
    useIdentity(IDS.adminA);
    const wsDraft2 = await api.createTemplate(validConfig(workspace, type, "Workspace draft v2"));
    expect(wsDraft2).toMatchObject({ version: 2, state: "draft", rev: 1 });
    const draftArchived = await api.archiveTemplate(wsDraft2.id, { rev: wsDraft2.rev });
    expect(draftArchived).toMatchObject({ state: "archived", rev: 2 });
    expect(draftArchived?.allowed_actions).toEqual([]);

    const workspaceVersions = await api.listTemplates({
      scope: workspace,
      view: "versions",
      type,
    });
    expect(workspaceVersions.items.map((item) => [item.version, item.state])).toEqual([
      [2, "archived"],
      [1, "archived"],
    ]);

    const tenantVersions = await api.listTemplates({ scope: tenant, view: "versions", type });
    expect(tenantVersions.items.map((item) => item.id)).toEqual([tenantActive.id]);
  });

  it("rejects invalid configs, stale revisions, immutable writes, and denied overrides", async () => {
    const type = `deny_${Date.now().toString(36)}`;
    const tenant = scopeFor("tenant");
    const project = scopeFor("project");

    useIdentity(IDS.adminA);
    const invalid = validConfig(tenant, type, "Invalid");
    invalid.states[0]!.initial = false;
    const validationErr = await expectApiError(
      api.createTemplate(invalid),
      400,
      "INVALID_FIELD",
    );
    expect(JSON.stringify(validationErr.body)).toContain("trace_id");

    useIdentity(IDS.leadA);
    const draft = await api.createTemplate(validConfig(project, type, "Project draft"));
    expect(draft.allowed_actions).toEqual(["update", "activate", "archive"]);

    const staleErr = await expectApiError(
      api.updateTemplate(
        draft.id,
        validConfig(project, type, "Stale edit"),
        { rev: draft.rev + 99 },
      ),
      409,
      "REV_CONFLICT",
    );
    expect(JSON.stringify(staleErr.body)).toContain("trace_id");

    // Unauthorized overrides are rejected and do not persist.
    useIdentity(IDS.guestA);
    await expectApiError(
      api.createTemplate(validConfig(project, type, "Guest override")),
      403,
      "DENIED",
    );
    useIdentity(IDS.memberA);
    await expectApiError(
      api.createTemplate(validConfig(project, type, "Member override")),
      403,
      "DENIED",
    );
    await expectApiError(
      api.createTemplate(validConfig(tenant, type, "Lead tenant override")),
      403,
      "DENIED",
    );
    useIdentity(IDS.adminB);
    await expectApiError(
      api.createTemplate(validConfig(project, type, "Foreign override")),
      404,
      "NOT_FOUND",
    );

    useIdentity(IDS.leadA);
    const versionsAfterDenied = await api.listTemplates({
      scope: project,
      view: "versions",
      type,
    });
    expect(versionsAfterDenied.items.map((item) => item.id)).toEqual([draft.id]);

    const activated = await api.activateTemplate(draft.id, { rev: draft.rev });
    expect(activated).toMatchObject({ state: "active", rev: draft.rev + 1 });
    expect(activated.allowed_actions).toEqual(["archive"]);

    const immutableErr = await expectApiError(
      api.updateTemplate(
        draft.id,
        validConfig(project, type, "Too late"),
        { rev: activated.rev },
      ),
      422,
      "INVALID_EDGE",
    );
    expect(JSON.stringify(immutableErr.body)).toContain("trace_id");

    const activeAfterRejectedWrite: CollabTemplateRecord = await api.getTemplate(draft.id);
    expect(activeAfterRejectedWrite).toMatchObject({
      state: "active",
      rev: activated.rev,
      name: "Project draft",
    });
  });

  it("configures a workflow template, then creates a requirement and drives its transitions", async () => {
    const type = `joint_${Date.now().toString(36)}`;
    const project = scopeFor("project");

    // 1. Configure and activate a project-scope workflow through the frontend API.
    useIdentity(IDS.leadA);
    const draft = await api.createTemplate(jointWorkflowConfig(project, type));
    expect(draft).toMatchObject({ state: "draft", version: 1, rev: 1 });
    const active = await api.activateTemplate(draft.id, { rev: draft.rev });
    expect(active).toMatchObject({ state: "active", rev: 2 });

    // 2. Create a requirement; it pins the active template version/rev.
    const createdRes = await rawRequest("/requirements", {
      method: "POST",
      token: IDS.memberA,
      body: {
        scope: project,
        type,
        title: "Joint workflow requirement",
        owner: IDS.memberA,
        priority: "p1",
        values: { impact: "high" },
        roles: [{ role: "owner", users: [IDS.memberA] }],
      },
    });
    expect(createdRes.status).toBe(201);
    expect(createdRes.body.trace_id).toBeTruthy();
    const created = createdRes.body.data as Record<string, unknown>;
    const requirementId = created.id as string;
    expect(requirementId).toMatch(/^[0-9a-f-]{36}$/);
    expect(created).toMatchObject({
      state: "draft",
      rev: 1,
      template_id: active.id,
      template_version: active.version,
      template_rev: active.rev,
    });

    // 3. The configured baseline_confirmed state cannot be entered by an ordinary transition.
    const baselineRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "baselined", comment: "Direct baseline attempt" },
      ifMatch: 1,
    });
    expect(baselineRes.status).toBe(422);
    expect(baselineRes.body.code).toBe("INVALID_EDGE");

    // 4. The configured edge requires the custom goal field before draft -> reviewing.
    const missingGoalRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "reviewing" },
      ifMatch: 1,
    });
    expect(missingGoalRes.status).toBe(400);
    expect(missingGoalRes.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "values.goal",
    });
    const stillDraft = await rawRequest(`/requirements/${requirementId}`, {
      token: IDS.memberA,
    });
    expect(stillDraft.status).toBe(200);
    expect(stillDraft.body.data).toMatchObject({ state: "draft", rev: 1 });

    const reviewingRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "reviewing", values: { goal: "Ship joint scenario" } },
      ifMatch: 1,
    });
    expect(reviewingRes.status).toBe(200);
    const reviewing = reviewingRes.body.data as Record<string, unknown>;
    expect(reviewing).toMatchObject({
      state: "reviewing",
      rev: 2,
      values: {
        goal: "Ship joint scenario",
        scope: "default scope",
        impact: "high",
      },
    });

    // 5. reviewing -> approved requires both the scope field and a comment.
    const missingCommentRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "approved", values: { scope: "Project scope" } },
      ifMatch: 2,
    });
    expect(missingCommentRes.status).toBe(400);
    expect(missingCommentRes.body).toMatchObject({
      code: "INVALID_FIELD",
      field: "comment",
    });
    const stillReviewing = await rawRequest(`/requirements/${requirementId}`, {
      token: IDS.memberA,
    });
    expect(stillReviewing.body.data).toMatchObject({ state: "reviewing", rev: 2 });

    const approvedRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: {
        to: "approved",
        comment: "Approved with scope",
        values: { scope: "Project scope" },
      },
      ifMatch: 2,
    });
    expect(approvedRes.status).toBe(200);
    const approved = approvedRes.body.data as Record<string, unknown>;
    expect(approved).toMatchObject({
      state: "approved",
      rev: 3,
      values: { scope: "Project scope" },
    });

    const notesRes = await rawRequest(`/requirements/${requirementId}/notes`, {
      token: IDS.memberA,
    });
    expect(notesRes.status).toBe(200);
    const notes = notesRes.body.items as Record<string, unknown>[];
    expect(notes).toHaveLength(1);
    expect(notes[0]).toMatchObject({
      kind: "transition",
      body: "Approved with scope",
    });

    // 6. approved -> done requires a comment and lands in the terminal state.
    const doneRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "done", comment: "Closing joint flow" },
      ifMatch: 3,
    });
    expect(doneRes.status).toBe(200);
    expect(doneRes.body.data).toMatchObject({ state: "done", rev: 4 });

    const afterDoneRes = await rawRequest(`/requirements/${requirementId}/transition`, {
      method: "POST",
      token: IDS.memberA,
      body: { to: "reviewing", comment: "Reopen attempt" },
      ifMatch: 4,
    });
    expect(afterDoneRes.status).toBe(422);
    expect(afterDoneRes.body.code).toBe("INVALID_EDGE");

    const finalRequirement = await rawRequest(`/requirements/${requirementId}`, {
      token: IDS.memberA,
    });
    expect(finalRequirement.body.data).toMatchObject({ state: "done", rev: 4 });
  });
});
