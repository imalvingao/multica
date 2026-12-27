// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { decideHandover, type SubjectRef } from "@multica/core/collab";
import {
  CONTRACT_MOCK_IDS,
  createHandoverContractMock,
  type HandoverContractMock,
} from "@multica/core/collab/testing/contract-mock";

const state = vi.hoisted(() => ({
  actorId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" as string,
  tenantId: "11111111-1111-4111-8111-111111111111",
  workspaceId: "22222222-2222-4222-8222-222222222222",
}));

const NAMES: Record<string, string> = {
  [CONTRACT_MOCK_IDS.actorId]: "Casey Mock",
  [CONTRACT_MOCK_IDS.receiverId]: "Riley Mock",
  [CONTRACT_MOCK_IDS.agentId]: "Ivy Agent",
  [CONTRACT_MOCK_IDS.unknownReceiverId]: "Out Of Scope Mock",
};

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: state.actorId } }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: state.workspaceId,
    slug: "acme",
    name: "Acme",
    tenant_id: state.tenantId,
  }),
  useWorkspacePaths: () => ({
    handovers: () => "/acme/handovers",
    handoverDetail: (id: string) => `/acme/handovers/${id}`,
    inbox: () => "/acme/inbox",
    issues: () => "/acme/issues",
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

vi.mock("@multica/core/tenant/store", () => ({
  useCurrentTenantId: () => state.tenantId,
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => NAMES[id] ?? `Unknown ${id}`,
  }),
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

import { HandoverManagementPage } from "./handover-management-page";
import { HandoverDetailPage } from "./handover-detail-page";
import { SubjectHandoverPanel } from "./subject-handover-panel";
import { HandoverPendingBadge } from "./components/pending-badge";
import { renderWithProviders } from "./testing/harness";

const subjectA: SubjectRef = {
  kind: "requirement",
  id: "44444444-4444-4444-8444-444444444444",
};
const subjectB: SubjectRef = {
  kind: "requirement",
  id: "55555555-5555-4555-8555-555555555555",
};
const subjectC: SubjectRef = {
  kind: "requirement",
  id: "66666666-6666-4666-8666-666666666666",
};

let mock: HandoverContractMock;

function setupMock(
  options?: Parameters<typeof createHandoverContractMock>[0],
): HandoverContractMock {
  mock = createHandoverContractMock({
    actorId: state.actorId,
    tenantId: state.tenantId,
    workspaceId: state.workspaceId,
    ...options,
  });
  const client = new ApiClient("");
  setApiInstance(client);
  vi.stubGlobal("fetch", mock.fetch);
  return mock;
}

async function actAs(actorId: string, run: () => Promise<unknown>) {
  const previous = state.actorId;
  state.actorId = actorId;
  mock.setActor(actorId);
  try {
    return await run();
  } finally {
    state.actorId = previous;
    mock.setActor(previous);
  }
}

beforeEach(() => {
  state.actorId = CONTRACT_MOCK_IDS.actorId;
  state.tenantId = CONTRACT_MOCK_IDS.tenantId;
  state.workspaceId = CONTRACT_MOCK_IDS.workspaceId;
  setupMock();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("handover management list (T-10b contract simulation)", () => {
  it("lists pending-for-me and initiated-by-me handovers with counts and row actions", async () => {
    const user = userEvent.setup();
    const forMe = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [
        { kind: "user", id: CONTRACT_MOCK_IDS.actorId },
        { kind: "user", id: CONTRACT_MOCK_IDS.receiverId },
      ],
    });
    const mine = mock.seedHandover({
      subject: subjectB,
      to_state: "done",
      actor_id: CONTRACT_MOCK_IDS.actorId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
    });
    renderWithProviders(<HandoverManagementPage />);

    const pendingTab = await screen.findByRole("tab", { name: /Pending for me/ });
    await waitFor(() => expect(pendingTab).toHaveTextContent("1"));
    expect(screen.getByRole("tab", { name: /Initiated by me/ })).toHaveTextContent("1");

    const rows = await screen.findAllByRole("listitem").then((items) =>
      items.filter((item) => item.getAttribute("data-slot") === "handover-row"),
    );
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveAttribute("data-handover-id", forMe.id);
    expect(within(rows[0]!).getByRole("link")).toHaveAttribute(
      "href",
      `/acme/handovers/${forMe.id}`,
    );
    expect(within(rows[0]!).getByRole("button", { name: "Accept" })).toBeInTheDocument();
    expect(within(rows[0]!).getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(within(rows[0]!).queryByRole("button", { name: "Revoke" })).toBeNull();

    await user.click(screen.getByRole("tab", { name: /Initiated by me/ }));
    await waitFor(() => {
      const initiatedRows = screen
        .getAllByRole("listitem")
        .filter((item) => item.getAttribute("data-slot") === "handover-row");
      expect(initiatedRows).toHaveLength(1);
      expect(initiatedRows[0]).toHaveAttribute("data-handover-id", mine.id);
      expect(within(initiatedRows[0]!).getByRole("button", { name: "Remind" })).toBeInTheDocument();
      expect(within(initiatedRows[0]!).getByRole("button", { name: "Revoke" })).toBeInTheDocument();
    });

    const listRequest = mock.requests[0]!;
    expect(listRequest.method).toBe("GET");
    expect(listRequest.query.scope_kind).toBe("workspace");
    expect(listRequest.query.workspace_id).toBe(state.workspaceId);
    expect(listRequest.query.tenant_id).toBe(state.tenantId);
  });

  it("filters by status, searches, sorts and resets filters", async () => {
    const user = userEvent.setup();
    mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
      comment: "alpha note",
      created_at: "2026-01-01T00:00:00.000Z",
    });
    mock.seedHandover({
      subject: subjectB,
      to_state: "done",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
      comment: "beta note",
      created_at: "2026-02-01T00:00:00.000Z",
    });
    renderWithProviders(<HandoverManagementPage />);

    const rows = () =>
      Array.from(document.querySelectorAll('[data-slot="handover-row"]')).map((el) =>
        el.getAttribute("data-handover-id"),
      );
    await waitFor(() => expect(rows()).toHaveLength(2));

    const statusFilter = screen.getByLabelText("Status");
    fireEvent.change(statusFilter, { target: { value: "accepted" } });
    await screen.findByText("No handovers match your filters");
    expect(rows()).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    await waitFor(() => expect(rows()).toHaveLength(2));

    const sort = screen.getByLabelText("Sort");
    fireEvent.change(sort, { target: { value: "oldest" } });
    await waitFor(() => {
      expect(rows()).toHaveLength(2);
      expect(within(document.querySelector(`[data-handover-id="${rows()[0]}"]`)!).getByText(/Requirement|requirement/)).toBeInTheDocument();
    });

    await user.click(screen.getByRole("button", { name: "Search handovers" }));
    const search = await screen.findByRole("textbox", { name: "Search handovers" });
    await user.type(search, "beta");
    await waitFor(() => {
      expect(rows()).toHaveLength(1);
      const row = document.querySelector(`[data-handover-id="${rows()[0]}"]`)!;
      expect(row.textContent).toContain("requirement");
      expect(row.textContent).toContain(subjectB.id.slice(0, 8));
    });
  });

  it("shows empty, error-with-retry and forbidden states", async () => {
    const user = userEvent.setup();
    const { unmount } = renderWithProviders(<HandoverManagementPage />);
    expect(await screen.findByText("Nothing is waiting for you")).toBeInTheDocument();
    unmount();

    setupMock();
    mock.failNext({ status: 503, code: "SYNC_UNAVAILABLE", message: "unavailable" });
    const second = renderWithProviders(<HandoverManagementPage />);
    expect(await screen.findByText("Couldn't load handovers")).toBeInTheDocument();
    expect(screen.getByText("The collaboration service is unavailable. Try again shortly.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Nothing is waiting for you")).toBeInTheDocument();
    second.unmount();

    setupMock({ permissions: { read: false } });
    renderWithProviders(<HandoverManagementPage />);
    expect(await screen.findByText("You don't have access to handovers")).toBeInTheDocument();
  });

  it("accepts a handover from the list, shows partial status and records audit/notification", async () => {
    const user = userEvent.setup();
    const handover = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.actorId,
      receivers: [
        { kind: "user", id: CONTRACT_MOCK_IDS.actorId },
        { kind: "user", id: CONTRACT_MOCK_IDS.receiverId },
      ],
    });
    renderWithProviders(<HandoverManagementPage />);
    await screen.findByRole("tab", { name: /Pending for me/ });
    const accept = await screen.findByRole("button", { name: "Accept" });
    await user.click(accept);

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Accept handover")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));

    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.status).toBe("partially_accepted");
    });
    await user.click(screen.getByRole("tab", { name: /Initiated by me/ }));
    await waitFor(() => {
      const row = document.querySelector(`[data-handover-id="${handover.id}"]`);
      expect(row).not.toBeNull();
      expect(row!.getAttribute("data-status")).toBe("partially_accepted");
      expect(within(row as HTMLElement).getByText("Partially accepted")).toBeInTheDocument();
    });

    const decideRequest = mock.requests.find((r) => r.method === "POST" && r.path.endsWith("/decide"));
    expect(decideRequest?.headers["if-match"]).toBe("1");
    expect(decideRequest?.headers["idempotency-key"]).toBeTruthy();
    expect(mock.events.map((e) => e.type)).toContain("handover.partially_accepted");
    expect(mock.notifications.some((n) => n.type === "handover.partially_accepted" && n.recipient_id === CONTRACT_MOCK_IDS.actorId)).toBe(true);
  });
});

