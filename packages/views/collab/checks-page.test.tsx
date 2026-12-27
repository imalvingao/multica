import type { ComponentProps } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  emptyTemplateConfig,
  makeCollabScope,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type GateActor,
  type GateRoleState,
  type GateVote,
} from "@multica/core/collab";
import {
  createMockCollabGateApi,
  mockGateRecord,
  type MockCollabGateApi,
} from "@multica/core/collab/gates-mock";
import { mockTemplateRecord } from "@multica/core/collab/mock";
import { renderWithI18n } from "../test/i18n";

const QA_USER_ID = "00000000-0000-4000-8000-000000000001";
const OTHER_USER_ID = "00000000-0000-4000-8000-000000000002";
const AGENT_ID = "00000000-0000-4000-8000-000000000777";
const SCOPE = makeCollabScope("workspace", "t1", "ws1");

const mockHolder = vi.hoisted(() => ({
  current: null as MockCollabGateApi | null,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (
    selector?: (value: { user: { id: string }; isLoading: boolean }) => unknown,
  ) => {
    const auth = { user: { id: "00000000-0000-4000-8000-000000000001" }, isLoading: false };
    return selector ? selector(auth) : auth;
  },
}));

vi.mock("@multica/core/collab/gates-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/gates-api")>();
  const current = () => {
    if (!mockHolder.current) throw new Error("mock gate API not initialized");
    return mockHolder.current;
  };
  return {
    ...actual,
    collabGateApi: {
      listGates:
        (
          params: Parameters<typeof actual.collabGateApi.listGates>[0],
          signal?: AbortSignal,
        ) => current().listGates(params, signal),
      getGate: (id: string) => current().getGate(id),
      submitGate: (input: CollabGateSubmitInput, options?: Parameters<typeof actual.collabGateApi.submitGate>[1]) =>
        current().submitGate(input, options),
      voteGate: (id: string, input: CollabGateVoteInput, options: Parameters<typeof actual.collabGateApi.voteGate>[2]) =>
        current().voteGate(id, input, options),
    },
  };
});

import { CollabChecksPage } from "./checks-page";

function role(
  name: string,
  users: string[],
  overrides: Partial<GateRoleState> = {},
): GateRoleState {
  return {
    role: name,
    users,
    candidates: [],
    source: "project",
    mode: "all",
    exempt: false,
    blocked_reason: null,
    votes: [],
    ...overrides,
  };
}

function vote(overrides: Partial<GateVote> = {}): GateVote {
  return {
    actor_id: QA_USER_ID,
    actor_kind: "user",
    actor_name: "QA User",
    role: "tech_manager",
    result: "pass",
    reason: "",
    return_to: "",
    round: 1,
    voted_at: "2026-01-01T00:00:00.000Z",
    ...overrides,
  };
}

function makeMock(options?: Parameters<typeof createMockCollabGateApi>[0]) {
  const actor: GateActor = { kind: "user", id: QA_USER_ID, name: "QA User" };
  mockHolder.current = createMockCollabGateApi({ actor, ...options });
  return mockHolder.current;
}

function renderPage(
  props: Partial<ComponentProps<typeof CollabChecksPage>> = {},
  locale: "en" | "zh-Hans" = "en",
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabChecksPage tenantId="t1" workspaceId="ws1" userId={QA_USER_ID} {...props} />
    </QueryClientProvider>,
    { locale },
  );
}

async function selectOption(
  user: ReturnType<typeof userEvent.setup>,
  comboboxName: string,
  optionName: string,
) {
  await user.click(screen.getByRole("combobox", { name: comboboxName }));
  await user.click(await screen.findByRole("option", { name: optionName }));
}

beforeEach(() => {
  vi.clearAllMocks();
  mockHolder.current = null;
});

afterEach(() => {
  cleanup();
  mockHolder.current = null;
});

