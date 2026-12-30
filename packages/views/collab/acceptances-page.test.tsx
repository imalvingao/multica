import type { ComponentProps } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  makeCollabScope,
  type CollabAcceptanceCreateInput,
  type CollabAcceptanceDecideInput,
  type CollabTemplateRecord,
} from "@multica/core/collab";
import {
  createMockCollabAcceptanceApi,
  mockAcceptanceRecord,
  type MockCollabAcceptanceApi,
} from "@multica/core/collab/acceptances-mock";
import {
  createMockCollabGateApi,
  type MockCollabGateApi,
} from "@multica/core/collab/gates-mock";
import {
  createMockCollabTemplateApi,
  type MockCollabTemplateApi,
} from "@multica/core/collab/mock";
import { renderWithI18n } from "../test/i18n";

const QA_A = "00000000-0000-4000-8000-000000000001";
const REVIEWER_B = "00000000-0000-4000-8000-000000000002";
const OWNER = "11111111-1111-4111-8111-111111111111";
const CREATOR = "22222222-2222-4222-8222-222222222222";
const REQ_ID = "33333333-3333-4333-8333-333333333333";
const REQ_OTHER = "44444444-4444-4444-8444-444444444444";
const AGENT_ID = "00000000-0000-4000-8000-000000000777";
const SCOPE = makeCollabScope("workspace", "t1", "ws1");

const pickerFixtures = vi.hoisted(() => ({
  options: [
    { kind: "requirement", id: "33333333-3333-4333-8333-333333333333", label: "Checkout flow", hint: "feature · draft" },
    { kind: "requirement", id: "44444444-4444-4444-8444-444444444444", label: "Other requirement", hint: "feature · draft" },
    { kind: "user", id: "00000000-0000-4000-8000-000000000001", label: "QA User", hint: "qa@example.test" },
    { kind: "user", id: "00000000-0000-4000-8000-000000000002", label: "Reviewer", hint: "reviewer@example.test" },
    { kind: "user", id: "11111111-1111-4111-8111-111111111111", label: "Owner", hint: "owner@example.test" },
    { kind: "user", id: "22222222-2222-4222-8222-222222222222", label: "Creator", hint: "creator@example.test" },
  ] as Array<{ kind: string; id: string; label: string; hint?: string }>,
}));

vi.mock("@multica/core/collab/pickers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/pickers")>();
  const find = (kind: string, id: string) =>
    pickerFixtures.options.find(
      (item) => item.kind === kind && item.id.toLowerCase() === id.toLowerCase(),
    ) ?? null;
  return {
    ...actual,
    loadPickerPage: async (kind: string, input: { q?: string | null }) => {
      const q = (input.q ?? "").trim().toLowerCase();
      const items = pickerFixtures.options.filter(
        (item) =>
          item.kind === kind &&
          (!q ||
            item.label.toLowerCase().includes(q) ||
            item.id.toLowerCase().includes(q) ||
            (item.hint ?? "").toLowerCase().includes(q)),
      );
      return { items, nextCursor: null };
    },
    resolvePickerOption: async (kind: string, id: string) => find(kind, id),
  };
});

const holders = vi.hoisted(() => ({
  acceptance: null as MockCollabAcceptanceApi | null,
  gates: null as MockCollabGateApi | null,
  templates: null as MockCollabTemplateApi | null,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (
    selector?: (value: { user: { id: string }; isLoading: boolean }) => unknown,
  ) => {
    const auth = { user: { id: "00000000-0000-4000-8000-000000000001" }, isLoading: false };
    return selector ? selector(auth) : auth;
  },
}));

vi.mock("@multica/core/collab/acceptances-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/acceptances-api")>();
  const current = () => {
    if (!holders.acceptance) throw new Error("mock acceptance API not initialized");
    return holders.acceptance;
  };
  return {
    ...actual,
    collabAcceptanceApi: {
      listAcceptances:
        (
          params: Parameters<typeof actual.collabAcceptanceApi.listAcceptances>[0],
          signal?: AbortSignal,
        ) => current().listAcceptances(params, signal),
      getAcceptance: (id: string) => current().getAcceptance(id),
      createAcceptance: (
        input: CollabAcceptanceCreateInput,
        options?: Parameters<typeof actual.collabAcceptanceApi.createAcceptance>[1],
      ) => current().createAcceptance(input, options),
      decideAcceptance: (
        id: string,
        input: CollabAcceptanceDecideInput,
        options: Parameters<typeof actual.collabAcceptanceApi.decideAcceptance>[2],
      ) => current().decideAcceptance(id, input, options),
    },
  };
});