describe("handover detail page (T-10b contract simulation)", () => {
  it("renders in-flight details and requires a reason for reject, then records the rejection", async () => {
    const user = userEvent.setup();
    const handover = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
      comment: "needs review",
    });
    renderWithProviders(<HandoverDetailPage handoverId={handover.id} />, {
      pathname: `/acme/handovers/${handover.id}`,
    });

    expect(await screen.findByText("Handover in progress")).toBeInTheDocument();
    expect(screen.getAllByText("needs review").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Riley Mock").length).toBeGreaterThan(0);
    const details = await screen.findByRole("heading", { name: "Receivers", level: 2 });
    expect(details).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /Overview/, level: 2 })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Accept" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Reject" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Confirm reject" }));
    expect(await within(dialog).findByText("A reason is required")).toBeInTheDocument();
    expect(mock.getHandoverRecord(handover.id)?.status).toBe("pending");

    await user.type(within(dialog).getByLabelText("Reason"), "Scope changed");
    await user.click(within(dialog).getByRole("button", { name: "Confirm reject" }));
    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.status).toBe("rejected");
    });
    expect(await screen.findByText("Handover rejected")).toBeInTheDocument();
    expect(screen.getAllByText("Scope changed").length).toBeGreaterThan(0);
    expect(screen.getByRole("note")).toHaveTextContent("No actions are available");
    expect(mock.events.map((e) => e.type)).toContain("handover.rejected");
  });

  it("fully accepts when the last receiver accepts, applies the target state and closes actions", async () => {
    const user = userEvent.setup();
    const handover = mock.seedHandover({
      subject: subjectB,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
    });
    renderWithProviders(<HandoverDetailPage handoverId={handover.id} />);
    await screen.findByText("Handover in progress");
    await user.click(screen.getByRole("button", { name: "Accept" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));

    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.status).toBe("accepted");
      expect(mock.getSubjectState(subjectB)).toBe("in_review");
    });
    expect(await screen.findByText("Handover accepted")).toBeInTheDocument();
    expect(screen.getByText("Every receiver accepted, so the target state is now in effect. This handover is closed.")).toBeInTheDocument();
    expect(screen.getByRole("note")).toHaveTextContent("No actions are available");
    expect(mock.notifications.some((n) => n.type === "handover.accepted" && n.recipient_id === CONTRACT_MOCK_IDS.receiverId)).toBe(true);
  });

  it("lets the initiator remind and revoke with a reason, keeping reminders on record", async () => {
    const user = userEvent.setup();
    const handover = mock.seedHandover({
      subject: subjectC,
      to_state: "done",
      actor_id: CONTRACT_MOCK_IDS.actorId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
    });
    renderWithProviders(<HandoverDetailPage handoverId={handover.id} />);
    await screen.findByText("Handover in progress");
    expect(screen.queryByRole("button", { name: "Accept" })).toBeNull();
    expect(screen.getByRole("button", { name: "Remind" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remind" }));
    let dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Reminder message (optional)"), "Please review today");
    await user.click(within(dialog).getByRole("button", { name: "Send reminder" }));
    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.reminds).toHaveLength(1);
    });
    const remindSummary = await screen.findByText("Reminders sent: 1");
    expect(remindSummary).toBeInTheDocument();
    expect(mock.getHandoverRecord(handover.id)?.reminds?.[0]?.note).toBe("Please review today");
    expect(mock.getHandoverRecord(handover.id)?.status).toBe("pending");

    await user.click(screen.getByRole("button", { name: "Revoke" }));
    dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Reason"), "Superseded");
    await user.click(within(dialog).getByRole("button", { name: "Confirm revoke" }));
    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.status).toBe("revoked");
    });
    expect(await screen.findByText("Handover revoked")).toBeInTheDocument();
    expect(screen.getAllByText("Superseded").length).toBeGreaterThan(0);
    expect(mock.notifications.some((n) => n.type === "handover.revoked" && n.recipient_id === CONTRACT_MOCK_IDS.receiverId)).toBe(true);
  });

  it("prompts a refresh on REV_CONFLICT and retries against the latest revision", async () => {
    const user = userEvent.setup();
    const handover = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
    });
    renderWithProviders(<HandoverDetailPage handoverId={handover.id} />);
    await screen.findByText("Handover in progress");
    mock.failNext({ status: 409, code: "REV_CONFLICT", message: "revision mismatch" });

    await user.click(screen.getByRole("button", { name: "Accept" }));
    let dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));
    expect(await within(dialog).findByText("This handover was updated elsewhere")).toBeInTheDocument();
    expect(mock.getHandoverRecord(handover.id)?.status).toBe("pending");

    await user.click(within(dialog).getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(screen.getByRole("button", { name: "Accept" }));
    dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Confirm accept" }));
    await waitFor(() => {
      expect(mock.getHandoverRecord(handover.id)?.status).toBe("accepted");
    });
  });

  it("handles not-found, forbidden, load errors and the contract-only read model", async () => {
    const user = userEvent.setup();
    const missingId = "99999999-9999-4999-8999-999999999999";
    const { unmount } = renderWithProviders(<HandoverDetailPage handoverId={missingId} />);
    expect(await screen.findByText("Handover not found")).toBeInTheDocument();
    unmount();

    setupMock({ permissions: { read: false } });
    renderWithProviders(<HandoverDetailPage handoverId={missingId} />);
    expect(await screen.findByText("You don't have access to this handover")).toBeInTheDocument();
    unmount();

    setupMock();
    const handover = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
    });
    mock.failNext({ status: 503, code: "SYNC_UNAVAILABLE", message: "down" });
    const third = renderWithProviders(<HandoverDetailPage handoverId={handover.id} />);
    expect(await screen.findByText("Couldn't load this handover")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Handover in progress")).toBeInTheDocument();
    third.unmount();

    setupMock({ readModel: "contract-only" });
    const minimal = mock.seedHandover({
      subject: subjectA,
      to_state: "in_review",
      actor_id: CONTRACT_MOCK_IDS.receiverId,
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
    });
    renderWithProviders(<HandoverDetailPage handoverId={minimal.id} />);
    expect(await screen.findByText("Handover in progress")).toBeInTheDocument();
    expect(screen.getByText("Subject details are not included in this response.")).toBeInTheDocument();
    expect(screen.getAllByText("Casey Mock").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Accept" })).toBeInTheDocument();
  });
});

