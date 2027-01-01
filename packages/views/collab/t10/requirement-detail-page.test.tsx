import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { COLLAB_MAX_ATTACHMENT_BYTES } from "@multica/core/collab/t10/types";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { CollabRequirementDetailPage } from "./requirement-detail-page";
import {
  TEST_IDS,
  TEST_TEMPLATE,
  findCalls,
  installCollabServer,
  makeRequirement,
  type CollabTestRequest,
  type CollabTestResponse,
} from "../../test/collab-harness";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "tester" } }),
}));

vi.mock("@multica/core/workspace/hooks", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@multica/core/workspace/hooks")>();
  return {
    ...actual,
    useActorName: () => ({
      getActorName: (_type: string, id: string) =>
        id === TEST_IDS.reviewer ? "Bob" : "Tester",
      getMemberName: (id: string) =>
        id === TEST_IDS.reviewer ? "Bob" : "Tester",
      getAgentName: () => "Agent",
      getSquadName: () => "Squad",
      getActorInitials: () => "T",
      getActorAvatarUrl: () => null,
      hasActor: () => true,
      isActorLoading: () => false,
    }),
  };
});

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
}

function makeTestNavigationAdapter(
  pathname = `/acme/collab/${TEST_IDS.requirement}`,
): NavigationAdapter & { pushed: string[] } {
  const pushed: string[] = [];
  return {
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    push: (path) => {
      pushed.push(path);
    },
    replace: () => {},
    back: () => {},
    getShareableUrl: (path) => `https://app.test${path}`,
    pushed,
  };
}

function renderDetail(
  requirementId = TEST_IDS.requirement,
  qc = createTestQueryClient(),
  navigation = makeTestNavigationAdapter(),
) {
  return {
    ...renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceSlugProvider slug="acme">
          <NavigationProvider value={navigation}>
            <CollabRequirementDetailPage requirementId={requirementId} />
          </NavigationProvider>
        </WorkspaceSlugProvider>
      </QueryClientProvider>,
    ),
    qc,
    navigation,
  };
}

const DETAIL_PATH = `/api/collab/v1/requirements/${TEST_IDS.requirement}`;
const TEMPLATE_PATH = `/api/collab/v1/templates/${TEST_IDS.template}`;
const NOTES_PATH = `${DETAIL_PATH}/notes`;
const REVIEWS_PATH = `${DETAIL_PATH}/reviews`;
const TRANSITION_PATH = `${DETAIL_PATH}/transition`;
const ATTACHMENTS_PATH = "/api/collab/v1/attachments";
const EVENTS_PATH = "/api/collab/v1/events";

interface DetailServerState {
  requirement?: Record<string, unknown>;
  allowedActions?: string[];
  template?: Record<string, unknown>;
  handovers?: Record<string, unknown>[];
  notes?: Record<string, unknown>[];
  reviews?: Record<string, unknown>[];
  attachments?: Record<string, unknown>[];
  events?: Record<string, unknown>[];
  transitionResponse?: CollabTestResponse;
  detailStatus?: number;
  detailBody?: unknown;
  onRequest?: (request: CollabTestRequest) => CollabTestResponse | undefined;
}

function installDetailServer(state: DetailServerState = {}) {
  let requirement = makeRequirement(state.requirement ?? {});
  const template = state.template ?? TEST_TEMPLATE;
  const notes = [...(state.notes ?? [])];
  const reviews = [...(state.reviews ?? [])];
  const attachments = [...(state.attachments ?? [])];
  const events = [...(state.events ?? [])];
  const handovers = [...(state.handovers ?? [])];
  let envelopeActions = state.allowedActions ?? ["update", "transition"];
  let nextHandoverSequence = 1;

  const server = installCollabServer((request) => {
    const override = state.onRequest?.(request);
    if (override) return override;
    const { pathname } = request.url;
    if (request.method === "GET" && pathname === "/api/workspaces") {
      return {
        body: [
          {
            id: TEST_IDS.workspace,
            name: "Acme",
            slug: "acme",
            tenant_id: TEST_IDS.tenant,
            description: null,
            context: null,
            settings: {},
            repos: [],
            issue_prefix: "ACM",
            avatar_url: null,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          },
        ],
      };
    }
    if (request.method === "GET" && pathname === "/api/collab/v1/templates") {
      return {
        body: {
          items: [template],
          next_cursor: null,
          trace_id: "t-templates",
        },
      };
    }
    if (request.method === "GET" && pathname === "/api/collab/v1/handovers") {
      const subjectId = request.url.searchParams.get("subject_id");
      const subjectKind = request.url.searchParams.get("subject_kind");
      const items = handovers.filter((handover) => {
        const subject = handover.subject as
          | { kind?: string; id?: string }
          | undefined;
        if (subjectKind && subject?.kind !== subjectKind) return false;
        if (subjectId && subject?.id !== subjectId) return false;
        return true;
      });
      return {
        body: { items, next_cursor: "", trace_id: "t-handovers" },
      };
    }
    if (request.method === "POST" && pathname === "/api/collab/v1/handovers") {
      const body = request.body as {
        scope: Record<string, unknown>;
        subject: { kind: string; id: string };
        to_state: string;
        receivers: { kind: string; id: string }[];
        comment?: string;
      };
      const handoverId =
        nextHandoverSequence === 1
          ? "77777777-7777-4777-8777-777777777777"
          : `77777777-7777-4777-8777-77777777777${nextHandoverSequence}`;
      nextHandoverSequence += 1;
      const handover = {
        id: handoverId,
        scope: body.scope,
        rev: 1,
        source_state: String(requirement.state),
        to_state: body.to_state,
        status: "pending",
        remaining_receivers: body.receivers,
        created_by: TEST_IDS.owner,
        created_at: "2026-01-05T00:00:00Z",
        updated_at: "2026-01-05T00:00:00Z",
        subject: body.subject,
        receivers: body.receivers,
        receiver_decisions: body.receivers.map((receiver) => ({
          receiver,
          status: "pending",
          decided_by: null,
          decided_at: null,
          reason: null,
        })),
        comment: body.comment,
        reminds: [],
        remind_count: 0,
        last_reminded_at: null,
        accepted_at: null,
        closed_at: null,
        close_reason: null,
      };
      handovers.push(handover);
      requirement = {
        ...requirement,
        handover_locked: true,
        in_flight: true,
      };
      // Match the server: an active handover lock empties allowed_actions.
      envelopeActions = [];
      return {
        body: {
          data: handover,
          allowed_actions: ["accept", "reject", "revoke"],
          trace_id: "t-create-handover",
        },
      };
    }
    if (request.method === "GET" && pathname === DETAIL_PATH) {
      if (state.detailStatus !== undefined) {
        return {
          status: state.detailStatus,
          body: state.detailBody ?? { code: "INTERNAL", message: "boom", trace_id: "t" },
        };
      }
      return {
        body: {
          data: requirement,
          allowed_actions: envelopeActions,
          trace_id: "t-detail",
        },
      };
    }
    if (request.method === "GET" && pathname === TEMPLATE_PATH) {
      return {
        body: { data: template, allowed_actions: [], trace_id: "t-template" },
      };
    }
    if (request.method === "GET" && pathname === NOTES_PATH) {
      return { body: { items: notes, next_cursor: null, trace_id: "t-notes" } };
    }
    if (request.method === "GET" && pathname === REVIEWS_PATH) {
      return { body: { items: reviews, next_cursor: null, trace_id: "t-reviews" } };
    }
    if (request.method === "GET" && pathname === ATTACHMENTS_PATH) {
      return {
        body: { items: attachments, next_cursor: null, trace_id: "t-attachments" },
      };
    }
    if (request.method === "GET" && pathname === EVENTS_PATH) {
      return { body: { items: events, next_cursor: null, trace_id: "t-events" } };
    }
    if (request.method === "POST" && pathname === NOTES_PATH) {
      const body = request.body as { kind: string; body: string };
      const note = {
        id: "99999999-9999-4999-8999-999999999991",
        requirement_id: TEST_IDS.requirement,
        kind: body.kind,
        body: body.body,
        author_name: "Tester",
        created_at: "2026-01-04T00:00:00Z",
      };
      notes.push(note);
      return { body: { data: note, allowed_actions: [], trace_id: "t-note" } };
    }
    if (request.method === "POST" && pathname === REVIEWS_PATH) {
      const body = request.body as { result: string; opinion: string };
      const review = {
        id: "99999999-9999-4999-8999-999999999992",
        requirement_id: TEST_IDS.requirement,
        result: body.result,
        opinion: body.opinion,
        reviewer_name: "Tester",
        created_at: "2026-01-04T00:00:00Z",
      };
      reviews.push(review);
      return { body: { data: review, allowed_actions: [], trace_id: "t-review" } };
    }
    if (request.method === "POST" && pathname === ATTACHMENTS_PATH) {
      const form = request.rawBody as FormData;
      const file = form.get("file") as File | null;
      const attachment = {
        id: "99999999-9999-4999-8999-999999999993",
        requirement_id: form.get("requirement_id") ?? null,
        name: file?.name ?? "upload.bin",
        size: file?.size ?? 0,
        content_type: file?.type ?? null,
        created_by: TEST_IDS.owner,
        created_at: "2026-01-04T00:00:00Z",
      };
      attachments.push(attachment);
      return { body: { data: attachment, allowed_actions: [], trace_id: "t-attach" } };
    }
    if (request.method === "POST" && pathname === TRANSITION_PATH) {
      if (state.transitionResponse) return state.transitionResponse;
      const body = request.body as { to: string };
      requirement = makeRequirement({
        ...requirement,
        state: body.to,
        rev: Number(requirement.rev) + 1,
      });
      return {
        body: {
          data: requirement,
          allowed_actions: envelopeActions,
          trace_id: "t-transition",
        },
      };
    }
    return undefined;
  });
  return server;
}

