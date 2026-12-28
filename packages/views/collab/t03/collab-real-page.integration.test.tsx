import { describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { Workspace } from "@multica/core/types";
import { CollabClient, type CollabRequest, type CollabTransport } from "@multica/core/collab/t03";
import {
  BaselineComparePage,
  BaselineDetailPage,
  CollabClientProvider,
  RequirementWorkbenchPage,
} from "./index";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), message: vi.fn() },
}));

const BASE_URL = process.env.COLLAB_REAL_API_URL?.replace(/\/$/, "") ?? "";
const TENANT_ID = process.env.COLLAB_REAL_TENANT_ID ?? "";
const WORKSPACE_ID = process.env.COLLAB_REAL_WORKSPACE_ID ?? "";
const WORKSPACE_SLUG = process.env.COLLAB_REAL_WORKSPACE_SLUG ?? "t03b-workspace";
const PROJECT_ID = process.env.COLLAB_REAL_PROJECT_ID ?? "";
const TOKENS = {
  owner: process.env.COLLAB_REAL_OWNER_TOKEN ?? "",
  reviewer1: process.env.COLLAB_REAL_REVIEWER1_TOKEN ?? "",
  reviewer2: process.env.COLLAB_REAL_REVIEWER2_TOKEN ?? "",
};
const OWNER_USER_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1";
const REVIEWER1_USER_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2";
const REVIEWER2_USER_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3";

const scope = {
  kind: "project" as const,
  tenant_id: TENANT_ID,
  workspace_id: WORKSPACE_ID,
  project_id: PROJECT_ID,
};

function workspace(): Workspace {
  return {
    id: WORKSPACE_ID,
    name: "T03B Workspace",
    slug: WORKSPACE_SLUG,
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "T3B",
    avatar_url: null,
    tenant_id: TENANT_ID,
    created_at: "2026-12-27T00:00:00Z",
    updated_at: "2026-12-27T00:00:00Z",
  };
}

function makeClient(getToken: () => string): CollabClient {
  const transport: CollabTransport = async (request: CollabRequest) => {
    const response = await fetch(`${BASE_URL}/api/collab/v1${request.path}`, {
      method: request.method,
      headers: {
        Authorization: `Bearer ${getToken()}`,
        "Content-Type": "application/json",
        "X-Tenant-ID": TENANT_ID,
        "X-Workspace-ID": WORKSPACE_ID,
        ...(request.headers ?? {}),
      },
      ...(request.body !== undefined ? { body: JSON.stringify(request.body) } : {}),
    });
    const text = await response.text();
    let body: unknown = text;
    try {
      body = text ? JSON.parse(text) : null;
    } catch {
      // keep text
    }
    return { status: response.status, body };
  };
  return new CollabClient(transport);
}

async function rawPost(path: string, body: unknown, token: string) {
  const response = await fetch(`${BASE_URL}/api/collab/v1${path}`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${token}`,
      "Content-Type": "application/json",
      "X-Tenant-ID": TENANT_ID,
      "X-Workspace-ID": WORKSPACE_ID,
      "Idempotency-Key": `t03b-ui-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    },
    body: JSON.stringify(body),
  });
  return { status: response.status, body: (await response.json()) as Record<string, unknown> };
}

function renderPage(client: CollabClient, ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  queryClient.setQueryData(workspaceKeys.list(), [workspace()]);
  const navigation: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: `/${WORKSPACE_SLUG}/collab`,
    hash: "",
    searchParams: new URLSearchParams(),
    openInNewTab: vi.fn(),
    getShareableUrl: (path: string) => path,
  };
  return renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <NavigationProvider value={navigation}>
        <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
          <CollabClientProvider client={client}>{ui}</CollabClientProvider>
        </WorkspaceSlugProvider>
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

function renderWorkbench(client: CollabClient, requirementId: string) {
  return renderPage(client, <RequirementWorkbenchPage requirementId={requirementId} />);
}

async function fillBaselineFields(dialog: HTMLElement) {
  const el = within(dialog);
  fireEvent.change(el.getByLabelText("Goal"), { target: { value: "Provide audited export through the real UI" } });
  fireEvent.change(el.getByLabelText("Target state"), { target: { value: "baseline_confirmed" } });
  fireEvent.change(el.getByLabelText("Scope boundary"), { target: { value: "Audit log export only" } });
  fireEvent.change(el.getByLabelText("Acceptance criteria"), {
    target: { value: "Export completes within 5 minutes\nAll rows are authorized" },
  });
  fireEvent.change(el.getByLabelText("Priority"), { target: { value: "high" } });
  fireEvent.change(el.getByLabelText("Constraints"), { target: { value: "No external credentials" } });
  fireEvent.change(el.getByLabelText("Related roles"), {
    target: { value: `reviewer: ${REVIEWER1_USER_ID}, ${REVIEWER2_USER_ID}` },
  });
  fireEvent.change(el.getByLabelText("Dependencies and risks"), { target: { value: "Audit storage retention" } });
  fireEvent.change(el.getByLabelText("Expected time"), { target: { value: "2027-01-15" } });
}