describe("CollabChecksPage pending workbench and list views", () => {
  it("shows only records awaiting the current user, supports all/status views, and renders badges", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-mine", {
        scope: SCOPE,
        subject: { kind: "requirement", id: "req-mine" },
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [QA_USER_ID])],
      }),
      mockGateRecord("id-other", {
        scope: SCOPE,
        subject: { kind: "requirement", id: "req-other" },
        stage: "design_review",
        stageName: "Design review",
        roles: [role("tech_manager", [OTHER_USER_ID])],
      }),
      mockGateRecord("id-passed", {
        scope: SCOPE,
        subject: { kind: "requirement", id: "req-passed" },
        stage: "baseline",
        stageName: "Baseline check",
        result: "passed",
        roles: [role("tech_manager", [QA_USER_ID])],
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    expect(screen.queryByText("Design review")).toBeNull();
    expect(screen.queryByText("Baseline check")).toBeNull();
    expect(screen.getByText("Agent submitted")).toBeInTheDocument();
    expect(screen.getByText("Dev Agent")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Pass" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Return" })).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "All records" }));
    expect(await screen.findByText("Design review")).toBeInTheDocument();
    expect(screen.getByText("Baseline check")).toBeInTheDocument();

    await selectOption(user, "Status", "Passed");
    await waitFor(() =>
      expect(
        mock.calls.some(
          (call) => call.method === "listGates" && call.params?.status === "passed",
        ),
      ).toBe(true),
    );
    await waitFor(() => expect(screen.queryByText("Design review")).toBeNull());
    expect(screen.getByText("Baseline check")).toBeInTheDocument();
  });

  it("shows empty states for pending and all views", async () => {
    const user = userEvent.setup();
    makeMock();
    renderPage();
    expect(await screen.findByText("No stage checks await you")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "All records" }));
    expect(await screen.findByText("No stage check records")).toBeInTheDocument();
  });
});

