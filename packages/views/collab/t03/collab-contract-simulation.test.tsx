import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { Workspace } from "@multica/core/types";
import { toast } from "sonner";
import {
  CollabClientProvider,
  BaselineComparePage,
  BaselineDetailPage,
  ChangeDetailPage,
  RequirementWorkbenchPage,
} from "./index";
import {
  CollabClient,
  createSimulatedCollabClient,
  type CollabTransport,
  type SimulatorOptions,
} from "@multica/core/collab/t03";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), message: vi.fn() },
}));

const WORKSPACE_ID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const TENANT_ID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";

function workspace(): Workspace {
  return {
    id: WORKSPACE_ID,
    name: "Acme",
    slug: "acme",
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "ACME",
    avatar_url: null,
    tenant_id: TENANT_ID,
    created_at: "2026-12-27T00:00:00Z",
    updated_at: "2026-12-27T00:00:00Z",
  };
}

function createHarness(
  options: SimulatorOptions = {},
  wrapTransport?: (base: CollabTransport) => CollabTransport,
) {
  const simulated = createSimulatedCollabClient({
    workspaceId: WORKSPACE_ID,
    tenantId: TENANT_ID,
    ...options,
  });
  const simulator = simulated.simulator;
  const client = wrapTransport
    ? new CollabClient(wrapTransport(simulator.asTransport()))
    : simulated.client;
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  queryClient.setQueryData(workspaceKeys.list(), [workspace()]);
  const push = vi.fn();
  const replace = vi.fn();
  const navigation: NavigationAdapter = {
    push,
    replace,
    back: vi.fn(),
    pathname: "/acme/collab",
    hash: "",
    searchParams: new URLSearchParams(),
    openInNewTab: vi.fn(),
    getShareableUrl: (path: string) => path,
  };

  function renderUi(ui: React.ReactElement) {
    return renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <NavigationProvider value={navigation}>
          <WorkspaceSlugProvider slug="acme">
            <CollabClientProvider client={client}>{ui}</CollabClientProvider>
          </WorkspaceSlugProvider>
        </NavigationProvider>
      </QueryClientProvider>,
    );
  }

  return { simulator, client, queryClient, push, replace, renderUi };
}

async function fillBaselineFields(dialog: HTMLElement) {
  const scope = within(dialog);
  fireEvent.change(scope.getByLabelText("Goal"), { target: { value: "Provide audited export" } });
  fireEvent.change(scope.getByLabelText("Target state"), { target: { value: "baseline_confirmed" } });
  fireEvent.change(scope.getByLabelText("Scope boundary"), { target: { value: "Audit log export only" } });
  fireEvent.change(scope.getByLabelText("Acceptance criteria"), {
    target: { value: "Export completes within 5 minutes\nAll rows are authorized" },
  });
  fireEvent.change(scope.getByLabelText("Priority"), { target: { value: "high" } });
  fireEvent.change(scope.getByLabelText("Constraints"), { target: { value: "No external credentials" } });
  fireEvent.change(scope.getAllByLabelText("Role")[0]!, {
    target: { value: "owner" },
  });
  fireEvent.change(scope.getByLabelText("Dependencies and risks"), { target: { value: "Audit storage retention" } });
  fireEvent.change(scope.getByLabelText("Expected time"), { target: { value: "2027-01-15" } });
}