const describeReal =
  BASE_URL && TENANT_ID && WORKSPACE_ID && PROJECT_ID && TOKENS.owner && TOKENS.reviewer1 && TOKENS.reviewer2
    ? describe
    : describe.skip;

describeReal("real collab workbench page flow", () => {
  it("creates a baseline draft and confirms it with a human reviewer against the live API", async () => {
    const title = `T03B Real UI Audit Export ${Date.now()}`;
    const created = await rawPost(
      "/requirements",
      {
        scope,
        type: "requirement",
        title,
        owner: OWNER_USER_ID,
        priority: "high",
        values: { goal: "Provide audited export through the real UI", scope: "Audit log export only" },
        roles: [{ role: "reviewer", users: [REVIEWER1_USER_ID, REVIEWER2_USER_ID] }],
      },
      TOKENS.owner,
    );
    expect(created.status).toBe(201);
    const requirementId = (created.body.data as { id: string }).id;

    let activeToken = TOKENS.owner;
    const client = makeClient(() => activeToken);
    const user = userEvent.setup();

    renderWorkbench(client, requirementId);
    expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
    expect(await screen.findByTestId("baseline-gate")).toHaveAttribute("data-gate", "blocked");
    expect(screen.getByTestId("current-baseline")).toHaveTextContent("No confirmed baseline yet");

    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    await user.click(await screen.findByRole("button", { name: "Create baseline" }));
    const createDialog = await screen.findByRole("dialog");
    await fillBaselineFields(createDialog);
    await user.click(within(createDialog).getByRole("button", { name: "Create baseline" }));
    await waitFor(async () => {
      const baselines = await client.listBaselines({ requirementId, scope });
      expect(baselines.items).toHaveLength(1);
      expect(baselines.items[0]).toMatchObject({ state: "draft", no: 0 });
    });
    expect(screen.getByTestId("baseline-gate")).toHaveAttribute("data-gate", "blocked");

    // Human reviewers pass the review gate (all countersign mode).
    const req1 = (await client.getRequirement(requirementId)).data;
    activeToken = TOKENS.reviewer1;
    await client.createReview(requirementId, { result: "passed", opinion: "Real UI reviewer one passed" }, { ifMatch: req1.rev });
    const req2 = (await client.getRequirement(requirementId)).data;
    activeToken = TOKENS.reviewer2;
    await client.createReview(requirementId, { result: "passed", opinion: "Real UI reviewer two passed" }, { ifMatch: req2.rev });

    cleanup();
    activeToken = TOKENS.reviewer1;
    const reviewer = userEvent.setup();
    renderWorkbench(client, requirementId);
    expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
    expect(await screen.findByTestId("baseline-gate")).toHaveAttribute("data-gate", "blocked");
    await reviewer.click(await screen.findByRole("tab", { name: "Baselines" }));
    const confirmButton = await screen.findByRole("button", { name: "Confirm baseline" });
    await waitFor(() => expect(confirmButton).toBeEnabled());
    await reviewer.click(confirmButton);
    const confirmDialog = await screen.findByRole("dialog");
    await reviewer.type(within(confirmDialog).getByLabelText("Reference"), "real-ui-confirm-v1");
    const submit = within(confirmDialog).getByRole("button", { name: "Confirm baseline" });
    await waitFor(() => expect(submit).toBeEnabled());
    await reviewer.click(submit);

    await waitFor(() =>
      expect(screen.getByTestId("baseline-gate")).toHaveAttribute("data-gate", "open"),
    );
    expect(screen.getByTestId("current-baseline")).toHaveTextContent("Baseline v1 is current");

    const baselinesAfterConfirm = await client.listBaselines({ requirementId, scope });
    const v1 = baselinesAfterConfirm.items.find((item) => item.state === "confirmed" && item.no === 1);
    expect(v1).toBeTruthy();

    // T-03b real version flow: create a change from v1 and approve it into v2,
    // then render the real detail and compare pages against the live API.
    activeToken = TOKENS.owner;
    const change = (
      await client.createChange({
        scope,
        requirement_id: requirementId,
        from_id: v1!.id,
        reason: "Tighten export SLA from real UI",
        delta: {
          acceptance_criteria: [
            "Export completes within 3 minutes",
            "All rows are authorized",
            "Exports are logged",
          ],
        },
        impact: {
          affected_acceptance_criteria: ["Export completes within 5 minutes"],
          affected_epics: ["Epic A"],
          affected_stories: [],
          affected_iterations: [],
          affected_versions: ["v-next"],
          affected_duration: "2 days",
        },
      })
    ).data;
    const assessing = await client.updateChange(change.id, { state: "assessing" }, { ifMatch: change.rev });
    const pending = await client.updateChange(change.id, { state: "pending_confirm" }, { ifMatch: assessing.data.rev });
    activeToken = TOKENS.reviewer1;
    const approved = await client.decideChange(
      change.id,
      "approve",
      { type: "file", ref: "real-ui-change-proof-v2" },
      { ifMatch: pending.data.rev },
    );
    expect(approved.data.state).toBe("confirmed");
    expect(approved.data.no).toBe(2);
    const v2Id = approved.data.baseline_id;
    expect(v2Id).toBeTruthy();
    const versions = (await client.listBaselines({ requirementId, scope })).items;
    expect(versions.find((item) => item.id === v1!.id)).toMatchObject({ state: "superseded", no: 1 });
    expect(versions.find((item) => item.id === v2Id)).toMatchObject({ state: "confirmed", no: 2 });

    cleanup();
    renderPage(client, <BaselineDetailPage baselineId={v1!.id} />);
    expect(await screen.findByRole("heading", { name: "Baseline v1" })).toBeInTheDocument();
    expect((await screen.findAllByText("Compare with current baseline")).length).toBeGreaterThan(0);
    expect((await screen.findAllByText("Superseded by baseline v2")).length).toBeGreaterThan(0);

    cleanup();
    renderPage(client, <BaselineComparePage fromId={v1!.id} toId={v2Id!} />);
    expect(await screen.findByRole("heading", { name: "Baseline comparison" })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId("compare-count")).toHaveTextContent("1 fields changed"));
    const changedRow = document.querySelector('tr[data-field="acceptance_criteria"]');
    expect(changedRow).toHaveAttribute("data-changed", "true");
    expect(changedRow).toHaveTextContent("Export completes within 5 minutes");
    expect(changedRow).toHaveTextContent("Export completes within 3 minutes");

    // M8 real History isolation: a second requirement in the same scope emits
    // its own event, but the first requirement's History query uses
    // entity=requirement:<uuid> and must not display it.
    const otherTitle = `T03B Real UI Isolation ${Date.now()}`;
    activeToken = TOKENS.owner;
    const otherCreated = await rawPost(
      "/requirements",
      {
        scope,
        type: "requirement",
        title: otherTitle,
        owner: OWNER_USER_ID,
        priority: "high",
        values: { goal: "Isolated requirement", scope: "Audit log export only" },
        roles: [{ role: "reviewer", users: [REVIEWER1_USER_ID, REVIEWER2_USER_ID] }],
      },
      TOKENS.owner,
    );
    expect(otherCreated.status).toBe(201);
    const otherRequirementId = (otherCreated.body.data as { id: string }).id;
    const otherDraft = (
      await client.createBaseline({
        scope,
        requirement_id: otherRequirementId,
        snapshot: {
          title: otherTitle,
          goal: "Isolated requirement",
          target: "baseline_confirmed",
          scope_boundary: "Audit log export only",
          acceptance_criteria: ["Isolated acceptance criterion"],
          priority: "high",
          constraints: ["No external credentials"],
          roles: [{ role: "reviewer", users: [REVIEWER1_USER_ID, REVIEWER2_USER_ID] }],
          dependency_risks: ["None"],
          expected_at: "2027-01-15",
        },
        target: "baseline_confirmed",
      })
    ).data;
    activeToken = TOKENS.reviewer1;
    const otherRev1 = (await client.getRequirement(otherRequirementId)).data;
    await client.createReview(
      otherRequirementId,
      { result: "passed", opinion: "Isolation reviewer one passed" },
      { ifMatch: otherRev1.rev },
    );
    activeToken = TOKENS.reviewer2;
    const otherRev2 = (await client.getRequirement(otherRequirementId)).data;
    await client.createReview(
      otherRequirementId,
      { result: "passed", opinion: "Isolation reviewer two passed" },
      { ifMatch: otherRev2.rev },
    );
    activeToken = TOKENS.reviewer1;
    const otherConfirmed = await client.confirmBaseline(
      otherDraft.id,
      { type: "file", ref: "real-ui-isolation-proof" },
      { ifMatch: otherDraft.rev },
    );
    expect(otherConfirmed.data.event_id).toBeTruthy();

    activeToken = TOKENS.owner;
    const mainEvents = await client.listEvents({ requirementId, scope });
    expect(mainEvents.items).toHaveLength(2);
    expect(mainEvents.items.map((event) => event.seq)).toEqual([1, 2]);
    expect(mainEvents.items.every((event) => event.type === "demand.baseline.confirmed")).toBe(true);
    expect(mainEvents.items.some((event) => event.event_id === otherConfirmed.data.event_id)).toBe(false);

    cleanup();
    renderWorkbench(client, requirementId);
    await screen.findByRole("heading", { name: title });
    await userEvent.setup().click(screen.getByRole("tab", { name: "History" }));
    await waitFor(() =>
      expect(document.querySelectorAll('[data-event-type="demand.baseline.confirmed"]')).toHaveLength(2),
    );
    const historyText = document.body.textContent ?? "";
    expect(historyText).toContain(mainEvents.items[0]!.event_id);
    expect(historyText).toContain(mainEvents.items[1]!.event_id);
    expect(historyText).not.toContain(otherConfirmed.data.event_id!);
  }, 60_000);
});
