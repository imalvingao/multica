import type { ReactNode } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { makeCollabScope, type CollabTemplateConfig } from "@multica/core/collab/schema";
import { collabTemplateApi } from "@multica/core/collab/api";
import { collabApi } from "@multica/core/collab/t10";
import { collabGateApi } from "@multica/core/collab/gates-api";
import { collabAcceptanceApi } from "@multica/core/collab/acceptances-api";
import { CollabClient, buildDeltaFields } from "@multica/core/collab/t03";
import { collabApi as collabPeopleApi } from "@multica/core/collab/t04";
import { collabApi as collabTraceApi } from "@multica/core/collab/t06/trace-api";
import { CollabClient as T08CollabClient, workspaceScope } from "@multica/core/collab/t08";
import { collabApi as collabPlanningApi } from "@multica/core/collab/t07";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { CollabRequirementCreatePage } from "./t10/requirement-create-page";
import { CollabRequirementDetailPage } from "./t10/requirement-detail-page";

// Page-level real-backend integration journeys (J1..J4) against the
// reproducible fixture `bash scripts/collab-e2e/run.sh`. The suite only runs
// when COLLAB_E2E_URL points at the live harness and is skipped otherwise.
const E2E_URL = process.env.COLLAB_E2E_URL?.replace(/\/$/, "") ?? "";

interface E2EConfig {
  tenant_id: string;
  workspace_id: string;
  project_id: string;
  user_id: string;
  requirement_id: string;
  baseline_id: string;
  users: { admin: string; lead: string; member: string; guest: string };
  tokens: { admin: string; lead: string; member: string; guest: string };
}

interface ApiScope {
  kind: "tenant" | "workspace" | "project";
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

function projectApiScope(config: E2EConfig): ApiScope {
  return {
    kind: "project",
    tenant_id: config.tenant_id,
    workspace_id: config.workspace_id,
    project_id: config.project_id,
  };
}

function workspaceApiScope(config: E2EConfig): ApiScope {
  return {
    kind: "workspace",
    tenant_id: config.tenant_id,
    workspace_id: config.workspace_id,
  };
}

const mocks = vi.hoisted(() => ({
  wsId: "",
  tenantId: "",
  userId: "",
}));

const ALL_FIELDS = ["title", "goal", "scope", "acceptance_criteria", "constraints", "priority", "owner", "expected_at", "background"];

function featureTemplateConfig(scope: CollabTemplateConfig["scope"]): CollabTemplateConfig {
  return {
    scope,
    type: "feature",
    name: "E2E Feature request",
    fields: [
      {
        key: "background",
        label: "Background",
        type: "textarea",
        required: true,
        required_on_transition: false,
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
        editable_fields: ALL_FIELDS,
        visible_fields: ALL_FIELDS,
      },
      {
        code: "reviewing",
        name: "Reviewing",
        initial: false,
        terminal: false,
        baseline_confirmed: false,
        editable_fields: ALL_FIELDS,
        visible_fields: ALL_FIELDS,
      },
      {
        code: "baselined",
        name: "Baselined",
        initial: false,
        terminal: false,
        baseline_confirmed: true,
        editable_fields: ALL_FIELDS,
        visible_fields: ALL_FIELDS,
      },
      {
        code: "done",
        name: "Done",
        initial: false,
        terminal: true,
        baseline_confirmed: false,
        editable_fields: [],
        visible_fields: ALL_FIELDS,
      },
    ],
    edges: [
      {
        from: "draft",
        to: "reviewing",
        label: "Submit review",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ALL_FIELDS,
        comment_required: false,
        handover_required: false,
        receiver_scope: null,
      },
      {
        from: "reviewing",
        to: "baselined",
        label: "Confirm baseline",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ALL_FIELDS,
        comment_required: false,
        handover_required: false,
        receiver_scope: null,
      },
      {
        from: "baselined",
        to: "done",
        label: "Finish",
        required_fields: ["title"],
        defaults: {},
        editable_fields: ["title"],
        comment_required: false,
        handover_required: false,
        receiver_scope: null,
      },
    ],
    gates: [
      {
        stage: "arch_review",
        name: "Architecture review",
        enabled: true,
        roles: ["tech_manager"],
        countersign_mode: "all",
        evidence_required: false,
        allow_exempt: false,
        separation_of_duties: false,
        handover_required: false,
        return_to: "current",
      },
    ],
    acceptances: [
      {
        key: "final",
        name: "Final acceptance",
        kind: "stage_acceptance",
        roles: ["acceptor"],
        assignees: [],
        criteria: "All checks pass",
        evidence_required: false,
        return_to: "resubmit",
      },
    ],
  };
}

function renderPage(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/e2e/collab",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="e2e">
        <NavigationProvider value={adapter}>{ui}</NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
}

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  const hook = (select: (s: typeof state) => unknown) => select(state);
  return {
    useAuthStore: Object.assign(hook, { getState: () => state }),
  };
});

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => mocks.wsId,
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), message: vi.fn() },
}));