vi.mock("@multica/core/collab/gates-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/gates-api")>();
  const current = () => {
    if (!holders.gates) throw new Error("mock gate API not initialized");
    return holders.gates;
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
      submitGate: (
        input: Parameters<typeof actual.collabGateApi.submitGate>[0],
        options?: Parameters<typeof actual.collabGateApi.submitGate>[1],
      ) => current().submitGate(input, options),
      voteGate: (
        id: string,
        input: Parameters<typeof actual.collabGateApi.voteGate>[1],
        options: Parameters<typeof actual.collabGateApi.voteGate>[2],
      ) => current().voteGate(id, input, options),
      reopenGate: (
        id: string,
        input: Parameters<typeof actual.collabGateApi.reopenGate>[1],
        options: Parameters<typeof actual.collabGateApi.reopenGate>[2],
      ) => current().reopenGate(id, input, options),
    },
  };
});

vi.mock("@multica/core/collab/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/api")>();
  const current = () => {
    if (!holders.templates) throw new Error("mock template API not initialized");
    return holders.templates;
  };
  return {
    ...actual,
    collabTemplateApi: new Proxy(actual.collabTemplateApi, {
      get(_target, prop) {
        const impl = current() as unknown as Record<string | symbol, unknown>;
        const value = impl[prop];
        return typeof value === "function" ? value.bind(current()) : value;
      },
    }),
  };
});

import { CollabAcceptancesPage } from "./acceptances-page";

function setup(options?: {
  records?: NonNullable<Parameters<typeof createMockCollabAcceptanceApi>[0]>["records"];
  templates?: CollabTemplateRecord[];
  actor?: { kind: "user" | "agent"; id: string };
}) {
  holders.acceptance = createMockCollabAcceptanceApi({
    actor: { kind: "user", id: QA_A, ...(options?.actor ?? {}) },
    records: options?.records ?? [],
    templates: options?.templates ?? [],
    roleUsers: { qa: [QA_A], reviewer: [REVIEWER_B] },
    requirements: {
      [REQ_ID]: { id: REQ_ID, owner: OWNER, createdBy: CREATOR },
      [REQ_OTHER]: { id: REQ_OTHER, owner: OWNER, createdBy: CREATOR },
    },
  });
  holders.gates = createMockCollabGateApi({
    actor: { kind: "user", id: QA_A, name: "QA" },
  });
  holders.templates = createMockCollabTemplateApi({ templates: options?.templates ?? [] });
  return holders.acceptance;
}