describe("subject handover panel (T-10b contract simulation)", () => {
  it("reads template config, creates a handover and locks workflow entries while in flight", async () => {
    const user = userEvent.setup();
    const onChangeState = vi.fn();
    const onEditBaseline = vi.fn();
    const onDeleteReceivers = vi.fn();
    renderWithProviders(
      <SubjectHandoverPanel
        subject={subjectA}
        currentState="draft"
        onChangeState={onChangeState}
        onEditBaseline={onEditBaseline}
        onDeleteReceivers={onDeleteReceivers}
      />,
    );

    expect(await screen.findByText("Handover required")).toBeInTheDocument();
    expect(
      screen.getByText("The template requires a handover before this business object can move to: in_progress, in_review, done."),
    ).toBeInTheDocument();

    const changeState = screen.getByRole("button", { name: "Change state" });
    expect(changeState).toBeEnabled();
    await user.click(changeState);
    expect(onChangeState).toHaveBeenCalledTimes(1);

    const start = screen.getByRole("button", { name: "Start handover" });
    expect(start).toBeEnabled();
    await user.click(start);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("in_progress");

    const checkboxes = within(dialog).getAllByRole("checkbox");
    expect(checkboxes.length).toBeGreaterThanOrEqual(2);
    await user.click(within(dialog).getByRole("checkbox", { name: /Riley Mock/ }));
    await user.type(within(dialog).getByLabelText("Comment (optional)"), "handing off");
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));

    await waitFor(() => {
      expect(mock.listHandoverRecords()).toHaveLength(1);
    });
    const record = mock.listHandoverRecords()[0]!;
    expect(record.subject).toEqual(subjectA);
    expect(record.to_state).toBe("in_progress");
    expect(record.receivers).toEqual([{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }]);
    expect(record.comment).toBe("handing off");

    const createRequest = mock.requests.find((r) => r.method === "POST" && r.path === "/api/collab/v1/handovers");
    expect(createRequest?.headers["idempotency-key"]).toBeTruthy();
    expect(createRequest?.body).toMatchObject({
      subject: subjectA,
      to_state: "in_progress",
      receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId }],
      comment: "handing off",
      scope: { kind: "workspace", tenant_id: state.tenantId, workspace_id: state.workspaceId },
    });

    expect(await screen.findByText("Handover in progress")).toBeInTheDocument();
    for (const [name, entry] of [
      ["Change state", "change_state"],
      ["Edit baseline", "baseline"],
      ["Delete receivers", "receivers"],
    ] as const) {
      const button = screen.getByRole("button", { name });
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("data-entry", entry);
      expect(button).toHaveAttribute("data-locked", "true");
    }
    expect(screen.getByText("Change state is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByText("Baseline editing is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByText("Deleting receivers is locked while a handover is in flight.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start handover" })).toBeDisabled();
    const openLinks = screen.getAllByRole("link", { name: "Open handover" });
    expect(openLinks.some((link) => link.getAttribute("href") === `/acme/handovers/${record.id}`)).toBe(true);
  });

  it("limits receiver candidates to the configured scope and surfaces server-side scope rejection", async () => {
    const user = userEvent.setup();
    setupMock({
      templateConfig: {
        require_handover: true,
        to_states: ["in_review"],
        receiver_scope: {
          allowed_kinds: ["user"],
          users: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId, name: "Casey Mock" }],
        },
      },
    });
    renderWithProviders(<SubjectHandoverPanel subject={subjectA} />);
    await screen.findByText("Handover required");
    await user.click(screen.getByRole("button", { name: "Start handover" }));
    const dialog = await screen.findByRole("dialog");
    const checkboxes = within(dialog).getAllByRole("checkbox");
    expect(checkboxes).toHaveLength(1);
    expect(within(dialog).getByRole("checkbox", { name: /Casey Mock/ })).toBeInTheDocument();
    expect(within(dialog).queryByRole("checkbox", { name: "Riley Mock" })).toBeNull();
    expect(within(dialog).queryByText("Agents")).toBeNull();

    // The server template becomes stricter after the dialog loaded: the
    // client-side scope list is stale, and the server must reject the receiver.
    mock.setTemplateConfig({
      require_handover: true,
      to_states: ["in_review"],
      receiver_scope: {
        allowed_kinds: ["user"],
        users: [{ kind: "user", id: CONTRACT_MOCK_IDS.receiverId, name: "Riley Mock" }],
      },
    });
    await user.click(within(dialog).getByRole("checkbox", { name: /Casey Mock/ }));
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));
    expect(
      await within(dialog).findByText("One or more receivers are outside the allowed scope."),
    ).toBeInTheDocument();
    expect(mock.listHandoverRecords()).toHaveLength(0);
  });

  it("shows a server HANDOVER_LOCKED race and refreshes to the in-flight handover", async () => {
    const user = userEvent.setup();
    renderWithProviders(<SubjectHandoverPanel subject={subjectA} />);
    await screen.findByText("Handover required");
    await user.click(screen.getByRole("button", { name: "Start handover" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("checkbox", { name: /Riley Mock/ }));

    // Another actor starts a handover for the same subject before this submit.
    await actAs(CONTRACT_MOCK_IDS.receiverId, async () => {
      mock.seedHandover({
        subject: subjectA,
        to_state: "in_progress",
        actor_id: CONTRACT_MOCK_IDS.receiverId,
        receivers: [{ kind: "user", id: CONTRACT_MOCK_IDS.actorId }],
      });
    });
    mock.setActor(state.actorId);

    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));
    expect(
      await within(dialog).findByText("A handover is already in progress, or this handover is already closed."),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(screen.getByText("Handover in progress")).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "Change state" })).toBeDisabled();
  });

  it("allows a new handover after a rejection (RV-08) and falls back when config is absent", async () => {
    const user = userEvent.setup();
    const firstView = renderWithProviders(<SubjectHandoverPanel subject={subjectA} />);
    await screen.findByText("Handover required");
    await user.click(screen.getByRole("button", { name: "Start handover" }));
    let dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("checkbox", { name: /Riley Mock/ }));
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));
    await waitFor(() => expect(mock.listHandoverRecords()).toHaveLength(1));
    const first = mock.listHandoverRecords()[0]!;
    expect(screen.getByRole("button", { name: "Change state" })).toBeDisabled();

    await actAs(CONTRACT_MOCK_IDS.receiverId, async () => {
      await decideHandover({
        id: first.id,
        rev: first.rev,
        action: "reject",
        reason: "not yet",
        idempotencyKey: "reject-external",
      });
    });
    mock.setActor(state.actorId);

    // Remount with a fresh query client to read the rejected state.
    firstView.unmount();
    const secondView = renderWithProviders(<SubjectHandoverPanel subject={subjectA} />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Change state" })).toBeEnabled();
    });
    expect(screen.getByRole("button", { name: "Start handover" })).toBeEnabled();
    expect(screen.getAllByText("Rejected").length).toBeGreaterThan(0);
    expect(screen.queryByText("Handover in progress")).toBeNull();
    secondView.unmount();

    // Unconfigured template: explicit fallback and manual target-state entry.
    setupMock({ templateConfig: null });
    renderWithProviders(<SubjectHandoverPanel subject={subjectB} />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Start handover" })).toBeEnabled();
    });
    await user.click(screen.getByRole("button", { name: "Start handover" }));
    dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("No handover configuration was found in the template response; default target-state entry is shown."),
    ).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("");
    expect(
      within(dialog).getByText("No receivers are available in the configured scope."),
    ).toBeInTheDocument();
    expect(within(dialog).queryAllByRole("checkbox")).toHaveLength(0);
    await user.type(within(dialog).getByLabelText("Target state"), "in_review");
    await user.click(within(dialog).getByRole("button", { name: "Create handover" }));
    expect(await within(dialog).findByText("Choose at least one receiver.")).toBeInTheDocument();
    expect(mock.listHandoverRecords()).toHaveLength(0);
  });
});

describe("handover pending badge", () => {
  it("shows a localized count and clamps overflow at 99+", () => {
    const { unmount } = renderWithProviders(<HandoverPendingBadge count={3} />);
    expect(screen.getByRole("status", { name: "3 handovers awaiting your decision" })).toHaveTextContent("3");
    unmount();
    renderWithProviders(<HandoverPendingBadge count={120} />);
    expect(screen.getByRole("status", { name: "120 handovers awaiting your decision" })).toHaveTextContent("99+");
  });

  it("renders nothing when the count is zero", () => {
    renderWithProviders(<HandoverPendingBadge count={0} />);
    expect(screen.queryByRole("status")).toBeNull();
  });
});