describe("CollabChecksPage identity, evidence and role alerts", () => {
  it("blocks voting for an agent identity and shows agent, evidence and submission alerts", async () => {
    const user = userEvent.setup();
    const mock = makeMock({
      actor: { kind: "agent", id: AGENT_ID, name: "Dev Agent" },
    });
    mock.seed([
      mockGateRecord("id-agent", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [AGENT_ID])],
        submittedBy: { kind: "agent", id: AGENT_ID, name: "Dev Agent" },
        snapshot: { evidence_required: true, return_to: "previous" },
      }),
    ]);
    renderPage({ actorKind: "agent", userId: AGENT_ID });

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pass" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Return" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "View" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(
        "Signed in as an agent: you can submit deliverables and evidence, but a person must confirm the stage check.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "Submitted by an agent. An agent cannot confirm a human stage check.",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "Evidence is required for this gate. Return the submission with a comment or resubmit with evidence attached.",
      ),
    ).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Pass" })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Return" })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Reject" })).toBeNull();
  });

  it("shows exempt, blocked role and not-resolver alerts in the detail dialog", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-exempt", {
        scope: SCOPE,
        stage: "exempt_stage",
        stageName: "Exempt stage",
        result: "exempt",
        roles: [
          role("tech_manager", [], {
            source: "exempt",
            exempt: true,
            blocked_reason: null,
          }),
        ],
      }),
      mockGateRecord("id-blocked", {
        scope: SCOPE,
        stage: "legal_stage",
        stageName: "Blocked stage",
        roles: [role("legal_review", [], { source: "none", blocked_reason: "ROLE_UNMAPPED" })],
      }),
      mockGateRecord("id-other", {
        scope: SCOPE,
        stage: "design_review",
        stageName: "Other stage",
        roles: [role("tech_manager", [OTHER_USER_ID])],
      }),
    ]);
    renderPage();

    expect(await screen.findByText("No stage checks await you")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "All records" }));
    expect(await screen.findByText("Exempt stage")).toBeInTheDocument();
    expect(screen.getByText("Blocked stage")).toBeInTheDocument();
    expect(screen.getByText("Other stage")).toBeInTheDocument();
    expect(screen.getAllByText("Exempt").length).toBeGreaterThan(0);
    expect(screen.getByText("Role blocked")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pass" })).toBeNull();

    const openRow = async (rowText: string) => {
      const row = screen.getByText(rowText).closest("tr")!;
      await user.click(within(row).getByRole("button", { name: "View" }));
      return screen.findByRole("dialog");
    };
    const closeDialog = async (target: HTMLElement) => {
      const buttons = within(target).getAllByRole("button", { name: "Close" });
      await user.click(buttons[buttons.length - 1]!);
    };

    let dialog = await openRow("Exempt stage");
    expect(within(dialog).getByText("Exempt from stage check")).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "This gate passed automatically. Basis: Exempt. The configuration basis and event are kept on the record.",
      ),
    ).toBeInTheDocument();
    await closeDialog(dialog);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    dialog = await openRow("Blocked stage");
    expect(within(dialog).getByText("Role legal_review cannot be resolved")).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "No eligible checker is mapped to role legal_review; the check cannot continue until a mapping exists.",
      ),
    ).toBeInTheDocument();
    await closeDialog(dialog);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    dialog = await openRow("Other stage");
    expect(
      within(dialog).getByText("You are not mapped to any check role for this stage."),
    ).toBeInTheDocument();
    await closeDialog(dialog);
  });

  it("shows separation-of-duties restrictions and allows an explicit disabled SOD check", async () => {
    const user = userEvent.setup();
    let mock = makeMock();
    mock.seed([
      mockGateRecord("id-sod", {
        scope: SCOPE,
        stage: "sod_stage",
        stageName: "SOD stage",
        roles: [role("tech_manager", [QA_USER_ID, OTHER_USER_ID])],
        submittedBy: { kind: "user", id: QA_USER_ID, name: "QA User" },
        snapshot: { separation_of_duties: true },
      }),
    ]);
    const view = renderPage();

    expect(await screen.findByText("SOD stage")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pass" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "View" }));
    let dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(
        "Separation of duties prevents QA User, who submitted this stage, from checking it.",
      ),
    ).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Pass" })).toBeNull();
    view.unmount();
    cleanup();

    mock = makeMock();
    mock.seed([
      mockGateRecord("id-sod-off", {
        scope: SCOPE,
        stage: "sod_off_stage",
        stageName: "SOD off stage",
        roles: [role("tech_manager", [QA_USER_ID])],
        submittedBy: { kind: "user", id: QA_USER_ID, name: "QA User" },
        snapshot: { separation_of_duties: false },
      }),
    ]);
    renderPage();

    expect(await screen.findByText("SOD off stage")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Pass" }));
    dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Pass stage check")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "voteGate")).toBe(true),
    );
    const saved = mock.records.find((record) => record.id === "id-sod-off")!;
    expect(saved.result).toBe("passed");
    expect(saved.decided_by).toBe(QA_USER_ID);
    expect(saved.roles[0]!.votes).toHaveLength(1);
    await waitFor(() =>
      expect(
        screen.getByText(
          "Separation of duties is disabled for this gate. The person who submitted this stage may also check it; the actual checker is recorded.",
        ),
      ).toBeInTheDocument(),
    );
  });
});