function renderPage(
  props: Partial<ComponentProps<typeof CollabAcceptancesPage>> = {},
  locale: "en" | "zh-Hans" = "en",
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabAcceptancesPage tenantId="t1" workspaceId="ws1" userId={QA_A} {...props} />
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

function rowWithText(text: string): HTMLElement {
  const rows = new Set(
    screen
      .getAllByText(text)
      .map((node) => node.closest("tr"))
      .filter((row): row is HTMLTableRowElement => row !== null),
  );
  if (rows.size !== 1) throw new Error(`Expected one row for ${text}, got ${rows.size}`);
  return [...rows][0]!;
}

async function pickEntity(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: RegExp | string,
) {
  await user.click(trigger);
  const option = await screen.findByRole("option", { name: optionName });
  await user.click(option);
}

async function closeDialog(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) {
  const buttons = within(dialog).getAllByRole("button", { name: "Close" });
  await user.click(buttons[0]!);
}

async function closeOpenDialogs(user: ReturnType<typeof userEvent.setup>) {
  for (const node of screen.queryAllByRole("dialog")) {
    const buttons = within(node).queryAllByRole("button", { name: "Close" });
    if (buttons.length > 0) await user.click(buttons[0]!);
  }
}

beforeEach(() => {
  vi.clearAllMocks();
  holders.acceptance = null;
  holders.gates = null;
  holders.templates = null;
});

afterEach(() => {
  cleanup();
  holders.acceptance = null;
  holders.gates = null;
  holders.templates = null;
});

describe("CollabAcceptancesPage workbench, details and decisions", () => {
  it("shows awaiting-me records by default, switches views/filters, and renders fallback source badges", async () => {
    const user = userEvent.setup();
    const mock = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-mine",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "QA acceptance R1",
          assignees: [QA_A],
          createdBy: OWNER,
          status: "pending",
          updatedAt: "2026-01-03T00:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-other",
          scope: SCOPE,
          subjectId: REQ_OTHER,
          key: "design_acceptance",
          name: "Design acceptance",
          assignees: [REVIEWER_B],
          status: "pending",
          createdBy: QA_A,
          updatedAt: "2026-01-02T00:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "final_overall_acceptance",
          name: "Final overall acceptance",
          kind: "final_acceptance",
          assignees: [OWNER],
          status: "passed",
          source: "requirement_owner",
          fallbackSource: "requirement_owner",
          decidedBy: OWNER,
          updatedAt: "2026-01-01T00:00:00Z",
        }),
      ],
    });
    renderPage();

    expect(await screen.findByText("QA acceptance R1")).toBeInTheDocument();
    expect(screen.queryByText("Design acceptance")).toBeNull();
    expect(screen.queryByText("Final overall acceptance")).toBeNull();
    const row = rowWithText("QA acceptance R1");
    expect(within(row).getByText("Stage acceptance")).toBeInTheDocument();
    expect(within(row).getByText("Pending")).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Pass" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Return" })).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "All records" }));
    expect(await screen.findByText("Design acceptance")).toBeInTheDocument();
    const finalRow = rowWithText("Final overall acceptance");
    expect(within(finalRow).getByText("Fallback chain")).toBeInTheDocument();
    expect(within(finalRow).getByText("Requirement owner")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "All pending" }));
    await waitFor(() => expect(screen.queryByText("Final overall acceptance")).toBeNull());
    expect(screen.getByText("Design acceptance")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "All records" }));
    await selectOption(user, "Type", "Final overall acceptance");
    await waitFor(() =>
      expect(
        mock.calls.some(
          (call) =>
            call.method === "listAcceptances" &&
            call.params?.view === "all" &&
            call.params?.kind === "final_acceptance",
        ),
      ).toBe(true),
    );
    await waitFor(() => expect(screen.queryByText("Design acceptance")).toBeNull());
    expect(screen.getAllByText("Final overall acceptance").length).toBeGreaterThan(0);

    await selectOption(user, "Result", "Passed");
    await waitFor(() =>
      expect(
        mock.calls.some(
          (call) =>
            call.method === "listAcceptances" &&
            call.params?.status === "passed" &&
            call.params?.kind === "final_acceptance",
        ),
      ).toBe(true),
    );

    await selectOption(user, "Type", "All types");
    await selectOption(user, "Result", "All results");
    await user.click(screen.getByRole("tab", { name: "Started by me" }));
    expect(await screen.findByText("Design acceptance")).toBeInTheDocument();
    expect(screen.queryByText("QA acceptance R1")).toBeNull();
    expect(
      mock.calls.some(
        (call) => call.method === "listAcceptances" && call.params?.view === "submitted",
      ),
    ).toBe(true);
  });

  it("shows detail fields, fallback/actual acceptor, round history and separate user final confirmation", async () => {
    const user = userEvent.setup();
    const mock = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-r1",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "QA acceptance",
          assignees: [QA_A],
          status: "returned",
          reason: "Missing regression tests",
          round: 1,
          returnTo: "S3",
          returnedTo: "S3",
          decidedBy: QA_A,
          decidedAt: "2026-01-01T01:00:00Z",
          updatedAt: "2026-01-01T01:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-r2",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "QA acceptance",
          assignees: [QA_A],
          status: "pending",
          round: 2,
          returnTo: "S3",
          previousAcceptanceId: "acc-r1",
          updatedAt: "2026-01-02T00:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "final_overall_acceptance",
          name: "Final overall acceptance",
          kind: "final_acceptance",
          assignees: [OWNER],
          status: "passed",
          source: "requirement_owner",
          fallbackSource: "requirement_owner",
          evidenceRequired: true,
          proof: { type: "link", ref: "https://example.test/final", note: "summary" },
          decidedBy: OWNER,
          decidedAt: "2026-01-03T01:00:00Z",
          baselineId: "baseline-1",
          baselineNo: 4,
          updatedAt: "2026-01-03T01:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-user-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "user_final_confirmation",
          name: "User final confirmation",
          kind: "user_final",
          assignees: [CREATOR],
          status: "pending",
          source: "requirement_creator",
          fallbackSource: "requirement_creator",
          updatedAt: "2026-01-04T00:00:00Z",
        }),
      ],
    });
    renderPage();
    await user.click(screen.getByRole("tab", { name: "All records" }));

    await user.click(
      within(await waitFor(() => rowWithText("Final overall acceptance"))).getByRole("button", {
        name: "View",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    expect((await within(dialog).findAllByText("Final overall acceptance")).length).toBeGreaterThan(0);
    expect(within(dialog).getByText("Fallback chain")).toBeInTheDocument();
    expect(within(dialog).getByText("No fixed acceptor was designated", { exact: false })).toBeInTheDocument();
    expect(within(dialog).getByText("https://example.test/final")).toBeInTheDocument();
    expect(within(dialog).getByText(/baseline-1/)).toBeInTheDocument();
    expect(within(dialog).getByText("#4", { exact: false })).toBeInTheDocument();
    expect(within(dialog).getAllByText("Requirement owner").length).toBeGreaterThan(0);
    const detailIds = mock.calls.filter((call) => call.method === "getAcceptance");
    expect(detailIds.at(-1)?.id).toBe("acc-final");
    await closeDialog(user, dialog);
    await waitFor(() => expect(screen.queryAllByRole("dialog").length).toBe(0));

    // R1 and R2 have the same display name; open the pending round explicitly by its own row.
    const rows = screen.getAllByText("QA acceptance").map((node) => node.closest("tr")!);
    expect(rows.length).toBe(2);
    const pendingRow = rows.find((tr) => within(tr).queryByText("Pending"))!;
    await user.click(within(pendingRow).getByRole("button", { name: "View" }));
    const historyDialog = await screen.findByRole("dialog");
    expect(await within(historyDialog).findByText("Round history")).toBeInTheDocument();
    expect(within(historyDialog).getByText("Missing regression tests")).toBeInTheDocument();
    expect(within(historyDialog).getByText("R1")).toBeInTheDocument();
    expect(within(historyDialog).getByText("R2")).toBeInTheDocument();
    expect(within(historyDialog).getByText("Current round")).toBeInTheDocument();
    expect(within(historyDialog).getByText("acc-r1")).toBeInTheDocument();
    await closeDialog(user, historyDialog);
    await waitFor(() => expect(screen.queryAllByRole("dialog").length).toBe(0));

    await user.click(
      within(rowWithText("User final confirmation")).getByRole("button", { name: "View" }),
    );
    const userFinalDialog = await screen.findByRole("dialog");
    expect(
      within(userFinalDialog).getByText("User final confirmation is a separate record"),
    ).toBeInTheDocument();
    expect(within(userFinalDialog).getByText("Separate record")).toBeInTheDocument();
    expect(
      within(userFinalDialog).getByText(/Internal completion, stage checks, and a passed final overall acceptance never confirm user final acceptance/),
    ).toBeInTheDocument();
    // QA_A is not the requirement creator: no decide actions are offered.
    expect(within(userFinalDialog).queryByRole("button", { name: "Pass" })).toBeNull();
    expect(within(userFinalDialog).queryByRole("button", { name: "Return" })).toBeNull();
    expect(within(userFinalDialog).queryByRole("button", { name: "Reject" })).toBeNull();
  });

  it("passes with evidence validation, returns with required opinion, and surfaces rev conflicts", async () => {
    const user = userEvent.setup();
    const mock = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-evidence",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "Evidence acceptance",
          assignees: [QA_A],
          status: "pending",
          evidenceRequired: true,
          round: 1,
          updatedAt: "2026-01-05T00:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-return",
          scope: SCOPE,
          subjectId: REQ_OTHER,
          key: "qa_acceptance",
          name: "Return acceptance",
          assignees: [QA_A],
          status: "pending",
          round: 1,
          returnTo: "S3",
          updatedAt: "2026-01-04T00:00:00Z",
        }),
      ],
    });
    renderPage();

    await user.click(
      within(await waitFor(() => rowWithText("Evidence acceptance"))).getByRole("button", {
        name: "Pass",
      }),
    );
    let dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(dialog).findByText(
        "This acceptance requires evidence before a decision can be recorded.",
      ),
    ).toBeInTheDocument();
    expect(mock.calls.some((call) => call.method === "decideAcceptance")).toBe(false);

    await user.type(within(dialog).getByLabelText("Evidence reference"), "https://example.test/evidence");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(mock.records.find((item) => item.id === "acc-evidence")?.status).toBe("passed"),
    );
    const passCall = mock.calls.find((call) => call.method === "decideAcceptance")!;
    expect(passCall.id).toBe("acc-evidence");
    expect(passCall.input).toMatchObject({
      result: "passed",
      proof: { type: "link", ref: "https://example.test/evidence", note: "" },
    });
    expect((passCall.options as { rev?: number; idempotencyKey?: string }).rev).toBe(1);
    expect((passCall.options as { idempotencyKey?: string }).idempotencyKey).toBeTruthy();
    // After deciding, the record detail is shown with Passed status.
    expect(await screen.findByText("Passed")).toBeInTheDocument();

    await closeOpenDialogs(user);

    await user.click(
      within(rowWithText("Return acceptance")).getByRole("button", { name: "Return" }),
    );
    dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/Returning records the configured return target \(S3\)/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(dialog).findByText("An opinion is required to return or reject."),
    ).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Opinion"), "Add load test evidence");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    await waitFor(() =>
      expect(mock.records.find((item) => item.id === "acc-return")?.status).toBe("returned"),
    );
    const returnCall = mock.calls.filter((call) => call.method === "decideAcceptance")[1]!;
    expect(returnCall.input).toMatchObject({
      result: "returned",
      reason: "Add load test evidence",
    });
    expect(mock.records.find((item) => item.id === "acc-return")?.returned_to).toBe("S3");

    await closeOpenDialogs(user);
    mock.seed([
      mockAcceptanceRecord({
        id: "acc-conflict",
        scope: SCOPE,
        subjectId: REQ_ID,
        key: "conflict",
        name: "Conflict acceptance",
        assignees: [QA_A],
        status: "pending",
        updatedAt: "2026-01-06T00:00:00Z",
      }),
    ]);
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await user.click(
      within(await waitFor(() => rowWithText("Conflict acceptance"))).getByRole("button", {
        name: "Pass",
      }),
    );
    dialog = await screen.findByRole("dialog");
    mock.applyRemoteChange("acc-conflict");
    await user.click(within(dialog).getByRole("button", { name: "Submit decision" }));
    expect(
      await within(dialog).findByText(
        "This acceptance record changed since you opened it. The latest version has been reloaded.",
      ),
    ).toBeInTheDocument();
    expect(mock.records.find((item) => item.id === "acc-conflict")?.status).toBe("pending");
  });

  it("shows agents as read-only and blocks decisions", async () => {
    const mock = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-mine",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "QA acceptance agent view",
          assignees: [QA_A],
          status: "pending",
        }),
      ],
    });
    mock.setActor({ kind: "agent", id: QA_A });
    renderPage({ actorKind: "agent" });

    expect(
      await screen.findByText("Agents cannot confirm human acceptance"),
    ).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("tab", { name: "All records" }));
    const row = await waitFor(() => rowWithText("QA acceptance agent view"));
    expect(within(row).queryByRole("button", { name: "Pass" })).toBeNull();
    expect(within(row).queryByRole("button", { name: "Return" })).toBeNull();
    await userEvent.setup().click(within(row).getByRole("button", { name: "View" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByRole("button", { name: "Pass" })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Return" })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Reject" })).toBeNull();
  });

  it("handles permission denial with refresh, and permission prop blocks loading", async () => {
    const user = userEvent.setup();
    const mock = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-mine",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "qa_acceptance",
          name: "Permission-gated acceptance",
          assignees: [QA_A],
          status: "pending",
        }),
      ],
    });
    mock.setPermissions({ canRead: false });
    renderPage();
    expect(
      await screen.findByText("You do not have permission to view acceptances"),
    ).toBeInTheDocument();
    mock.setPermissions({ canRead: true });
    await user.click(screen.getByRole("button", { name: "Refresh permissions" }));
    expect(await screen.findByText("Permission-gated acceptance")).toBeInTheDocument();

    cleanup();
    const second = setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-hidden",
          scope: SCOPE,
          subjectId: REQ_ID,
          name: "Hidden acceptance",
        }),
      ],
    });
    renderPage({ canRead: false });
    expect(
      await screen.findByText("You do not have permission to view acceptances"),
    ).toBeInTheDocument();
    expect(second.calls.filter((call) => call.method === "listAcceptances")).toHaveLength(0);
  });

  it("validates and creates an acceptance round, then shows server validation errors", async () => {
    const user = userEvent.setup();
    const mock = setup();
    renderPage();
    await waitFor(() => expect(screen.getByText("No acceptances are waiting for you.")).toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Start acceptance" }));
    let dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Create acceptance round" }));
    expect(await within(dialog).findByText("Enter a requirement ID.")).toBeInTheDocument();

    await pickEntity(
      user,
      within(dialog).getByLabelText("Requirement ID"),
      /Checkout flow/,
    );
    await user.click(within(dialog).getByRole("button", { name: "Create acceptance round" }));
    expect(
      (await within(dialog).findAllByText(/Stage acceptance requires at least one role or named acceptor\./)).length,
    ).toBeGreaterThan(0);

    await user.type(within(dialog).getByLabelText("Acceptance key (optional)"), "qa_round");
    const rolesInput = within(dialog).getByLabelText("Roles (optional)");
    await user.type(rolesInput, "qa");
    await user.keyboard("{Enter}");
    await user.type(within(dialog).getByLabelText("Acceptance name (optional)"), "New QA round");
    await user.type(within(dialog).getByLabelText("Acceptance criteria (optional)"), "All test suites pass");
    await user.click(within(dialog).getByRole("button", { name: "Create acceptance round" }));
    await waitFor(() =>
      expect(mock.calls.some((call) => call.method === "createAcceptance")).toBe(true),
    );
    const created = mock.records[0]!;
    expect(created.name).toBe("New QA round");
    expect(created.assignees).toEqual([QA_A]);
    expect(created.criteria).toBe("All test suites pass");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeNull());
    dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText("New QA round")).toBeInTheDocument();
    await closeDialog(user, dialog);
    await waitFor(() => expect(screen.queryAllByRole("dialog").length).toBe(0));

    // Creating the same pending key again surfaces the server INVALID_EDGE error.
    await user.click(screen.getByRole("button", { name: "Start acceptance" }));
    dialog = await screen.findByRole("dialog");
    await pickEntity(
      user,
      within(dialog).getByLabelText("Requirement ID"),
      /Checkout flow/,
    );
    await user.type(within(dialog).getByLabelText("Acceptance key (optional)"), "qa_round");
    const rolesAgain = within(dialog).getByLabelText("Roles (optional)");
    await user.type(rolesAgain, "qa");
    await user.keyboard("{Enter}");
    await user.click(within(dialog).getByRole("button", { name: "Create acceptance round" }));
    expect(
      await within(dialog).findByText(
        /This acceptance round cannot be changed in its current state/,
      ),
    ).toBeInTheDocument();
    expect(mock.records).toHaveLength(1);
  });

  it("renders default S1–S5 flow progress with separate user final confirmation and fallback source", async () => {
    const user = userEvent.setup();
    setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "final_overall_acceptance",
          name: "Final overall acceptance",
          kind: "final_acceptance",
          assignees: [OWNER],
          status: "passed",
          source: "requirement_owner",
          fallbackSource: "requirement_owner",
          evidenceRequired: true,
          decidedBy: OWNER,
          updatedAt: "2026-01-02T00:00:00Z",
        }),
      ],
    });
    renderPage();

    const flowInput = screen.getByLabelText("Requirement ID");
    await user.click(screen.getByRole("button", { name: "Load progress" }));
    expect(await screen.findByText("Enter a requirement ID.")).toBeInTheDocument();
    await pickEntity(user, flowInput, /Checkout flow/);
    await user.click(screen.getByRole("button", { name: "Load progress" }));

    expect(await screen.findByText("Default S1–S5 flow")).toBeInTheDocument();
    expect(
      screen.getByText("Unit tests are part of the S3 evidence and are not a separate stage."),
    ).toBeInTheDocument();
    expect(screen.getByText("S1")).toBeInTheDocument();
    expect(screen.getByText("S2")).toBeInTheDocument();
    expect(screen.getByText("S3")).toBeInTheDocument();
    expect(screen.getByText("S4")).toBeInTheDocument();
    expect(screen.getByText("final_overall_acceptance")).toBeInTheDocument();
    expect(screen.getByText("user_final_confirmation")).toBeInTheDocument();
    expect(screen.getByText("Final overall acceptance does not confirm user final acceptance.")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Not confirmed — user final confirmation is independent of internal completion and final overall acceptance.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText(/Fallback source: Requirement owner/)).toBeInTheDocument();
    expect(screen.getByText(/Actual acceptor:/)).toBeInTheDocument();
    expect(screen.getByText("Separate record")).toBeInTheDocument();
    // Unit tests do not appear as a standalone stage.
    expect(screen.queryByText(/unit_test/i)).toBeNull();
  });

  it("does not label explicitly designated or user-final sources as fallback chain", async () => {
    const user = userEvent.setup();
    setup({
      records: [
        mockAcceptanceRecord({
          id: "acc-designated-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "final_overall_acceptance",
          name: "Designated final",
          kind: "final_acceptance",
          assignees: [OWNER],
          status: "pending",
          source: "designated",
          fallbackSource: "designated",
          updatedAt: "2026-01-02T00:00:00Z",
        }),
        mockAcceptanceRecord({
          id: "acc-user-final",
          scope: SCOPE,
          subjectId: REQ_ID,
          key: "user_final_confirmation",
          name: "User final",
          kind: "user_final",
          assignees: [CREATOR],
          status: "pending",
          source: "requirement_creator",
          fallbackSource: "requirement_creator",
          updatedAt: "2026-01-01T00:00:00Z",
        }),
      ],
    });
    renderPage();
    await user.click(screen.getByRole("tab", { name: "All records" }));

    const finalRow = await waitFor(() => rowWithText("Designated final"));
    expect(within(finalRow).queryByText("Fallback chain")).toBeNull();
    expect(within(finalRow).getByText("Designated in request")).toBeInTheDocument();
    const userFinalRow = rowWithText("User final");
    expect(within(userFinalRow).queryByText("Fallback chain")).toBeNull();

    await user.click(within(finalRow).getByRole("button", { name: "View" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByText("Fallback chain")).toBeNull();
    expect(within(dialog).queryByText("Fallback source")).toBeNull();
    expect(within(dialog).queryByText(/No fixed acceptor was designated/)).toBeNull();
    expect(within(dialog).getByText("Designated in request")).toBeInTheDocument();
    await closeDialog(user, dialog);
    await waitFor(() => expect(screen.queryAllByRole("dialog").length).toBe(0));
  });

  it("shows the agent creation hint requiring an explicit human acceptor", async () => {
    const user = userEvent.setup();
    setup({ actor: { kind: "agent", id: AGENT_ID } });
    renderPage({ actorKind: "agent", userId: AGENT_ID });
    await user.click(screen.getByRole("button", { name: "Start acceptance" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText("Agents need an explicit human acceptor"),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByText(/cannot serve as an acceptor or user final confirmer/),
    ).toBeInTheDocument();
  });

  it("localizes the workbench and handles list loading/empty states", async () => {
    setup();
    renderPage({}, "zh-Hans");
    expect(await screen.findByText("验收")).toBeInTheDocument();
    expect(
      await screen.findByText("暂无待你验收的记录。"),
    ).toBeInTheDocument();
  });
});
