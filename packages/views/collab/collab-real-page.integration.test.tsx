import { describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { Workspace } from "@multica/core/types";
import { CollabClient, type CollabRequest, type CollabTransport } from "@multica/core/collab";
import { CollabClientProvider, RequirementWorkbenchPage } from "./index";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";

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

function renderWorkbench(client: CollabClient, requirementId: string) {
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
          <CollabClientProvider client={client}>
            <RequirementWorkbenchPage requirementId={requirementId} />
          </CollabClientProvider>
        </WorkspaceSlugProvider>
      </NavigationProvider>
    </QueryClientProvider>,
  );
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
    // GET /events is catalogued in the contract but not mounted by the T-03a
    // server yet; DB event/outbox verification lives in the real API test.
  }, 60_000);
});