describe("CollabChecksPage vote actions", () => {
  it("requires evidence for pass when the gate requires it and records the pass proof", async () => {
    const user = userEvent.setup();
    const mock = makeMock({ nextStage: "development" });
    mock.seed([
      mockGateRecord("id-evidence", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [QA_USER_ID])],
        snapshot: { evidence_required: true },
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Pass" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(
        "Evidence is required for this gate. Return the submission with a comment or resubmit with evidence attached.",
      ),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(dialog).findByText(
        "Attach an evidence reference or return the submission.",
      ),
    ).toBeInTheDocument();
    expect(mock.calls.some((call) => call.method === "voteGate")).toBe(false);

    await user.type(
      within(dialog).getByLabelText("Evidence reference"),
      "https://example.test/evidence/1",
    );
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "voteGate")).toBe(true),
    );
    const call = mock.calls.find((entry) => entry.method === "voteGate")!;
    expect(call.input).toEqual({
      result: "pass",
      proof: { type: "link", ref: "https://example.test/evidence/1", note: "" },
    });
    expect(call.options).toMatchObject({ rev: 1 });
    expect(call.options?.idempotencyKey).toBeTruthy();
    const saved = mock.records.find((record) => record.id === "id-evidence")!;
    expect(saved.result).toBe("passed");
    expect(saved.next_stage).toBe("development");

    await waitFor(() =>
      expect(screen.getByText("Next stage")).toBeInTheDocument(),
    );
    expect(screen.getByText("development")).toBeInTheDocument();
    expect(screen.getAllByText("https://example.test/evidence/1").length).toBeGreaterThan(0);
  });

  it("validates return comments, supports returning to the previous stage, and records a proof", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-return", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [QA_USER_ID])],
        snapshot: { return_to: "previous" },
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Return" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Return submission")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(dialog).findByText("A comment is required to return or reject."),
    ).toBeInTheDocument();
    expect(mock.calls.some((call) => call.method === "voteGate")).toBe(false);

    await user.type(within(dialog).getByLabelText("Comment"), "Needs more tests");
    await selectOption(user, "Return target", "Previous stage");
    await user.type(
      within(dialog).getByLabelText("Evidence reference"),
      "https://example.test/rework/1",
    );
    await user.type(within(dialog).getByLabelText("Evidence note"), "Rework evidence");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "voteGate")).toBe(true),
    );
    const call = mock.calls.find((entry) => entry.method === "voteGate")!;
    expect(call.input).toEqual({
      result: "return",
      reason: "Needs more tests",
      returnTo: "previous",
      proof: {
        type: "link",
        ref: "https://example.test/rework/1",
        note: "Rework evidence",
      },
    });
    const saved = mock.records.find((record) => record.id === "id-return")!;
    expect(saved.result).toBe("returned");
    expect(saved.return_to).toBe("previous");
    expect(saved.reason).toBe("Needs more tests");
    await waitFor(() =>
      expect(screen.getAllByText("Needs more tests").length).toBeGreaterThan(0),
    );
  });

  it("surfaces a revision conflict, refetches the list, and keeps the dialog open", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-conflict", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [QA_USER_ID])],
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    mock.applyRemoteChange("id-conflict");
    await user.click(screen.getByRole("button", { name: "Pass" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));

    expect(
      await within(dialog).findByText(
        "The record changed. Refresh and review before trying again.",
      ),
    ).toBeInTheDocument();
    const voteCall = mock.calls.find((call) => call.method === "voteGate")!;
    expect(voteCall.options).toMatchObject({ rev: 1 });
    await waitFor(() =>
      expect(
        mock.calls.filter((call) => call.method === "listGates").length,
      ).toBeGreaterThanOrEqual(2),
    );
    expect(mock.records.find((record) => record.id === "id-conflict")!.result).toBe("pending");
  });

  it("records a rejection with a required comment from the detail dialog", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-reject", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [role("tech_manager", [QA_USER_ID])],
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "View" }));
    const detail = await screen.findByRole("dialog");
    await user.click(within(detail).getByRole("button", { name: "Reject" }));
    const title = await screen.findByText("Reject submission");
    const voteDialog = title.closest("[role='dialog']") as HTMLElement;
    expect(voteDialog).toBeTruthy();
    await user.click(within(voteDialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(voteDialog).findByText("A comment is required to return or reject."),
    ).toBeInTheDocument();
    await user.type(within(voteDialog).getByLabelText("Comment"), "Out of scope");
    await user.click(within(voteDialog).getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "voteGate")).toBe(true),
    );
    const call = mock.calls.find((entry) => entry.method === "voteGate")!;
    expect(call.input).toEqual({ result: "reject", reason: "Out of scope" });
    const saved = mock.records.find((record) => record.id === "id-reject")!;
    expect(saved.result).toBe("rejected");
    expect(saved.reason).toBe("Out of scope");
    await waitFor(() =>
      expect(screen.getAllByText("Out of scope").length).toBeGreaterThan(0),
    );
  });

  it("shows an already-voted alert with the recorded vote in details", async () => {
    const user = userEvent.setup();
    const mock = makeMock();
    mock.seed([
      mockGateRecord("id-voted", {
        scope: SCOPE,
        stage: "arch_review",
        stageName: "Architecture review",
        roles: [
          role("tech_manager", [QA_USER_ID, OTHER_USER_ID], {
            votes: [vote({ reason: "Looks good" })],
          }),
        ],
      }),
    ]);
    renderPage();

    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Pass" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "View" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("You have already voted on this stage."),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("Looks good")).toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Reject" })).toBeNull();
  });
});