describe("collab contract simulation through the UI", () => {
  it("blocks R&D entries without a baseline, keeps demand fields free of architecture fields, and records a review", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    expect(await screen.findByRole("heading", { name: "Add audit export" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Demand collaboration" })).toHaveAttribute(
      "href",
      "/acme/collab/requirements",
    );
    const gate = await screen.findByTestId("baseline-gate");
    expect(gate).toHaveAttribute("data-gate", "blocked");
    const entries = Array.from(gate.querySelectorAll<HTMLElement>("[data-entry]"));
    expect(entries.map((entry) => entry.getAttribute("data-entry"))).toEqual([
      "create_story",
      "create_issue",
      "link_existing",
      "dispatch",
      "sync",
    ]);
    for (const entry of entries) {
      expect(entry).toBeDisabled();
      expect(entry).toHaveAttribute("aria-disabled", "true");
      expect(entry).toHaveAttribute("title", "Confirm a baseline to enable this entry");
    }
    expect(within(gate).getAllByText("Confirm a baseline to enable this entry")).toHaveLength(5);
    expect(screen.getByTestId("current-baseline")).toHaveTextContent("No confirmed baseline yet");

    // P2-DOM-01: the demand domain exposes no architecture, task split, dev or test entries/fields.
    expect(screen.queryByText(/architecture/i)).toBeNull();
    expect(screen.queryByText(/technical solution/i)).toBeNull();
    expect(screen.queryByText(/task split/i)).toBeNull();
    expect(screen.queryByText(/development/i)).toBeNull();
    expect(screen.queryByText(/testing/i)).toBeNull();

    await user.click(screen.getByRole("button", { name: "New review" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Opinion"), "Clarify acceptance criteria");
    await user.click(within(dialog).getByRole("button", { name: "Submit" }));

    await waitFor(() => expect(simulator.reviews).toHaveLength(1));
    expect(simulator.reviews[0]).toMatchObject({
      result: "passed",
      opinion: "Clarify acceptance criteria",
    });
    expect(simulator.events.map((event) => event.type)).toEqual(["demand.review.submitted"]);
    expect(await screen.findByText("Clarify acceptance criteria")).toBeInTheDocument();
    expect(
      await screen.findByText("The review passed. The baseline can now be confirmed."),
    ).toBeInTheDocument();
  });

  it("keeps a draft baseline blocked with no sync event, then opens the gate after human confirmation", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    await user.click(await screen.findByRole("button", { name: "Create baseline" }));
    const createDialog = await screen.findByRole("dialog");
    await fillBaselineFields(createDialog);
    await user.click(within(createDialog).getByRole("button", { name: "Create baseline" }));

    await waitFor(() => expect(simulator.baselines).toHaveLength(1));
    expect(simulator.baselines[0]).toMatchObject({
      no: 0,
      state: "draft",
      target: "baseline_confirmed",
    });
    expect(simulator.baselines[0]?.snapshot.target).toBe("baseline_confirmed");
    expect(simulator.events).toHaveLength(0);
    expect(simulator.syncEvents()).toHaveLength(0);
    expect(screen.getByTestId("baseline-gate")).toHaveAttribute("data-gate", "blocked");

    simulator.seedReview({ requirementId: requirement.id, result: "passed", opinion: "Reviewed" });
    const confirmButton = await screen.findByRole("button", { name: "Confirm baseline" });
    await user.click(confirmButton);
    const confirmDialog = await screen.findByRole("dialog");
    expect(
      within(confirmDialog).getByText("Confirm baseline Add audit export"),
    ).toBeInTheDocument();
    await user.type(within(confirmDialog).getByLabelText("Reference"), "file-ref-1");
    await user.click(within(confirmDialog).getByRole("button", { name: "Confirm baseline" }));

    await waitFor(() => expect(simulator.baselines[0]?.state).toBe("confirmed"));
    expect(simulator.events.map((event) => event.type)).toEqual(["demand.baseline.confirmed"]);
    expect(simulator.syncEvents()).toHaveLength(1);
    await waitFor(() =>
      expect(screen.getByTestId("baseline-gate")).toHaveAttribute("data-gate", "open"),
    );
    expect(screen.getByTestId("baseline-reference")).toHaveTextContent("Reference baseline v1");
    expect(screen.getByTestId("current-baseline")).toHaveTextContent("Baseline v1 is current");
    expect(screen.queryByRole("button", { name: "Confirm baseline" })).toBeNull();
    const openGate = screen.getByTestId("baseline-gate");
    expect(within(openGate).getByRole("button", { name: "Create story" })).toBeEnabled();
    expect(within(openGate).getByRole("button", { name: "Create issue" })).toBeEnabled();
    for (const name of ["Link existing story/issue", "Dispatch", "Sync"]) {
      const button = within(openGate).getByRole("button", { name });
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("aria-disabled", "true");
      expect(button).toHaveAttribute("title", "Available in a later slice");
    }
    expect(within(openGate).getAllByText("Available in a later slice")).toHaveLength(3);

    // Simulator-only History evidence: the in-memory simulator is not real
    // GET /events integration evidence. Real History verification is tracked
    // separately as Unverified-B until the T-13a composition SHA is available.
    await user.click(screen.getByRole("tab", { name: "History" }));
    expect(await screen.findByText("Baseline confirmed")).toBeInTheDocument();
    expect(screen.getByText("Sync event")).toBeInTheDocument();
    const eventRow = document.querySelector('[data-event-type="demand.baseline.confirmed"]');
    expect(eventRow).not.toBeNull();
  });

  it("disables baseline confirmation for non-human roles after detail authorization", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness({
      actor: { type: "agent", id: "agent-1", name: "Agent", permissions: null },
    });
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    simulator.seedBaseline({ requirementId: requirement.id, state: "draft" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    const button = await screen.findByRole("button", { name: "Confirm baseline" });
    await user.click(button);
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Your current role cannot confirm this baseline.");
    expect(within(dialog).getByRole("button", { name: "Confirm baseline" })).toBeDisabled();
  });

  it("reopens a closed requirement through the UI using server allowed transitions and writes a trace event", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Closed demand", state: "closed" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Closed demand" });
    expect(
      await screen.findByText(
        "Reopening is offered through the server's allowed transitions and recorded with a trace.",
      ),
    ).toBeInTheDocument();
    await user.click(await screen.findByRole("button", { name: "Reopen" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(
        "Reopening is offered through the server's allowed transitions and recorded with a trace.",
      ),
    ).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Comment"), "Legal approved");
    await user.click(within(dialog).getByRole("button", { name: "Apply transition" }));

    await waitFor(() => expect(simulator.requirements.get(requirement.id)?.state).toBe("reviewing"));
    const event = simulator.events.at(-1);
    expect(event).toMatchObject({
      type: "demand.requirement.transitioned",
      payload: { from_state: "closed", to_state: "reviewing", reopen: true, reason: "Legal approved" },
    });
    expect(event?.trace_id).toBeTruthy();
  });

  it("creates a change from the UI without touching the baseline, approves it into v2, and compares old and new versions", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi, push } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      snapshot: { goal: "Provide audited export for compliance" },
    });

    const first = renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);
    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Changes" }));
    await user.click(await screen.findByRole("button", { name: "New change request" }));
    const createDialog = await screen.findByRole("dialog");
    await waitFor(() => expect(within(createDialog).getByLabelText("Goal")).toHaveValue("Provide audited export for compliance"));
    fireEvent.change(within(createDialog).getByLabelText("Goal"), {
      target: { value: "New audited goal" },
    });
    fireEvent.change(within(createDialog).getByLabelText("Reason for change"), {
      target: { value: "Tighten goal" },
    });
    fireEvent.change(within(createDialog).getByLabelText("Affected duration"), {
      target: { value: "2 days" },
    });
    await user.click(within(createDialog).getByRole("button", { name: "New change request" }));

    await waitFor(() => expect(simulator.changes).toHaveLength(1));
    const change = simulator.changes[0]!;
    expect(change).toMatchObject({
      from_id: baseline.id,
      state: "draft",
      reason: "Tighten goal",
    });
    expect(change.delta).toEqual({ goal: "New audited goal" });
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.baselines[0]).toMatchObject({ id: baseline.id, no: 1, state: "confirmed" });
    expect(simulator.events).toEqual([]);
    expect(simulator.syncEvents()).toHaveLength(0);
    expect(push).toHaveBeenCalledWith(`/acme/collab/changes/${change.id}`);
    expect(await screen.findByText("Tighten goal")).toBeInTheDocument();
    first.unmount();

    renderUi(<ChangeDetailPage changeId={change.id} />);
    for (const expectedState of ["assessing", "pending_confirm"]) {
      await user.click(await screen.findByRole("button", { name: "Advance status" }));
      const advanceDialog = await screen.findByRole("dialog");
      await user.click(within(advanceDialog).getByRole("button", { name: "Submit" }));
      await waitFor(() => expect(simulator.changes[0]?.state).toBe(expectedState));
    }
    await user.click(await screen.findByRole("button", { name: "Decide" }));
    const decideDialog = await screen.findByRole("dialog");
    await user.type(within(decideDialog).getByLabelText("Reference"), "approval-ref-1");
    await user.click(within(decideDialog).getByRole("button", { name: "Decide" }));

    await waitFor(() => expect(simulator.baselines).toHaveLength(2));
    const generated = simulator.baselines.find((item) => item.no === 2)!;
    expect(generated).toMatchObject({
      state: "confirmed",
      target: "baseline_confirmed",
      source_baseline_id: baseline.id,
      source_change_id: change.id,
    });
    expect(generated.snapshot.goal).toBe("New audited goal");
    expect(simulator.baselines.find((item) => item.id === baseline.id)?.state).toBe("superseded");
    expect(simulator.changes[0]).toMatchObject({
      state: "confirmed",
      to_id: generated.id,
    });
    expect(simulator.events.map((event) => event.type)).toEqual([
      "demand.baseline.confirmed",
      "demand.change.confirmed",
    ]);
    expect(simulator.syncEvents()).toHaveLength(1);
    await waitFor(() =>
      expect(screen.getByTestId("generated-baseline")).toHaveTextContent("v2"),
    );
  });

  it("compares superseded v1 and generated v2 field by field", async () => {
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const v1 = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 1,
      snapshot: { goal: "Original goal", priority: "high" },
    });
    const v2 = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 2,
      snapshot: { goal: "Changed goal", priority: "high" },
    });

    renderUi(<BaselineComparePage fromId={v1.id} toId={v2.id} />);

    expect(await screen.findByTestId("compare-count")).toHaveTextContent("1 fields changed");
    const changedRow = document.querySelector('tr[data-field="goal"]');
    expect(changedRow).not.toBeNull();
    expect(changedRow).toHaveAttribute("data-changed", "true");
    expect(within(changedRow as HTMLElement).getByText("Original goal")).toBeInTheDocument();
    expect(within(changedRow as HTMLElement).getByText("Changed goal")).toBeInTheDocument();
    const unchangedRow = document.querySelector('tr[data-field="priority"]');
    expect(unchangedRow).toHaveAttribute("data-changed", "false");
    expect(within(unchangedRow as HTMLElement).getByText("Unchanged")).toBeInTheDocument();
  });

  it("rejects a change from the UI without changing the baseline or producing a sync event", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
    });
    const change = simulator.seedChange({ fromBaselineId: baseline.id, state: "pending_confirm" });
    renderUi(<ChangeDetailPage changeId={change.id} />);

    await user.click(await screen.findByRole("button", { name: "Decide" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("combobox", { name: "Decision" }));
    await user.click(await screen.findByRole("option", { name: "Reject" }));
    await user.type(within(dialog).getByLabelText("Reference"), "rejection-ref-1");
    await user.click(within(dialog).getByRole("button", { name: "Decide" }));

    await waitFor(() => expect(simulator.changes[0]?.state).toBe("rejected"));
    expect(simulator.changes[0]?.to_id).toBeNull();
    expect(simulator.baselines).toHaveLength(1);
    expect(simulator.baselines[0]).toMatchObject({ id: baseline.id, state: "confirmed", no: 1 });
    expect(simulator.events).toEqual([]);
    expect(simulator.syncEvents()).toHaveLength(0);
    expect(
      await screen.findByText("This change request was rejected and has no effect on the baseline."),
    ).toBeInTheDocument();
  });

  it("offers compare with the current baseline for superseded versions in the list and detail page", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi, push } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const v1 = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 1,
      snapshot: { goal: "Old goal" },
    });
    const v2 = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 2,
      snapshot: { goal: "New goal" },
    });
    const compareHref = `/acme/collab/baselines/compare?from=${v1.id}&to=${v2.id}`;

    const first = renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);
    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    const compare = await screen.findByRole("button", { name: "Compare with current baseline" });
    await user.click(compare);
    expect(push).toHaveBeenCalledWith(compareHref);
    first.unmount();

    renderUi(<BaselineDetailPage baselineId={v1.id} />);
    await screen.findByRole("heading", { name: "Baseline v1" });
    const links = (await screen.findAllByText("Compare with current baseline"))
      .map((element) => element.closest("a"))
      .filter((element): element is HTMLAnchorElement => element !== null);
    expect(links.some((link) => link.getAttribute("href") === compareHref)).toBe(true);
  });

  it("hides direct baseline creation once a confirmed baseline exists and routes to a change request", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi, push } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    simulator.seedBaseline({ requirementId: requirement.id, state: "confirmed", no: 1 });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    expect(await screen.findByRole("button", { name: "Start change request" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Create baseline" })).toBeNull();
    expect(
      screen.getByText(
        "A confirmed baseline already exists. Start a change request instead of creating another baseline directly.",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start change request" }));
    expect(push).toHaveBeenCalledWith(`/acme/collab/changes?requirement_id=${requirement.id}`);
  });

  it("reloads the latest requirement revision after a review conflict and retries with the saved opinion", async () => {
    const user = userEvent.setup();
    vi.mocked(toast.success).mockClear();
    const { simulator, client, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("button", { name: "New review" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Opinion"), "Review after reload");
    await client.transitionRequirement(
      requirement.id,
      { to: "closed" },
      { ifMatch: requirement.rev },
    );
    await user.click(within(dialog).getByRole("button", { name: "Submit" }));
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect(toast.success).toHaveBeenCalledWith(
      "Latest version loaded. Review the updated values and try again.",
    );
    await waitFor(() => expect(screen.queryByRole("button", { name: "Reload" })).toBeNull());
    await user.click(within(dialog).getByRole("button", { name: "Submit" }));
    await waitFor(() => expect(simulator.reviews).toHaveLength(1));
    expect(simulator.reviews[0]).toMatchObject({
      result: "passed",
      opinion: "Review after reload",
    });
  });

  it("reloads the latest requirement revision after a transition conflict and retries", async () => {
    const user = userEvent.setup();
    const { simulator, client, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Concurrent demand", state: "reviewing" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Concurrent demand" });
    await user.click(await screen.findByRole("button", { name: "Suspend" }));
    const dialog = await screen.findByRole("dialog");
    await client.transitionRequirement(
      requirement.id,
      { to: "closed" },
      { ifMatch: requirement.rev },
    );
    await user.click(within(dialog).getByRole("button", { name: "Apply transition" }));
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Reload" })).toBeNull());
    await user.click(within(dialog).getByRole("button", { name: "Apply transition" }));
    await waitFor(() => expect(simulator.requirements.get(requirement.id)?.state).toBe("suspended"));
  });

  it("reloads the latest baseline revision after a confirmation conflict and retries", async () => {
    const user = userEvent.setup();
    vi.mocked(toast.success).mockClear();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const draft = simulator.seedBaseline({ requirementId: requirement.id, state: "draft", no: 0 });
    simulator.seedReview({ requirementId: requirement.id, result: "passed", opinion: "Reviewed" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    await user.click(await screen.findByRole("button", { name: "Confirm baseline" }));
    const dialog = await screen.findByRole("dialog");
    const confirmButton = within(dialog).getByRole("button", { name: "Confirm baseline" });
    await waitFor(() => expect(confirmButton).toBeEnabled());
    await user.type(within(dialog).getByLabelText("Reference"), "file-ref-1");
    draft.rev += 1;
    await user.click(confirmButton);
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect(toast.success).toHaveBeenCalledWith(
      "Latest version loaded. Review the updated values and try again.",
    );
    await waitFor(() => expect(screen.queryByRole("button", { name: "Reload" })).toBeNull());
    await waitFor(() => expect(confirmButton).toBeEnabled());
    await user.click(confirmButton);
    await waitFor(() => expect(simulator.baselines[0]?.state).toBe("confirmed"));
  });

  it("reloads the latest change revision after a decision conflict and retries with the saved proof", async () => {
    const user = userEvent.setup();
    vi.mocked(toast.success).mockClear();
    const { simulator, client, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const baseline = simulator.seedBaseline({ requirementId: requirement.id, state: "confirmed" });
    const change = simulator.seedChange({ fromBaselineId: baseline.id, state: "pending_confirm" });
    renderUi(<ChangeDetailPage changeId={change.id} />);

    await user.click(await screen.findByRole("button", { name: "Decide" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Reference"), "approval-ref-1");
    await client.updateChange(change.id, { reason: "Concurrent edit" }, { ifMatch: change.rev });
    await user.click(within(dialog).getByRole("button", { name: "Decide" }));
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect(toast.success).toHaveBeenCalledWith(
      "Latest version loaded. Review the updated values and try again.",
    );
    await waitFor(() => expect(screen.queryByRole("button", { name: "Reload" })).toBeNull());
    expect(within(dialog).getByLabelText("Reference")).toHaveValue("approval-ref-1");
    await user.click(within(dialog).getByRole("button", { name: "Decide" }));
    await waitFor(() => expect(simulator.changes[0]?.state).toBe("confirmed"));
  });

  it("asks before discarding a dirty baseline form and preserves the draft when kept", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    await user.click(await screen.findByRole("button", { name: "Create baseline" }));
    let dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Goal"), { target: { value: "Unsaved goal" } });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(screen.queryByText("Discard unsaved changes?")).toBeNull();
    expect(within(dialog).getByLabelText("Goal")).toHaveValue("Unsaved goal");

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(await screen.findByRole("button", { name: "Create baseline" }));
    dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Goal")).toHaveValue("");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByText("Discard unsaved changes?")).toBeNull();
  });

  it("asks before discarding dirty create and edit change forms", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      snapshot: { goal: "Original goal" },
    });

    const first = renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);
    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Changes" }));
    await user.click(await screen.findByRole("button", { name: "New change request" }));
    let dialog = await screen.findByRole("dialog");
    await waitFor(() =>
      expect(within(dialog).getByLabelText("Goal")).toHaveValue("Original goal"),
    );
    fireEvent.change(within(dialog).getByLabelText("Goal"), {
      target: { value: "Unsaved change goal" },
    });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(within(dialog).getByLabelText("Goal")).toHaveValue("Unsaved change goal");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    first.unmount();

    const change = simulator.seedChange({
      fromBaselineId: baseline.id,
      state: "pending_confirm",
      reason: "Initial change",
    });
    renderUi(<ChangeDetailPage changeId={change.id} />);
    await user.click(await screen.findByRole("button", { name: "Edit change" }));
    dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Goal"), {
      target: { value: "Edited goal" },
    });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(await screen.findByText("Discard unsaved changes?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(within(dialog).getByLabelText("Goal")).toHaveValue("Edited goal");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await screen.findByText("Discard unsaved changes?");
    await user.click(screen.getByRole("button", { name: "Discard changes" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("uses detail allowed_actions for baseline confirmation instead of list row actions", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness({}, (base) => async (request) => {
      const response = await base(request);
      if (request.method === "GET" && /^\/baselines\/[^/]+$/.test(request.path)) {
        const body = response.body as {
          data?: { allowed_actions?: string[] };
          allowed_actions?: string[];
        };
        return {
          ...response,
          body: {
            ...body,
            allowed_actions: [],
            data: { ...(body.data ?? {}), allowed_actions: [] },
          },
        };
      }
      return response;
    });
    const requirement = simulator.seedRequirement({ title: "Add audit export" });
    simulator.seedBaseline({ requirementId: requirement.id, state: "draft", no: 0 });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    await screen.findByRole("heading", { name: "Add audit export" });
    await user.click(screen.getByRole("tab", { name: "Baselines" }));
    const listConfirm = await screen.findByRole("button", { name: "Confirm baseline" });
    expect(listConfirm).toBeEnabled();
    await user.click(listConfirm);
    const dialog = await screen.findByRole("dialog");
    expect(
      await within(dialog).findByText("Your current role cannot confirm this baseline."),
    ).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Confirm baseline" })).toBeDisabled();
  });

  it("renders rejected state copy and reopen note for reopenable states", async () => {
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Rejected demand", state: "rejected" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);

    expect(await screen.findByRole("heading", { name: "Rejected demand" })).toBeInTheDocument();
    expect(screen.getAllByText("Rejected").length).toBeGreaterThan(0);
    expect(
      await screen.findByText(
        "Reopening is offered through the server's allowed transitions and recorded with a trace.",
      ),
    ).toBeInTheDocument();
    expect((await screen.findAllByRole("button", { name: "Reopen" })).length).toBeGreaterThan(0);
  });

  it("queries requirement history by entity and hides another requirement's events", async () => {
    const paths: string[] = [];
    const { simulator, client, renderUi } = createHarness({}, (base) => async (request) => {
      if (request.method === "GET" && request.path.startsWith("/events")) {
        paths.push(request.path);
      }
      return base(request);
    });
    const first = simulator.seedRequirement({ title: "First demand" });
    const second = simulator.seedRequirement({ title: "Second demand" });
    for (const requirement of [first, second]) {
      simulator.seedReview({ requirementId: requirement.id, result: "passed", opinion: "Reviewed" });
      const draft = simulator.seedBaseline({ requirementId: requirement.id, state: "draft" });
      await client.confirmBaseline(draft.id, { type: "file", ref: "proof" }, { ifMatch: draft.rev });
    }
    const otherEvents = await client.listEvents({ entity: `requirement:${second.id}`, scope: first.scope });
    expect(otherEvents.items).toHaveLength(1);

    renderUi(<RequirementWorkbenchPage requirementId={first.id} />);
    await screen.findByRole("heading", { name: "First demand" });
    await userEvent.setup().click(screen.getByRole("tab", { name: "History" }));
    await waitFor(() =>
      expect(document.querySelectorAll('[data-event-type="demand.baseline.confirmed"]')).toHaveLength(1),
    );
    const bodyText = document.body.textContent ?? "";
    const firstEvent = simulator.events.find((event) => event.refs?.requirement_id === first.id);
    expect(firstEvent?.event_id).toBeTruthy();
    expect(bodyText).toContain(firstEvent!.event_id);
    expect(bodyText).not.toContain(otherEvents.items[0]!.event_id!);
    expect(bodyText).not.toContain(second.id);
    expect(paths.some((path) => path.includes(`entity=requirement%3A${first.id}`))).toBe(true);
    expect(paths.every((path) => !path.includes("requirement_id="))).toBe(true);
  });

  it("shows an unversioned draft title instead of Baseline v0 on the detail page", async () => {
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Draft requirement" });
    const draft = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "draft",
      snapshot: { title: "Draft baseline title" },
    });
    renderUi(<BaselineDetailPage baselineId={draft.id} />);
    expect(await screen.findByRole("heading", { name: "Draft baseline title" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Baseline v0" })).toBeNull();
  });

  it("resolves requirement names on baseline and change read-only links from the visible requirement", async () => {
    const { simulator, renderUi } = createHarness();
    const requirement = simulator.seedRequirement({ title: "Readable demand" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 1,
    });
    const change = simulator.seedChange({ fromBaselineId: baseline.id });
    const baselineView = renderUi(<BaselineDetailPage baselineId={baseline.id} />);
    const baselineLink = await screen.findByRole("link", { name: "Readable demand" });
    expect(baselineLink).toHaveAttribute(
      "href",
      `/acme/collab/requirements/${requirement.id}`,
    );
    expect(screen.queryByRole("link", { name: requirement.id })).toBeNull();
    baselineView.unmount();

    renderUi(<ChangeDetailPage changeId={change.id} />);
    const changeLink = await screen.findByRole("link", { name: "Readable demand" });
    expect(changeLink).toHaveAttribute(
      "href",
      `/acme/collab/requirements/${requirement.id}`,
    );
    expect(screen.queryByRole("link", { name: requirement.id })).toBeNull();
  });

  it("shows unavailable association labels without leaking hidden requirement titles or raw ids", async () => {
    const { simulator, renderUi } = createHarness(
      {
        actor: {
          type: "user",
          id: "scoped-reader",
          name: "Scoped Reader",
          permissions: ["baseline.read", "change.read"],
        },
      },
      (base) => async (request) => {
        const response = await base(request);
        if (request.method === "GET" && request.path.startsWith("/baselines/")) {
          const body = response.body as { data?: Record<string, unknown> };
          if (body.data) {
            const rest = { ...body.data };
            delete rest.requirement_title;
            return { ...response, body: { ...body, data: rest } };
          }
        }
        return response;
      },
    );
    const requirement = simulator.seedRequirement({ title: "Hidden demand" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 1,
    });
    const change = simulator.seedChange({ fromBaselineId: baseline.id });

    const baselineView = renderUi(<BaselineDetailPage baselineId={baseline.id} />);
    const baselineLink = await screen.findByRole("link", { name: "Unavailable" });
    expect(baselineLink).toHaveAttribute(
      "href",
      `/acme/collab/requirements/${requirement.id}`,
    );
    expect(baselineLink).toHaveAttribute("title", requirement.id);
    expect(screen.queryByText("Hidden demand")).toBeNull();
    expect(screen.queryByText(requirement.id)).toBeNull();
    baselineView.unmount();

    renderUi(<ChangeDetailPage changeId={change.id} />);
    expect(await screen.findByText("Unavailable")).toBeVisible();
    const changeLink = screen
      .getAllByRole("link", { name: "Unavailable" })
      .find((link) => link.getAttribute("href")?.includes(requirement.id));
    expect(changeLink).toBeTruthy();
    expect(screen.queryByText("Hidden demand")).toBeNull();
    expect(screen.queryByText(requirement.id)).toBeNull();
  });

  it("shows unavailable when the visible requirement has no title", async () => {
    const { simulator, renderUi } = createHarness({}, (base) => async (request) => {
      const response = await base(request);
      if (request.method === "GET" && request.path.startsWith("/baselines/")) {
        const body = response.body as { data?: Record<string, unknown> };
        if (body.data) {
          const rest = { ...body.data };
          delete rest.requirement_title;
          return { ...response, body: { ...body, data: rest } };
        }
      }
      if (request.method === "GET" && request.path.startsWith("/requirements/")) {
        const body = response.body as { data?: Record<string, unknown> };
        if (body.data) {
          return { ...response, body: { ...body, data: { ...body.data, title: "" } } };
        }
      }
      return response;
    });
    const requirement = simulator.seedRequirement({ title: "Visible demand" });
    const baseline = simulator.seedBaseline({
      requirementId: requirement.id,
      state: "confirmed",
      no: 1,
    });
    renderUi(<BaselineDetailPage baselineId={baseline.id} />);
    const link = await screen.findByRole("link", { name: "Unavailable" });
    expect(link).toHaveAttribute(
      "href",
      `/acme/collab/requirements/${requirement.id}`,
    );
    expect(screen.queryByText(requirement.id)).toBeNull();
  });

  it("requires a comment when the pinned template edge marks comment_required", async () => {
    const user = userEvent.setup();
    const { simulator, renderUi } = createHarness({}, (base) => async (request) => {
      const response = await base(request);
      if (request.method === "GET" && request.path.startsWith("/templates/")) {
        const body = response.body as { data?: { edges?: Array<Record<string, unknown>> } };
        if (body.data?.edges) {
          return {
            ...response,
            body: {
              ...body,
              data: {
                ...body.data,
                edges: body.data.edges.map((edge) => ({ ...edge, comment_required: true })),
              },
            },
          };
        }
      }
      return response;
    });
    const requirement = simulator.seedRequirement({ title: "Closed demand", state: "closed" });
    renderUi(<RequirementWorkbenchPage requirementId={requirement.id} />);
    await screen.findByRole("heading", { name: "Closed demand" });
    await user.click((await screen.findAllByRole("button", { name: "Reopen" }))[0]!);
    const dialog = await screen.findByRole("dialog");
    const submit = within(dialog).getByRole("button", { name: "Apply transition" });
    expect(submit).toBeDisabled();
    expect(within(dialog).getByText("Comment is required for this transition.")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Comment"), "Reopening after review");
    expect(submit).toBeEnabled();
  });
});