describe.skipIf(!E2E_URL)("Collab page-level real backend journeys", () => {
  let config: E2EConfig;
  let http: ApiClient;

  beforeAll(async () => {
    const res = await fetch(`${E2E_URL}/__test/config`);
    expect(res.ok).toBe(true);
    config = (await res.json()) as E2EConfig;
    mocks.wsId = config.workspace_id;
    mocks.tenantId = config.tenant_id;
    mocks.userId = config.user_id;
    http = new ApiClient(E2E_URL);
    http.setToken("owner-token");
    http.setTenantId(config.tenant_id);
    setApiInstance(http);
  });

  beforeEach(() => {
    vi.mocked(toast.success).mockReset();
    vi.mocked(toast.error).mockReset();
    setApiInstance(http);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("J1a: creates a requirement through the create page using real templates and pickers", async () => {
    const user = userEvent.setup();
    const scope = projectApiScope(config);
    const templateScope = makeCollabScope("project", config.tenant_id, config.workspace_id, config.project_id);
    const createdTemplate = await collabTemplateApi.createTemplate(featureTemplateConfig(templateScope));
    await collabTemplateApi.activateTemplate(createdTemplate.id, { rev: createdTemplate.rev });

    const onCreated = vi.fn();
    renderPage(<CollabRequirementCreatePage initialScope={scope} onCreated={onCreated} />);

    const templatePicker = await screen.findByRole("combobox", { name: "Template" });
    await user.click(templatePicker);
    const templateList = await screen.findByRole("listbox", { name: "Template" });
    await user.click(
      await within(templateList).findByRole("option", { name: /E2E Feature request/ }),
    );

    const title = `E2E requirement ${Date.now()}`;
    await user.type(await screen.findByLabelText(/Title/), title);
    await user.type(await screen.findByLabelText(/Background/), "Real backend background");

    await user.click(screen.getByRole("combobox", { name: "Owner ID" }));
    const ownerList = await screen.findByRole("listbox", { name: "Owner ID" });
    await user.click(await within(ownerList).findByRole("option", { name: /Ada Admin/ }));

    await user.click(screen.getByRole("button", { name: "Create requirement" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalled(), { timeout: 10_000 });
    const envelope = onCreated.mock.calls[0]![0] as { data: { title: string; owner: string; type: string; values: Record<string, unknown>; template_id: string } };
    expect(envelope.data.title).toBe(title);
    expect(envelope.data.owner).toBe(config.user_id);
    expect(envelope.data.type).toBe("feature");
    expect(envelope.data.template_id).toBe(createdTemplate.id);
    expect(envelope.data.values).toMatchObject({ background: "Real backend background" });
  });

  it("J1b: transitions a requirement through the detail page using the bound template edges", async () => {
    const user = userEvent.setup();
    const scope = projectApiScope(config);
    const templateScope = makeCollabScope("project", config.tenant_id, config.workspace_id, config.project_id);
    const createdTemplate = await collabTemplateApi.createTemplate(featureTemplateConfig(templateScope));
    await collabTemplateApi.activateTemplate(createdTemplate.id, { rev: createdTemplate.rev });

    const created = await collabApi.createRequirement(
      {
        scope,
        type: "feature",
        title: `E2E transition ${Date.now()}`,
        owner: config.user_id,
        priority: "high",
        values: { background: "Transition background" },
        roles: [],
      },
      { tenantId: config.tenant_id },
    );
    const req = created.data;
    expect(req.state).toBe("draft");

    renderPage(
      <CollabRequirementDetailPage requirementId={req.id} initialScope={scope} />,
    );

    expect(await screen.findByText(req.title)).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Transition" }));
    const dialog = await screen.findByRole("dialog");
    const target = within(dialog).getByLabelText("Target state") as HTMLSelectElement;
    await waitFor(() =>
      expect(Array.from(target.options).map((option) => option.value)).toContain("reviewing"),
    );
    await user.selectOptions(target, "reviewing");
    await user.type(within(dialog).getByLabelText(/title/i), req.title);
    await user.click(within(dialog).getByRole("button", { name: "Confirm transition" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull(), { timeout: 10_000 });

    const after = await collabApi.getRequirement(req.id, { tenantId: config.tenant_id });
    expect(after.data.state).toBe("reviewing");
    expect(after.data.rev).toBeGreaterThan(req.rev);
  }, 15_000);

  it("J1c: runs a stage gate vote and acceptance decision against real role resolution", async () => {
    const scope = projectApiScope(config);
    const rootScope = makeCollabScope("project", config.tenant_id, config.workspace_id, config.project_id);
    const createdTemplate = await collabTemplateApi.createTemplate(featureTemplateConfig(rootScope));
    await collabTemplateApi.activateTemplate(createdTemplate.id, { rev: createdTemplate.rev });

    const created = await collabApi.createRequirement(
      {
        scope,
        type: "feature",
        title: `E2E gate acceptance ${Date.now()}`,
        owner: config.user_id,
        priority: "high",
        values: { background: "Gate acceptance background" },
        roles: [
          { role: "tech_manager", users: [config.users.lead] },
          { role: "acceptor", users: [config.users.member] },
        ],
      },
      { tenantId: config.tenant_id },
    );
    const req = created.data;

    const gate = await collabGateApi.submitGate({
      scope: rootScope,
      subject: { kind: "requirement", id: req.id },
      stage: "arch_review",
      proof: { type: "text", ref: "arch_review_doc", note: "" },
    });
    expect(gate.status).toBe("pending");
    expect(gate.roster.some((entry) => entry.role === "tech_manager")).toBe(true);

    const asUser = (token: string) => {
      const client = new ApiClient(E2E_URL);
      client.setToken(token);
      client.setTenantId(config.tenant_id);
      setApiInstance(client);
    };

    asUser(config.tokens.lead);
    const voted = await collabGateApi.voteGate(gate.id, { result: "pass" }, { rev: gate.rev });
    expect(voted.status).toBe("passed");

    asUser(config.tokens.admin);
    const acceptance = await collabAcceptanceApi.createAcceptance({
      scope: rootScope,
      subject: { kind: "requirement", id: req.id },
      key: "final",
    });
    expect(acceptance.status).toBe("pending");

    asUser(config.tokens.member);
    const decided = await collabAcceptanceApi.decideAcceptance(
      acceptance.id,
      { result: "passed" },
      { rev: acceptance.rev },
    );
    expect(decided.status).toBe("passed");

    asUser(config.tokens.admin);
    const reloaded = await collabAcceptanceApi.getAcceptance(acceptance.id);
    expect(reloaded.status).toBe("passed");
  }, 30_000);

  it("J2: nominates a role, reads the confirmed baseline, diffs it, and records change impact", async () => {
    const scope = workspaceApiScope(config);
    const nomination = await collabPeopleApi.putNomination(
      config.requirement_id,
      "architect",
      0,
      [config.users.lead],
    );
    expect(nomination.data.role).toBe("architect");
    expect(nomination.data.users).toContain(config.users.lead);

    const t03 = new CollabClient();
    const baselines = await t03.listBaselines({
      scope,
      requirementId: config.requirement_id,
    });
    const confirmed = baselines.items.find((item) => item.id === config.baseline_id);
    expect(confirmed).toMatchObject({ state: "confirmed", no: 1 });

    const rows = buildDeltaFields(confirmed!.snapshot, {
      goal: "Updated goal for change impact",
    });
    expect(rows.find((row) => row.field === "goal")?.changed).toBe(true);

    const change = await t03.createChange({
      scope,
      requirement_id: config.requirement_id,
      from_id: config.baseline_id,
      reason: "Clarify goal after nomination",
      delta: { goal: "Updated goal for change impact" },
      impact: {
        affected_acceptance_criteria: ["Acceptance criteria reviewed"],
        affected_epics: [],
        affected_stories: [],
        affected_iterations: [],
        affected_versions: [],
        affected_duration: "2 days",
      },
    });
    expect(change.data).toMatchObject({
      requirement_id: config.requirement_id,
      from_id: config.baseline_id,
      state: "draft",
    });
    expect(change.data.impact.affected_duration).toBe("2 days");

    const listed = await t03.listChanges({ scope, requirementId: config.requirement_id });
    expect(listed.items.some((item) => item.id === change.data.id)).toBe(true);
  }, 30_000);

  it("J4: reads events/audit/options with time truncation and revokes a nomination", async () => {
    const scope = projectApiScope(config);
    const templateScope = makeCollabScope("project", config.tenant_id, config.workspace_id, config.project_id);
    const createdTemplate = await collabTemplateApi.createTemplate(featureTemplateConfig(templateScope));
    await collabTemplateApi.activateTemplate(createdTemplate.id, { rev: createdTemplate.rev });

    const created = await collabApi.createRequirement(
      {
        scope,
        type: "feature",
        title: `E2E trace ${Date.now()}`,
        owner: config.user_id,
        priority: "high",
        values: { background: "Trace background" },
        roles: [],
      },
      { tenantId: config.tenant_id },
    );
    const req = created.data;

    const nominated = await collabPeopleApi.putNomination(
      req.id,
      "reviewer",
      0,
      [config.users.lead],
    );
    expect(nominated.data.users).toEqual([config.users.lead]);
    const revoked = await collabPeopleApi.putNomination(
      req.id,
      "reviewer",
      nominated.data.rev,
      [],
    );
    expect(revoked.data.users).toEqual([]);
    expect(revoked.data.rev).toBeGreaterThan(nominated.data.rev);

    const transitioned = await collabApi.transitionRequirement(
      req.id,
      req.rev,
      { to: "reviewing", values: { title: req.title } },
      { tenantId: config.tenant_id },
    );
    expect(transitioned.data.state).toBe("reviewing");

    const events = await collabTraceApi.listEvents({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      entity: `requirement:${req.id}`,
    });
    expect(
      events.items.some(
        (event) => event.type === "demand.requirement.transitioned",
      ),
    ).toBe(true);

    const before = new Date(Date.now() - 60_000).toISOString();
    const truncated = await collabTraceApi.listEvents({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      entity: `requirement:${req.id}`,
      until: before,
    });
    expect(truncated.items).toHaveLength(0);

    const audit = await collabTraceApi.listAudit({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      targetId: req.id,
      limit: 50,
    });
    expect(audit.items.length).toBeGreaterThan(0);

    const eventActors = await collabTraceApi.listEventOptions({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      field: "actor",
    });
    expect(eventActors.items.some((item) => item.label === "Ada Admin")).toBe(true);

    const auditActors = await collabTraceApi.listAuditOptions({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      field: "actor",
    });
    expect(auditActors.items.some((item) => item.label === "Ada Admin")).toBe(true);

    const context = await collabTraceApi.getContext({
      tenantId: config.tenant_id,
      workspaceId: config.workspace_id,
      taskId: req.id,
    });
    expect(context.valid_at).toBeTruthy();
    expect(context.principal.tenant_id).toBe(config.tenant_id);
  }, 30_000);

  it("J3: dispatches a story into an iteration and a release through the real planning APIs", async () => {
    const scope = workspaceApiScope(config);
    const t08 = new T08CollabClient(http);
    const epic = await t08.createEpic({
      scope: workspaceScope(config.workspace_id, config.tenant_id),
      title: `E2E planning epic ${Date.now()}`,
      baseline: config.baseline_id,
    });

    const storyResponse = await fetch(`${E2E_URL}/__test/stories`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        epic: epic.id,
        title: `E2E planning story ${Date.now()}`,
        solution_refs: [],
      }),
    });
    expect(storyResponse.status).toBe(200);
    const story = (await storyResponse.json()) as { id: string; rev: number };

    const start = new Date();
    const end = new Date(start.getTime() + 7 * 24 * 60 * 60 * 1000);
    const iteration = await collabPlanningApi.createIteration({
      scope,
      name: `E2E iteration ${Date.now()}`,
      goal: "Verify story dispatch",
      requirement_ids: [config.requirement_id],
      start_at: start.toISOString(),
      end_at: end.toISOString(),
    });
    expect(iteration.data.state).toBe("plan");
    expect(iteration.data.requirement_ids).toContain(config.requirement_id);

    const release = await collabPlanningApi.createRelease({
      scope,
      number: "1.0.0",
      name: "E2E release",
      kind: "major",
      main: "main",
      target: "release/e2e",
      content: [{ kind: "story", id: story.id }],
    });
    expect(release.data.state).toBe("plan");
    expect(release.data.content.some((ref) => ref.id === story.id && ref.kind === "story")).toBe(true);

    const releases = await collabPlanningApi.listReleases({ scope });
    expect(releases.items.some((item) => item.id === release.data.id)).toBe(true);
  }, 30_000);
});