describe("CollabChecksPage submit deliverables", () => {
  it("validates submit fields and lets an agent submit while leaving the human check pending", async () => {
    const user = userEvent.setup();
    const scope = SCOPE;
    const config = {
      ...emptyTemplateConfig(scope),
      type: "feature",
      name: "Feature",
      gates: [
        {
          stage: "arch_review",
          name: "Architecture review",
          enabled: true,
          roles: ["tech_manager"],
          countersign_mode: "all" as const,
          evidence_required: true,
          allow_exempt: false,
          separation_of_duties: true,
          handover_required: false,
          return_to: "current" as const,
        },
      ],
    };
    const template = mockTemplateRecord("tpl-gate", config, {
      state: "active",
      version: 1,
      rev: 2,
    });
    const mock = makeMock({
      actor: { kind: "agent", id: AGENT_ID, name: "Dev Agent" },
      templates: [template],
      roleUsers: { tech_manager: [QA_USER_ID] },
    });
    renderPage({ actorKind: "agent", userId: AGENT_ID });

    expect(await screen.findByText("No stage checks await you")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Submit deliverables" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Submit stage deliverables")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Submit for check" }));
    expect(await within(dialog).findByText("Enter a subject ID.")).toBeInTheDocument();

    await user.type(within(dialog).getByLabelText("Subject ID"), "req-1");
    await user.click(within(dialog).getByRole("button", { name: "Submit for check" }));
    expect(await within(dialog).findByText("Enter a stage identifier.")).toBeInTheDocument();

    await user.type(within(dialog).getByLabelText("Stage"), "arch_review");
    await user.type(
      within(dialog).getByLabelText("Evidence reference"),
      "https://example.test/pr/42",
    );
    await user.type(within(dialog).getByLabelText("Evidence note"), "PR 42");
    await user.click(within(dialog).getByRole("button", { name: "Submit for check" }));

    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "submitGate")).toBe(true),
    );
    const call = mock.calls.find((entry) => entry.method === "submitGate")!;
    expect(call.input).toEqual({
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1", project_id: null },
      subject: { kind: "requirement", id: "req-1" },
      stage: "arch_review",
      proof: { type: "link", ref: "https://example.test/pr/42", note: "PR 42" },
    } as CollabGateSubmitInput);
    expect(call.options?.idempotencyKey).toBeTruthy();

    await waitFor(() => expect(mock.records).toHaveLength(1));
    const created = mock.records[0]!;
    expect(created.result).toBe("pending");
    expect(created.submitted_by).toMatchObject({ kind: "agent", id: AGENT_ID });
    expect(created.evidence).toHaveLength(1);
    expect(created.roles[0]).toMatchObject({ role: "tech_manager", users: [QA_USER_ID] });

    const detail = await screen.findByRole("dialog");
    expect(within(detail).getByText("Agent submitted")).toBeInTheDocument();
    expect(within(detail).queryByRole("button", { name: "Pass" })).toBeNull();
  });
});

describe("CollabChecksPage permissions", () => {
  it("shows permission denial from the API and reloads after refreshing permissions", async () => {
    const user = userEvent.setup();
    const mock = makeMock({
      permissions: { canRead: false },
      records: [
        mockGateRecord("id-perm", {
          scope: SCOPE,
          stage: "arch_review",
          stageName: "Architecture review",
          roles: [role("tech_manager", [QA_USER_ID])],
        }),
      ],
    });
    const onPermissionRefresh = vi.fn();
    renderPage({ onPermissionRefresh });

    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    mock.setPermissions({ canRead: true });
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    await waitFor(() => expect(onPermissionRefresh).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("Architecture review")).toBeInTheDocument();
  });

  it("blocks reads without permission and calls the refresh callback", async () => {
    const user = userEvent.setup();
    const mock = makeMock({ records: [] });
    const onPermissionRefresh = vi.fn();
    renderPage({ canRead: false, onPermissionRefresh });

    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(mock.calls.some((call) => call.method === "listGates")).toBe(false);
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    expect(onPermissionRefresh).toHaveBeenCalledTimes(1);
  });
});