const baseNotes = [
  {
    id: "99999999-9999-4999-8999-999999999901",
    requirement_id: TEST_IDS.requirement,
    kind: "clarification",
    body: "Need more detail",
    author_name: "Alice",
    created_at: "2026-01-02T04:00:00Z",
  },
];
const baseReviews = [
  {
    id: "99999999-9999-4999-8999-999999999902",
    requirement_id: TEST_IDS.requirement,
    result: "passed",
    opinion: "Baseline looks good",
    reviewer_name: "Bob",
    created_at: "2026-01-02T05:00:00Z",
  },
];
const baseAttachments = [
  {
    id: "99999999-9999-4999-8999-999999999903",
    requirement_id: TEST_IDS.requirement,
    name: "spec.pdf",
    size: 2048,
    content_type: "application/pdf",
    created_by: TEST_IDS.owner,
    created_at: "2026-01-02T06:00:00Z",
  },
];
const baseEvents = [
  {
    id: "99999999-9999-4999-8999-999999999904",
    action: "transitioned",
    from_state: "draft",
    to_state: "clarifying",
    actor_name: "Alice",
    created_at: "2026-01-02T07:00:00Z",
    summary: "Moved to clarifying",
  },
];

let server: ReturnType<typeof installCollabServer>;

beforeEach(() => {
  vi.unstubAllGlobals();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("CollabRequirementDetailPage", () => {
  it("renders fields, roles, comments, reviews, attachments and history for authorized users", async () => {
    const user = userEvent.setup();
    server = installDetailServer({
      notes: baseNotes,
      reviews: baseReviews,
      attachments: baseAttachments,
      events: baseEvents,
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(screen.getByRole("link", { name: "Back to requirements" })).toHaveAttribute(
      "href",
      "/acme/collab/requirements",
    );
    expect(screen.getByText("Teams need a shared intake flow")).toBeVisible();
    expect(screen.getAllByText("Clarifying").length).toBeGreaterThan(0);
    expect(screen.getAllByText(TEST_IDS.owner, { selector: "dd" }).length).toBeGreaterThanOrEqual(2);
    expect(await screen.findByText("Need more detail")).toBeVisible();
    expect(await screen.findByText("Baseline looks good")).toBeVisible();
    expect(await screen.findByText("spec.pdf")).toBeVisible();
    expect(await screen.findByText("Moved to clarifying")).toBeVisible();
    expect(screen.getAllByText("Clarification").length).toBeGreaterThan(0);

    const notesCall = findCalls(server.calls, "GET", NOTES_PATH)[0]!;
    expect(notesCall.method).toBe("GET");
    const eventsCall = findCalls(server.calls, "GET", EVENTS_PATH)[0]!;
    expect(eventsCall.url.searchParams.get("entity")).toBe(
      `requirement:${TEST_IDS.requirement}`,
    );
    expect(eventsCall.url.searchParams.get("format")).toBe("json");
    expect(findCalls(server.calls, "GET", REVIEWS_PATH)).toHaveLength(1);
    const attachmentsCall = findCalls(server.calls, "GET", ATTACHMENTS_PATH)[0]!;
    expect(attachmentsCall.url.searchParams.get("requirement_id")).toBe(
      TEST_IDS.requirement,
    );
    expect(attachmentsCall.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(attachmentsCall.url.searchParams.get("tenant_id")).toBe(TEST_IDS.tenant);

    // Add a clarification note.
    await user.selectOptions(screen.getByLabelText("Type"), "clarification");
    await user.type(screen.getByLabelText("Message"), "Clarified the scope");
    await user.click(screen.getByRole("button", { name: "Post" }));
    await waitFor(() => {
      expect(findCalls(server.calls, "POST", NOTES_PATH)).toHaveLength(1);
    });
    const notePost = findCalls(server.calls, "POST", NOTES_PATH)[0]!;
    expect(notePost.body).toEqual({
      kind: "clarification",
      body: "Clarified the scope",
    });
    expect(notePost.headers["Idempotency-Key"]).toBeTruthy();
    expect(notePost.headers["If-Match"]).toBe("3");
    expect(notePost.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
    expect(await screen.findByText("Clarified the scope")).toBeVisible();

    // Record a review opinion.
    await user.selectOptions(
      screen.getByLabelText("Result", { selector: "select" }),
      "passed",
    );
    await user.type(screen.getByLabelText("Opinion"), "Ready for baseline");
    await user.click(screen.getByRole("button", { name: "Save review" }));
    await waitFor(() => {
      expect(findCalls(server.calls, "POST", REVIEWS_PATH)).toHaveLength(1);
    });
    const reviewPost = findCalls(server.calls, "POST", REVIEWS_PATH)[0]!;
    expect(reviewPost.body).toEqual({
      result: "passed",
      opinion: "Ready for baseline",
    });
    expect(reviewPost.headers["Idempotency-Key"]).toBeTruthy();
    expect(reviewPost.headers["If-Match"]).toBe("3");
    expect(await screen.findByText("Ready for baseline")).toBeVisible();

    // Upload a valid attachment through the multipart boundary.
    const fileInput = screen.getByLabelText("Upload attachment");
    await user.upload(
      fileInput,
      new File(["hello"], "notes.txt", { type: "text/plain" }),
    );
    await waitFor(() => {
      expect(findCalls(server.calls, "POST", ATTACHMENTS_PATH)).toHaveLength(1);
    });
    const uploadPost = findCalls(server.calls, "POST", ATTACHMENTS_PATH)[0]!;
    expect(uploadPost.rawBody).toBeInstanceOf(FormData);
    const form = uploadPost.rawBody as FormData;
    expect(form.get("scope")).toBeNull();
    expect(form.get("scope_kind")).toBe("workspace");
    expect(form.get("tenant_id")).toBe(TEST_IDS.tenant);
    expect(form.get("workspace_id")).toBe(TEST_IDS.workspace);
    expect(form.get("project_id")).toBeNull();
    expect(form.get("requirement_id")).toBe(TEST_IDS.requirement);
    expect((form.get("file") as File).name).toBe("notes.txt");
    expect(uploadPost.headers["Idempotency-Key"]).toBeTruthy();
    expect(uploadPost.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
    expect(await screen.findByText("notes.txt")).toBeVisible();
  });

  it("renders trace envelope history with readable action, states, operator and time", async () => {
    server = installDetailServer({
      events: [
        {
          event_id: "99999999-9999-4999-8999-999999999910",
          tenant_id: TEST_IDS.tenant,
          type: "demand.requirement.transitioned",
          actor: { type: "user", id: "operator-42" },
          occurred_at: "2026-01-02T08:30:00Z",
          payload: {
            from_state: "draft",
            to_state: "clarifying",
            summary: "Moved from trace envelope",
          },
        },
        {
          event_id: "99999999-9999-4999-8999-999999999911",
          type: "future.event",
          occurred_at: "2026-01-02T09:00:00Z",
          payload: {},
        },
      ],
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const action = await screen.findByText("Requirement transitioned");
    const row = action.closest("li")!;
    expect(within(row).getByText("Draft")).toBeVisible();
    expect(within(row).getByText("Clarifying")).toBeVisible();
    expect(within(row).getByText("→")).toBeTruthy();
    expect(within(row).getByText("operator-42")).toBeVisible();
    expect(
      within(row).getByText(new Date("2026-01-02T08:30:00Z").toLocaleString()),
    ).toBeVisible();
    expect(within(row).getByText("Moved from trace envelope")).toBeVisible();
    expect(within(row).queryByText("demand.requirement.transitioned")).toBeNull();

    const unknownRow = screen.getByText("future.event").closest("li")!;
    expect(within(unknownRow).getByText("—")).toBeVisible();
  });

  it("renders localized transition note labels and a neutral fallback for unknown kinds", async () => {
    server = installDetailServer({
      notes: [
        {
          id: "99999999-9999-4999-8999-999999999905",
          requirement_id: TEST_IDS.requirement,
          kind: "transition",
          body: "Moved to handover",
          author_name: "Alice",
          created_at: "2026-01-02T04:00:00Z",
        },
        {
          id: "99999999-9999-4999-8999-999999999906",
          requirement_id: TEST_IDS.requirement,
          kind: "future_kind",
          body: "Future note",
          author_name: "Bob",
          created_at: "2026-01-02T05:00:00Z",
        },
      ],
    });
    renderDetail();

    expect(await screen.findByText("Transition note")).toBeVisible();
    expect(screen.getByText("Other")).toBeVisible();
    expect(screen.queryByText("notes.kind.transition")).toBeNull();
    expect(screen.queryByText("notes.kind.future_kind")).toBeNull();
  });

  it("rejects SVG and oversized attachments before sending a request", async () => {
    const user = userEvent.setup();
    server = installDetailServer();
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const fileInput = screen.getByLabelText("Upload attachment");

    await user.upload(
      fileInput,
      new File(["<svg xmlns='http://www.w3.org/2000/svg'/>"], "diagram.svg", {
        type: "image/svg+xml",
      }),
    );
    expect(await screen.findByText("SVG files are not accepted.")).toBeVisible();
    expect(fileInput).toHaveAttribute("aria-invalid", "true");
    expect(findCalls(server.calls, "POST", ATTACHMENTS_PATH)).toHaveLength(0);

    const huge = new File(["x"], "huge.bin", {
      type: "application/octet-stream",
    });
    Object.defineProperty(huge, "size", {
      value: COLLAB_MAX_ATTACHMENT_BYTES + 1,
    });
    await user.upload(fileInput, huge);
    expect(await screen.findByText("This file exceeds the 50 MB limit.")).toBeVisible();
    expect(findCalls(server.calls, "POST", ATTACHMENTS_PATH)).toHaveLength(0);
  });

  it("hides write entries while keeping read-only content visible without allowed actions", async () => {
    server = installDetailServer({
      requirement: { allowed_actions: [] },
      allowedActions: [],
      notes: baseNotes,
      reviews: baseReviews,
      attachments: baseAttachments,
      events: baseEvents,
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(screen.getByText("Read only")).toBeVisible();
    expect(screen.getByText("View only")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Transition" })).toBeNull();
    expect(await screen.findByText("Need more detail")).toBeVisible();
    expect(await screen.findByText("Baseline looks good")).toBeVisible();
    expect(await screen.findByText("spec.pdf")).toBeVisible();
    expect(await screen.findByText("Moved to clarifying")).toBeVisible();
    expect(screen.queryByLabelText("Message")).toBeNull();
    expect(screen.queryByLabelText("Opinion")).toBeNull();
    expect(screen.queryByLabelText("Upload attachment")).toBeNull();
    expect(screen.queryByText("Operation in progress")).toBeNull();

    await waitFor(() => {
      expect(findCalls(server.calls, "GET", NOTES_PATH)).toHaveLength(1);
      expect(findCalls(server.calls, "GET", REVIEWS_PATH)).toHaveLength(1);
      expect(findCalls(server.calls, "GET", ATTACHMENTS_PATH)).toHaveLength(1);
      expect(findCalls(server.calls, "GET", EVENTS_PATH)).toHaveLength(1);
    });
    expect(findCalls(server.calls, "GET", TEMPLATE_PATH)).toHaveLength(1);
  });

  it("shows change history unavailable when the events endpoint is not mounted", async () => {
    server = installDetailServer({
      notes: baseNotes,
      onRequest: (request) => {
        if (request.method === "GET" && request.url.pathname === EVENTS_PATH) {
          return {
            status: 404,
            body: "404 page not found\n",
            headers: { "Content-Type": "text/plain; charset=utf-8" },
          };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(
      await screen.findByText("Change history is not available yet."),
    ).toBeVisible();
    expect(screen.queryByText("Something went wrong")).toBeNull();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("shows the in-flight handover notice and locked entries on the detail page", async () => {
    server = installDetailServer({
      requirement: { handover_locked: true, in_flight: true },
      allowedActions: [],
      handovers: [
        {
          id: "77777777-7777-4777-8777-777777777771",
          scope: {
            kind: "workspace",
            tenant_id: TEST_IDS.tenant,
            workspace_id: TEST_IDS.workspace,
          },
          rev: 1,
          source_state: "clarifying",
          to_state: "done",
          status: "pending",
          remaining_receivers: [{ kind: "user", id: TEST_IDS.reviewer }],
          created_by: TEST_IDS.owner,
          created_at: "2026-01-05T00:00:00Z",
          updated_at: "2026-01-05T00:00:00Z",
          subject: { kind: "requirement", id: TEST_IDS.requirement },
          receivers: [{ kind: "user", id: TEST_IDS.reviewer }],
          receiver_decisions: [
            {
              receiver: { kind: "user", id: TEST_IDS.reviewer },
              status: "pending",
              decided_by: null,
              decided_at: null,
              reason: null,
            },
          ],
          reminds: [],
          remind_count: 0,
        },
      ],
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const notice = await screen.findByText("Handover in progress");
    const noticeBox = notice.closest(
      '[data-slot="handover-in-flight-notice"]',
    ) as HTMLElement;
    expect(noticeBox).toHaveAttribute(
      "data-handover-id",
      "77777777-7777-4777-8777-777777777771",
    );
    expect(
      within(noticeBox)
        .getByRole("link", { name: "Open handover" })
        .getAttribute("href"),
    ).toBe("/acme/handovers/77777777-7777-4777-8777-777777777771");
    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(panel).getByRole("button", { name: "Change state" })).toBeDisabled();
    expect(within(panel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
    expect(
      within(panel).getByText("Change state is locked while a handover is in flight."),
    ).toBeInTheDocument();
    expect(
      within(panel).queryByText("Baseline editing is locked while a handover is in flight."),
    ).toBeNull();
    expect(
      within(panel).queryByText("Deleting receivers is locked while a handover is in flight."),
    ).toBeNull();
    // The real server returns an empty allowed_actions list while locked; this is a
    // lock, not a missing-permission state.
    expect(
      panel.querySelector('[data-slot="handover-no-permission-hint"]'),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-workflow-no-permission-hint"]'),
    ).toBeNull();
    expect(screen.queryByText("Read only")).toBeNull();
    expect(screen.queryByText("View only")).toBeNull();
    expect(
      screen.queryByText(
        "You do not have write access to this requirement. You can still view its comments, reviews, attachments and change history.",
      ),
    ).toBeNull();
    // The legacy detail-page duplicate notifications stay removed.
    expect(screen.queryByText("Handover locked")).toBeNull();
    expect(screen.queryByText("Operation in progress")).toBeNull();
  });

  it("starts a handover from the mounted requirement detail panel and locks entries in flight", async () => {
    const user = userEvent.setup();
    const navigation = makeTestNavigationAdapter();
    const template = {
      ...TEST_TEMPLATE,
      states: [
        { code: "approved", label: "Approved", initial: true },
        { code: "closed", label: "Closed", initial: false },
      ],
      edges: [
        {
          from: "approved",
          to: "closed",
          label: null,
          required_fields: [],
          handover_required: true,
          comment_required: true,
          receiver_scope: {
            kinds: ["user"],
            user_ids: [TEST_IDS.reviewer],
          },
        },
      ],
      fields: TEST_TEMPLATE.fields.map((field) => ({
        ...field,
        required_on_transition: false,
      })),
    };
    server = installDetailServer({
      requirement: { state: "approved", handover_locked: false, in_flight: false },
      template,
    });
    renderDetail(TEST_IDS.requirement, createTestQueryClient(), navigation);

    await screen.findByText("Collaboration workbench");
    const start = await screen.findByRole("button", { name: "Start handover" });
    await waitFor(() => expect(start).toBeEnabled());
    await user.click(start);

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Comment (required)")).toHaveAttribute(
      "aria-required",
      "true",
    );
    await user.click(within(dialog).getByRole("checkbox", { name: /Bob/ }));
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    expect(
      await within(dialog).findByText(
        "A comment is required for this handover.",
      ),
    ).toBeVisible();
    expect(
      findCalls(server.calls, "POST", "/api/collab/v1/handovers"),
    ).toHaveLength(0);

    await user.type(
      within(dialog).getByLabelText("Comment (required)"),
      "Please accept this handover",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Create handover" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const notice = await screen.findByText("Handover in progress");
    const noticeBox = notice.closest(
      '[data-slot="handover-in-flight-notice"]',
    ) as HTMLElement;
    const handoverId = "77777777-7777-4777-8777-777777777777";
    expect(noticeBox).toHaveAttribute("data-handover-id", handoverId);
    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(panel).getByRole("button", { name: "Start handover" })).toBeDisabled();
    expect(within(panel).getByRole("button", { name: "Change state" })).toBeDisabled();
    expect(within(panel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
    expect(
      within(panel).getByText("Change state is locked while a handover is in flight."),
    ).toBeInTheDocument();
    expect(
      within(panel).queryByText("Baseline editing is locked while a handover is in flight."),
    ).toBeNull();
    expect(
      within(panel).queryByText("Deleting receivers is locked while a handover is in flight."),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-no-permission-hint"]'),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-workflow-no-permission-hint"]'),
    ).toBeNull();
    expect(screen.queryByText("Read only")).toBeNull();
    expect(screen.queryByText("View only")).toBeNull();

    const openLink = within(noticeBox).getByRole("link", {
      name: "Open handover",
    });
    expect(openLink).toHaveAttribute("href", `/acme/handovers/${handoverId}`);
    await user.click(openLink);
    expect(navigation.pushed).toContain(`/acme/handovers/${handoverId}`);

    const createCalls = findCalls(
      server.calls,
      "POST",
      "/api/collab/v1/handovers",
    );
    expect(createCalls).toHaveLength(1);
    expect(createCalls[0]!.body).toMatchObject({
      scope: {
        kind: "workspace",
        tenant_id: TEST_IDS.tenant,
        workspace_id: TEST_IDS.workspace,
      },
      subject: { kind: "requirement", id: TEST_IDS.requirement },
      to_state: "closed",
      receivers: [{ kind: "user", id: TEST_IDS.reviewer }],
      comment: "Please accept this handover",
    });
  });

  it("disables handover initiation and workflow entries with a reason when the host has no write permission", async () => {
    const user = userEvent.setup();
    server = installDetailServer({
      requirement: { allowed_actions: [] },
      allowedActions: [],
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(screen.getByText("Read only")).toBeVisible();
    expect(screen.getByText("View only")).toBeVisible();
    expect(
      await screen.findByText("You don't have permission to start a handover."),
    ).toBeVisible();
    expect(
      await screen.findByText(
        "You don't have permission to change workflow state or edit workflow data.",
      ),
    ).toBeVisible();
    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(within(panel).getByRole("button", { name: "Start handover" })).toBeDisabled();
    // Host handlers for baseline editing and receiver deletion are not wired in T-02b.
    const changeState = within(panel).getByRole("button", { name: "Change state" });
    expect(changeState).toBeDisabled();
    expect(changeState).toHaveAttribute(
      "aria-describedby",
      "handover-workflow-no-permission-hint",
    );
    await user.click(changeState);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Edit baseline" })).toBeNull();
    expect(within(panel).queryByRole("button", { name: "Delete receivers" })).toBeNull();
  });

  it("does not report missing permission for an archived requirement with empty allowed actions", async () => {
    server = installDetailServer({
      requirement: { archived: true },
      allowedActions: [],
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(await screen.findByText("View only")).toBeVisible();
    const panel = document.querySelector(
      '[data-slot="subject-handover-panel"]',
    ) as HTMLElement;
    expect(
      panel.querySelector('[data-slot="handover-no-permission-hint"]'),
    ).toBeNull();
    expect(
      panel.querySelector('[data-slot="handover-workflow-no-permission-hint"]'),
    ).toBeNull();
    expect(within(panel).getByRole("button", { name: "Start handover" })).toBeDisabled();
    expect(within(panel).getByRole("button", { name: "Change state" })).toBeDisabled();
  });

  it("shows a not-found state when the requirement is missing", async () => {
    server = installDetailServer({
      detailStatus: 404,
      detailBody: { code: "NOT_FOUND", message: "missing", trace_id: "t" },
    });
    renderDetail();

    expect(await screen.findByText("Requirement not found")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Transition" })).toBeNull();
  });

  it("shows an access-denied state for DENIED and HUMAN_REQUIRED responses", async () => {
    server = installDetailServer({
      detailStatus: 403,
      detailBody: { code: "DENIED", message: "nope", trace_id: "t" },
    });
    const { unmount } = renderDetail();
    expect(await screen.findByText("Access denied")).toBeVisible();
    unmount();

    server = installDetailServer({
      detailStatus: 403,
      detailBody: { code: "HUMAN_REQUIRED", message: "confirm", trace_id: "t" },
    });
    renderDetail();
    expect(await screen.findByText("Access denied")).toBeVisible();
  });

  it("mounts the split entry and linked epic list on the requirement page", async () => {
    server = installDetailServer({
      onRequest: (request) => {
        if (request.method === "GET" && request.url.pathname === "/api/collab/v1/split/options") {
          return {
            body: {
              allowed: true,
              blockers: [],
              source_rev: 3,
              baseline_id: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
              snapshot_hash: "snap-page",
              steps: [{ kind: "epic", default_agent_id: null, manual_allowed: true }],
              existing: [],
              policy_rev: 0,
            },
          };
        }
        if (request.method === "GET" && request.url.pathname === "/api/collab/v1/split/trace") {
          return {
            body: {
              nodes: [
                {
                  kind: "epic",
                  id: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
                  code: "EP-42",
                  title: "Filtering epic",
                  rev: 1,
                  status: "active",
                  url: "",
                },
              ],
              edges: [
                {
                  from: TEST_IDS.requirement,
                  to: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
                  type: "split",
                  primary: true,
                },
              ],
              progress: { value: "", updated_at: null, sync_status: "" },
              next_cursor: "",
            },
          };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    expect(await screen.findByTestId("requirement-split-section")).toBeTruthy();
    expect(await screen.findByRole("button", { name: "Create epics with AI" })).toBeEnabled();
    const item = await screen.findByTestId("requirement-epic-eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee");
    expect(within(item).getByTestId("epic-code").textContent).toBe("EP-42");
    expect(within(item).getByTestId("epic-title").textContent).toBe("Filtering epic");
    expect(within(item).getByTestId("epic-status").textContent).toBe("Active");
    expect(within(item).getByTestId("epic-source").textContent).toBe("Split");
    expect(within(item).getByTestId("epic-open")).toHaveAttribute(
      "href",
      "/acme/collab/epics/eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
    );
  });

  it("offers retry when loading the requirement fails", async () => {
    const user = userEvent.setup();
    server = installDetailServer({
      detailStatus: 500,
      detailBody: { code: "INTERNAL", message: "boom", trace_id: "t" },
    });
    renderDetail();

    expect(await screen.findByText("The server hit an unexpected error.")).toBeVisible();
    const before = findCalls(server.calls, "GET", DETAIL_PATH).length;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(findCalls(server.calls, "GET", DETAIL_PATH).length).toBeGreaterThan(before);
    });
  });
});

describe("CollabTransitionDialog", () => {
  async function openTransition() {
    const user = userEvent.setup();
    const button = await screen.findByRole("button", { name: "Transition" });
    await user.click(button);
    const dialog = await screen.findByRole("dialog");
    return { user, dialog };
  }

  it("shows only allowed targets and validates required comment, fields and receivers", async () => {
    const user = userEvent.setup();
    server = installDetailServer();
    renderDetail();

    await screen.findByText("Collaboration workbench");
    await user.click(await screen.findByRole("button", { name: "Transition" }));
    const dialog = await screen.findByRole("dialog");

    const target = within(dialog).getByLabelText("Target state") as HTMLSelectElement;
    expect(Array.from(target.options).map((option) => option.value)).toEqual([
      "",
      "reviewing",
    ]);
    const submit = within(dialog).getByRole("button", { name: "Confirm transition" });
    expect(submit).toBeDisabled();

    await user.selectOptions(target, "reviewing");
    expect(within(dialog).queryByText("Handover receivers")).toBeNull();

    await user.click(submit);
    const errors = await within(dialog).findAllByText("This field is required.");
    expect(errors.length).toBeGreaterThanOrEqual(3);
    expect(dialog.querySelector("#collab-transition-comment")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(dialog.querySelector("#collab-transition-field-level")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(dialog.querySelector("#collab-transition-field-budget")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(0);

    await user.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready for review",
    );
    await user.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await user.type(
      dialog.querySelector("#collab-transition-field-budget") as HTMLElement,
      "42",
    );
    await user.click(submit);

    await waitFor(() => {
      expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);
    });
    const post = findCalls(server.calls, "POST", TRANSITION_PATH)[0]!;
    expect(post.headers["If-Match"]).toBe("3");
    expect(post.headers["Idempotency-Key"]).toBeTruthy();
    expect(post.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
    expect(post.body).toEqual({
      to: "reviewing",
      comment: "Ready for review",
      values: { level: "p0", budget: 42 },
    });

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
    expect((await screen.findAllByText("In review")).length).toBeGreaterThan(0);
  });

  it("validates handover receivers before submitting and sends the receiver payload", async () => {
    const user = userEvent.setup();
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
    };
    server = installDetailServer({
      requirement: { state: "reviewing" },
      template,
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    await user.click(await screen.findByRole("button", { name: "Transition" }));
    const dialog = await screen.findByRole("dialog");

    const target = within(dialog).getByLabelText("Target state") as HTMLSelectElement;
    expect(Array.from(target.options).map((option) => option.value)).toEqual([
      "",
      "handing_over",
      "done",
    ]);

    await user.selectOptions(target, "handing_over");
    expect(within(dialog).getByText("Handover receivers")).toBeVisible();
    const receiverId = within(dialog).getByLabelText("Receiver ID");
    await user.type(receiverId, "not-a-uuid");
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    expect(await within(dialog).findByText("Enter a valid value.")).toBeVisible();
    expect(receiverId).toHaveAttribute("aria-invalid", "true");
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(0);

    await user.clear(receiverId);
    await user.type(receiverId, TEST_IDS.owner);
    await user.selectOptions(
      within(dialog).getByLabelText("Receiver type"),
      "user",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );

    await waitFor(() => {
      expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);
    });
    const post = findCalls(server.calls, "POST", TRANSITION_PATH)[0]!;
    expect(post.headers["If-Match"]).toBe("3");
    expect(post.body).toEqual({
      to: "handing_over",
      receivers: [{ kind: "user", id: TEST_IDS.owner }],
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
  });

  it("disables transitions while the requirement is locked or in flight", async () => {
    server = installDetailServer({
      requirement: { handover_locked: true },
    });
    const { unmount } = renderDetail();
    await screen.findByText("Collaboration workbench");
    const { dialog } = await openTransition();
    expect(within(dialog).getByText("Transition unavailable")).toBeVisible();
    expect(
      within(dialog).getByText(
        "This requirement is locked and cannot be changed right now.",
      ),
    ).toBeVisible();
    expect(within(dialog).getByLabelText("Target state")).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    ).toBeDisabled();
    unmount();

    server = installDetailServer({
      requirement: { in_flight: true },
    });
    renderDetail();
    await screen.findByText("Collaboration workbench");
    const second = await openTransition();
    expect(within(second.dialog).getByText("Transition unavailable")).toBeVisible();
    expect(within(second.dialog).getByLabelText("Target state")).toBeDisabled();
    expect(
      within(second.dialog).getByRole("button", { name: "Confirm transition" }),
    ).toBeDisabled();
  });

  it("keeps the dialog open on revision conflict and refetches on reload", async () => {
    const user = userEvent.setup();
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
    };
    server = installDetailServer({
      template,
      transitionResponse: {
        status: 409,
        body: {
          code: "REV_CONFLICT",
          message: "stale revision",
          trace_id: "t",
          retryable: true,
        },
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const before = findCalls(server.calls, "GET", DETAIL_PATH).length;
    const { dialog } = await openTransition();
    await user.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "reviewing",
    );
    await user.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready",
    );
    await user.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );

    expect(
      await within(dialog).findByText(
        "This requirement was updated by someone else. Reload and try again.",
      ),
    ).toBeVisible();
    expect(screen.getByRole("dialog")).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Reload" }));
    await waitFor(() => {
      expect(findCalls(server.calls, "GET", DETAIL_PATH).length).toBeGreaterThan(before);
    });
  });

  it("keeps the conflict notice and reload action across a background detail refresh", async () => {
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
    };
    let currentState = "draft";
    let currentRev = 1;
    let currentTitle = "Detail conflict requirement";
    server = installDetailServer({
      template,
      onRequest: (request) => {
        if (
          request.method === "GET" &&
          request.url.pathname === DETAIL_PATH
        ) {
          return {
            body: {
              data: makeRequirement({
                title: currentTitle,
                state: currentState,
                rev: currentRev,
              }),
              allowed_actions: ["update", "transition"],
              trace_id: "t-detail",
            },
          };
        }
        if (
          request.method === "POST" &&
          request.url.pathname === TRANSITION_PATH
        ) {
          if (request.headers["If-Match"] === "1") {
            return {
              status: 409,
              body: {
                code: "REV_CONFLICT",
                message: "stale revision",
                trace_id: "t",
                retryable: true,
              },
            };
          }
          const body = request.body as { to: string };
          currentState = body.to;
          currentRev += 1;
          return {
            body: {
              data: makeRequirement({
                title: currentTitle,
                state: currentState,
                rev: currentRev,
              }),
              allowed_actions: ["update", "transition"],
              trace_id: "t-transition",
            },
          };
        }
        return undefined;
      },
    });
    const { qc } = renderDetail();

    await screen.findByText("Detail conflict requirement");
    const { user: actor, dialog } = await openTransition();
    await actor.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "clarifying",
    );

    // Another client advances the requirement while the dialog still holds rev 1.
    currentState = "clarifying";
    currentRev = 2;
    currentTitle = "Detail conflict requirement updated";

    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    expect(
      await within(dialog).findByText(
        "This requirement was updated by someone else. Reload and try again.",
      ),
    ).toBeVisible();
    expect(within(dialog).getByRole("button", { name: "Reload" })).toBeVisible();
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);

    // Simulate a background detail refresh landing while the conflict is shown.
    await act(async () => {
      await qc.invalidateQueries();
    });
    expect(
      await within(dialog).findByText(/Detail conflict requirement updated/),
    ).toBeVisible();
    expect(
      within(dialog).getByText(
        "This requirement was updated by someone else. Reload and try again.",
      ),
    ).toBeVisible();
    expect(within(dialog).getByRole("button", { name: "Reload" })).toBeVisible();
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);

    await actor.click(within(dialog).getByRole("button", { name: "Reload" }));
    await waitFor(() => {
      expect(
        within(dialog).queryByText(
          "This requirement was updated by someone else. Reload and try again.",
        ),
      ).toBeNull();
    });
    expect(within(dialog).getByLabelText("Target state")).toHaveValue("");
    expect(
      within(dialog).getByText("This choice is not allowed."),
    ).toBeVisible();

    await actor.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "reviewing",
    );
    await actor.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready after reload",
    );
    await actor.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    const posts = findCalls(server.calls, "POST", TRANSITION_PATH);
    expect(posts).toHaveLength(2);
    expect(posts[0]!.headers["If-Match"]).toBe("1");
    expect(posts[1]!.headers["If-Match"]).toBe("2");
    expect(posts[1]!.body).toEqual({
      to: "reviewing",
      comment: "Ready after reload",
      values: { level: "p0" },
    });
  });

  it("restricts receiver kinds from receiver_scope and rejects out-of-scope receiver IDs", async () => {
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
      edges: TEST_TEMPLATE.edges.map((edge) =>
        edge.to === "handing_over"
          ? {
              ...edge,
              receiver_scope: {
                kinds: ["user"],
                roles: [],
                user_ids: [TEST_IDS.reviewer],
              },
            }
          : edge,
      ),
    };
    server = installDetailServer({
      requirement: { state: "reviewing" },
      template,
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const { user: actor, dialog } = await openTransition();
    const target = within(dialog).getByLabelText("Target state") as HTMLSelectElement;
    await actor.selectOptions(target, "handing_over");

    const receiverKind = within(dialog).getByLabelText(
      "Receiver type",
    ) as HTMLSelectElement;
    expect(Array.from(receiverKind.options).map((option) => option.value)).toEqual([
      "user",
    ]);
    expect(receiverKind).toBeDisabled();

    const receiverId = within(dialog).getByLabelText("Receiver ID") as HTMLInputElement;
    await actor.type(receiverId, TEST_IDS.owner);
    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    expect(
      await within(dialog).findByText(
        "This receiver is outside the allowed receiver scope for this transition.",
      ),
    ).toBeVisible();
    expect(receiverId).toHaveAttribute("aria-invalid", "true");
    expect(receiverKind).toHaveAttribute("aria-invalid", "true");
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(0);

    await actor.clear(receiverId);
    await actor.type(receiverId, TEST_IDS.reviewer);
    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    await waitFor(() => {
      expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);
    });
    const post = findCalls(server.calls, "POST", TRANSITION_PATH)[0]!;
    expect(post.headers["If-Match"]).toBe("3");
    expect(post.body).toEqual({
      to: "handing_over",
      receivers: [{ kind: "user", id: TEST_IDS.reviewer }],
    });
  });

  it("maps server INVALID_FIELD responses to highlighted controls with a generic fallback", async () => {
    let postCount = 0;
    const responses = [
      {
        field: "comment",
        message: "invalid comment",
      },
      {
        field: "values.budget",
        message: "invalid budget",
      },
      {
        field: "mystery",
        message: "invalid unknown field",
      },
    ];
    server = installDetailServer({
      onRequest: (request) => {
        if (request.method === "POST" && request.url.pathname === TRANSITION_PATH) {
          const response = responses[Math.min(postCount, responses.length - 1)]!;
          postCount += 1;
          return {
            status: 400,
            body: {
              code: "INVALID_FIELD",
              message: response.message,
              field: response.field,
              trace_id: "t-invalid",
              retryable: false,
            },
          };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const { user: actor, dialog } = await openTransition();
    await actor.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "reviewing",
    );
    await actor.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready",
    );
    await actor.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await actor.type(
      dialog.querySelector("#collab-transition-field-budget") as HTMLElement,
      "42",
    );
    const submit = within(dialog).getByRole("button", { name: "Confirm transition" });

    await actor.click(submit);
    await waitFor(() => {
      expect(dialog.querySelector("#collab-transition-comment")).toHaveAttribute(
        "aria-invalid",
        "true",
      );
    });
    expect(within(dialog).queryByText("Something went wrong")).toBeNull();
    expect(
      within(dialog).queryByText("Some fields are invalid. Check the highlighted fields."),
    ).toBeNull();

    await actor.click(submit);
    await waitFor(() => {
      expect(dialog.querySelector("#collab-transition-field-budget")).toHaveAttribute(
        "aria-invalid",
        "true",
      );
    });
    expect(dialog.querySelector("#collab-transition-comment")).not.toHaveAttribute(
      "aria-invalid",
    );
    expect(within(dialog).queryByText("Something went wrong")).toBeNull();

    await actor.click(submit);
    expect(
      await within(dialog).findByText("Something went wrong"),
    ).toBeVisible();
    expect(
      within(dialog).getByText("Some fields are invalid. Check the highlighted fields."),
    ).toBeVisible();
    expect(dialog.querySelector("#collab-transition-field-budget")).not.toHaveAttribute(
      "aria-invalid",
    );

    const posts = findCalls(server.calls, "POST", TRANSITION_PATH);
    expect(posts).toHaveLength(3);
    expect(posts.map((post) => post.headers["If-Match"])).toEqual(["3", "3", "3"]);
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it("blocks stale resubmission when reload fails after a conflict", async () => {
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
    };
    let failReload = false;
    let detailGets = 0;
    server = installDetailServer({
      template,
      onRequest: (request) => {
        if (
          request.method === "GET" &&
          request.url.pathname === DETAIL_PATH
        ) {
          detailGets += 1;
          if (failReload) {
            return {
              status: 500,
              body: {
                code: "INTERNAL",
                message: "boom",
                trace_id: "t-reload",
                retryable: true,
              },
            };
          }
        }
        if (
          request.method === "POST" &&
          request.url.pathname === TRANSITION_PATH
        ) {
          return {
            status: 409,
            body: {
              code: "REV_CONFLICT",
              message: "stale revision",
              trace_id: "t",
              retryable: true,
            },
          };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const { user: actor, dialog } = await openTransition();
    await actor.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "reviewing",
    );
    await actor.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready",
    );
    await actor.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    expect(
      await within(dialog).findByText(
        "This requirement was updated by someone else. Reload and try again.",
      ),
    ).toBeVisible();

    const beforeReload = detailGets;
    failReload = true;
    await actor.click(within(dialog).getByRole("button", { name: "Reload" }));
    expect(await within(dialog).findByText("Latest requirement not loaded")).toBeVisible();
    expect(
      within(dialog).getByText("Submitting stale data is blocked. Reload again to retry."),
    ).toBeVisible();
    expect(within(dialog).getByText("The server hit an unexpected error.")).toBeVisible();
    expect(detailGets).toBeGreaterThan(beforeReload);
    const submit = within(dialog).getByRole("button", { name: "Confirm transition" });
    expect(submit).toBeDisabled();
    fireEvent.submit(dialog.querySelector("form") as HTMLFormElement);
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);
    expect(screen.getByRole("dialog")).toBeVisible();

    failReload = false;
    await actor.click(within(dialog).getByRole("button", { name: "Reload" }));
    await waitFor(() => {
      expect(within(dialog).queryByText("Latest requirement not loaded")).toBeNull();
    });
    expect(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    ).toBeEnabled();
  });

  it("blocks stale resubmission when reload loses transition permission", async () => {
    const template = {
      ...TEST_TEMPLATE,
      fields: TEST_TEMPLATE.fields.map((field) =>
        field.key === "budget" ? { ...field, required_on_transition: false } : field,
      ),
    };
    let permissionLost = false;
    server = installDetailServer({
      template,
      onRequest: (request) => {
        if (
          request.method === "GET" &&
          request.url.pathname === DETAIL_PATH
        ) {
          const actions = permissionLost
            ? ["update"]
            : ["update", "transition"];
          return {
            body: {
              data: makeRequirement({
                state: "clarifying",
                rev: permissionLost ? 4 : 3,
                allowed_actions: actions,
              }),
              allowed_actions: actions,
              trace_id: "t-detail",
            },
          };
        }
        if (
          request.method === "POST" &&
          request.url.pathname === TRANSITION_PATH
        ) {
          return {
            status: 409,
            body: {
              code: "REV_CONFLICT",
              message: "stale revision",
              trace_id: "t",
              retryable: true,
            },
          };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const { user: actor, dialog } = await openTransition();
    await actor.selectOptions(
      within(dialog).getByLabelText("Target state"),
      "reviewing",
    );
    await actor.type(
      dialog.querySelector("#collab-transition-comment") as HTMLElement,
      "Ready",
    );
    await actor.selectOptions(
      dialog.querySelector("#collab-transition-field-level") as HTMLElement,
      "p0",
    );
    await actor.click(
      within(dialog).getByRole("button", { name: "Confirm transition" }),
    );
    expect(
      await within(dialog).findByText(
        "This requirement was updated by someone else. Reload and try again.",
      ),
    ).toBeVisible();

    permissionLost = true;
    await actor.click(within(dialog).getByRole("button", { name: "Reload" }));
    expect(await within(dialog).findByText("Transition unavailable")).toBeVisible();
    expect(
      within(dialog).getByText("You do not have permission for this action."),
    ).toBeVisible();
    const submit = within(dialog).getByRole("button", { name: "Confirm transition" });
    expect(submit).toBeDisabled();
    fireEvent.submit(dialog.querySelector("form") as HTMLFormElement);
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(1);
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it("renders the read-only development status and run summary from split traces without writing the requirement", async () => {
    const user = userEvent.setup();
    const traceNodes = [
      {
        kind: "epic",
        id: "epic-1",
        code: "EP-1",
        title: "Epic one",
        rev: null,
        status: "active",
        url: "/acme/collab/epics/epic-1",
      },
      {
        kind: "story",
        id: "story-1",
        code: "ST-1",
        title: "Story one",
        rev: null,
        status: "in_progress",
        url: "/acme/collab/stories/story-1",
      },
      {
        kind: "issue",
        id: "issue-1",
        code: "ACM-21",
        title: "Implement split policy",
        rev: null,
        status: "in_progress",
        url: "/acme/issues/ACM-21",
      },
      {
        kind: "run",
        id: "run-1",
        code: null,
        title: "Run for ACM-21",
        rev: null,
        status: "active",
        url: "/acme/runs/run-1",
      },
    ];
    let progress: Record<string, unknown> = {
      value: "done",
      updated_at: "2026-12-31T09:00:00Z",
      sync_status: "failed",
      event_id: "evt-1",
    };
    server = installDetailServer({
      requirement: { state: "in_development" },
      onRequest: (request) => {
        if (request.method === "GET" && request.url.pathname === "/api/collab/v1/split/trace") {
          return {
            body: {
              nodes: traceNodes,
              edges: [],
              progress,
              next_cursor: null,
            },
          };
        }
        if (
          request.method === "POST" &&
          request.url.pathname === "/api/collab/v1/split/events/evt-1/retry"
        ) {
          progress = {
            value: "done",
            updated_at: "2026-12-31T09:05:00Z",
            sync_status: "pending",
          };
          return { status: 202, body: { event_id: "evt-1", status: "queued" } };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const devStatus = await screen.findByTestId("split-dev-status");
    expect(within(devStatus).getByTestId("split-flow-state")).toHaveTextContent(
      "In development",
    );
    expect(within(devStatus).getByTestId("split-dev-status-value")).toHaveTextContent("Done");
    expect(within(devStatus).getByTestId("split-sync-status")).toHaveTextContent("Sync failed");
    expect(within(devStatus).getByTestId("split-run-node-epic")).toHaveTextContent("EP-1 · Epic one");
    expect(within(devStatus).getByTestId("split-run-node-story")).toHaveTextContent(
      "ST-1 · Story one",
    );

    const runSummary = await screen.findByTestId("split-run-summary");
    expect(within(runSummary).getByTestId("split-run-node-issue")).toHaveTextContent(
      "ACM-21 · Implement split policy",
    );
    expect(within(runSummary).getByTestId("split-run-node-run")).toHaveTextContent(
      "Run for ACM-21",
    );

    await user.click(within(devStatus).getByTestId("split-sync-retry"));
    expect(await screen.findByTestId("split-sync-retried")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Pending sync");
    });
    const retryCalls = findCalls(
      server.calls,
      "POST",
      "/api/collab/v1/split/events/evt-1/retry",
    );
    expect(retryCalls).toHaveLength(1);
    expect(
      Object.entries(retryCalls[0]!.headers).some(
        ([key, value]) => key.toLowerCase() === "idempotency-key" && !!value,
      ),
    ).toBe(true);
    expect(retryCalls[0]!.body).toEqual({});
    // The flow state remained unchanged and no requirement mutation was issued.
    expect(screen.getByTestId("split-flow-state")).toHaveTextContent("In development");
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(0);
    expect(
      server.calls.filter(
        (call) =>
          call.method !== "GET" &&
          call.url.pathname !== NOTES_PATH &&
          call.url.pathname !== REVIEWS_PATH &&
          call.url.pathname !== ATTACHMENTS_PATH &&
          call.url.pathname !== "/api/collab/v1/split/events/evt-1/retry",
      ),
    ).toHaveLength(0);
    for (const call of findCalls(server.calls, "GET", DETAIL_PATH)) {
      expect(call.url.pathname).toBe(DETAIL_PATH);
    }
  });

  it("refreshes the requirement cache and reports recovery when a pending projection becomes visible", async () => {
    const user = userEvent.setup();
    let progress: Record<string, unknown> = {
      value: "in_progress",
      updated_at: "2026-12-31T09:00:00Z",
      sync_status: "pending",
      event_id: "evt-1",
    };
    server = installDetailServer({
      requirement: { state: "in_development" },
      onRequest: (request) => {
        if (request.method === "GET" && request.url.pathname === "/api/collab/v1/split/trace") {
          return { body: { nodes: [], edges: [], progress, next_cursor: null } };
        }
        return undefined;
      },
    });
    renderDetail();

    await screen.findByText("Collaboration workbench");
    const devStatus = await screen.findByTestId("split-dev-status");
    expect(within(devStatus).getByTestId("split-sync-pending")).toBeVisible();
    expect(within(devStatus).getByTestId("split-dev-status-value")).toHaveTextContent(
      "In progress",
    );
    const detailCallsBefore = findCalls(server.calls, "GET", DETAIL_PATH).length;

    progress = {
      value: "done",
      updated_at: "2026-12-31T09:05:00Z",
      sync_status: "ok",
      event_id: "evt-1",
    };
    await user.click(within(devStatus).getByTestId("split-sync-refresh"));

    expect(await screen.findByTestId("split-sync-recovered")).toBeVisible();
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("Done");
    expect(screen.queryByTestId("split-sync-pending")).toBeNull();
    // Recovery refreshes the collab caches, so the requirement detail is re-read.
    await waitFor(() => {
      expect(findCalls(server.calls, "GET", DETAIL_PATH).length).toBeGreaterThan(
        detailCallsBefore,
      );
    });
    expect(findCalls(server.calls, "POST", TRANSITION_PATH)).toHaveLength(0);
  });
});
