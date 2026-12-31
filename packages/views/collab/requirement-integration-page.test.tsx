import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { setCurrentTenantId } from "@multica/core/tenant/store";
import { I18nProvider } from "@multica/core/i18n/react";
import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { getTestResources } from "../test/i18n";
import { CollabRequirementIntegrationPage } from "./requirement-integration-page";
import {
  TEST_IDS,
  TEST_TEMPLATE,
  installCollabServer,
  makeRequirement,
} from "../test/collab-harness";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: TEST_IDS.owner } }),
}));

vi.mock("@multica/core/workspace/hooks", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@multica/core/workspace/hooks")>();
  return {
    ...actual,
    useActorName: () => ({
      getActorName: () => "Tester",
      getMemberName: () => "Tester",
      getAgentName: () => "Agent",
      getSquadName: () => "Squad",
      getActorInitials: () => "T",
      getActorAvatarUrl: () => null,
      hasActor: () => true,
      isActorLoading: () => false,
    }),
  };
});

const REQ_A = TEST_IDS.requirement;
const REQ_B = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaab";

function requirementFor(id: string, title: string) {
  return makeRequirement({
    id,
    title,
    roles: [
      {
        role: "owner",
        user: TEST_IDS.owner,
        users: [TEST_IDS.owner],
        mode: null,
        name: null,
        kind: null,
      },
    ],
  });
}

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
}

function navigationAdapter(): NavigationAdapter {
  return {
    pathname: `/acme/collab/requirements/${REQ_A}`,
    searchParams: new URLSearchParams(),
    hash: "",
    push: () => {},
    replace: () => {},
    back: () => {},
    getShareableUrl: (path) => `https://app.test${path}`,
  };
}

function view(requirementId: string, queryClient: QueryClient): ReactElement {
  const resources = getTestResources("en");
  return (
    <I18nProvider locale="en" resources={resources}>
      <QueryClientProvider client={queryClient}>
        <WorkspaceSlugProvider slug="acme">
          <NavigationProvider value={navigationAdapter()}>
            <CollabRequirementIntegrationPage requirementId={requirementId} />
          </NavigationProvider>
        </WorkspaceSlugProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
}

interface ServerOptions {
  holdReviewSubmission?: boolean;
}

function installIntegrationServer(options: ServerOptions = {}) {
  const requirements = new Map([
    [REQ_A, requirementFor(REQ_A, "Collaboration workbench")],
    [REQ_B, requirementFor(REQ_B, "Second requirement")],
  ]);
  const reviews: Record<string, unknown>[] = [];
  let releaseReview: (() => void) | null = null;
  const reviewGate = options.holdReviewSubmission
    ? new Promise<void>((resolve) => {
        releaseReview = resolve;
      })
    : null;
  let reviewSequence = 0;

  const server = installCollabServer((request) => {
    const { pathname } = request.url;
    const method = request.method;

    if (method === "GET" && pathname === "/api/workspaces") {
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
            updated_at: "2026-01-05T00:00:00Z",
          },
        ],
      };
    }
    if (method === "GET" && pathname === "/api/projects") {
      return { body: { projects: [], total: 0 } };
    }
    if (
      method === "GET" &&
      pathname === `/api/workspaces/${TEST_IDS.workspace}/members`
    ) {
      return {
        body: [
          {
            id: "member-owner",
            workspace_id: TEST_IDS.workspace,
            user_id: TEST_IDS.owner,
            role: "admin",
            created_at: "2026-01-01T00:00:00Z",
            name: "Ada",
            email: "ada@example.test",
            avatar_url: null,
          },
        ],
      };
    }

    const requirementMatch = /^\/api\/collab\/v1\/requirements\/([^/]+)$/.exec(
      pathname,
    );
    if (method === "GET" && requirementMatch) {
      const requirement = requirements.get(decodeURIComponent(requirementMatch[1]!));
      if (!requirement) {
        return { status: 404, body: { code: "NOT_FOUND", message: "missing", trace_id: "t" } };
      }
      return {
        body: {
          data: requirement,
          allowed_actions: ["update", "transition", "review"],
          trace_id: "t-requirement",
        },
      };
    }

    if (method === "GET" && pathname === `/api/collab/v1/templates/${TEST_IDS.template}`) {
      return { body: { data: TEST_TEMPLATE, allowed_actions: [], trace_id: "t-template" } };
    }

    const nominationsMatch =
      /^\/api\/collab\/v1\/requirements\/([^/]+)\/nominations\/([^/]+)$/.exec(
        pathname,
      );
    if (method === "GET" && nominationsMatch) {
      return {
        body: {
          data: {
            role: decodeURIComponent(nominationsMatch[2]!),
            users: [TEST_IDS.owner],
            rev: 1,
          },
          allowed_actions: ["update"],
          trace_id: "t-nomination",
        },
      };
    }

    if (method === "GET" && pathname.endsWith("/notes")) {
      return { body: { items: [], next_cursor: null, trace_id: "t-notes" } };
    }
    if (method === "POST" && pathname.endsWith("/notes")) {
      const body = request.body as { kind: string; body: string };
      const note = {
        id: "99999999-9999-4999-8999-999999999991",
        requirement_id: REQ_A,
        kind: body.kind,
        body: body.body,
        author_name: "Tester",
        created_at: "2026-01-04T00:00:00Z",
      };
      return { body: { data: note, allowed_actions: [], trace_id: "t-note" } };
    }
    if (method === "GET" && pathname.endsWith("/reviews")) {
      return { body: { items: reviews, next_cursor: null, trace_id: "t-reviews" } };
    }
    if (method === "POST" && pathname.endsWith("/reviews")) {
      const body = request.body as { result: string; opinion: string };
      const requirementId = /requirements\/([^/]+)\/reviews$/.exec(pathname)?.[1] ?? REQ_A;
      reviewSequence += 1;
      const review = {
        id: `99999999-9999-4999-8999-99999999999${reviewSequence}`,
        requirement_id: decodeURIComponent(requirementId),
        result: body.result,
        opinion: body.opinion,
        reviewer_id: TEST_IDS.owner,
        reviewer_name: "Tester",
        created_at: "2026-01-04T00:00:00Z",
        allowed_actions: [],
      };
      reviews.push(review);
      return { body: { data: review, allowed_actions: [], trace_id: "t-review" } };
    }
    if (method === "GET" && pathname === "/api/collab/v1/attachments") {
      return { body: { items: [], next_cursor: null, trace_id: "t-attachments" } };
    }
    if (method === "GET" && pathname === "/api/collab/v1/handovers") {
      return { body: { items: [], next_cursor: "", trace_id: "t-handovers" } };
    }
    if (method === "GET" && pathname === "/api/collab/v1/events") {
      return { body: { items: [], next_cursor: null, trace_id: "t-events" } };
    }
    if (
      method === "GET" &&
      (pathname === "/api/collab/v1/baselines" ||
        pathname === "/api/collab/v1/changes")
    ) {
      return { body: { items: [], next_cursor: null, trace_id: "t-list" } };
    }
    return undefined;
  });

  if (reviewGate) {
    const baseFetch = server.fetchMock;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input));
        if (
          (init?.method ?? "GET").toUpperCase() === "POST" &&
          /\/requirements\/[^/]+\/reviews$/.test(url.pathname)
        ) {
          await reviewGate;
        }
        return baseFetch(input, init);
      }) as typeof fetch,
    );
  }

  return {
    calls: server.calls,
    releaseReview: () => releaseReview?.(),
  };
}

function activeTab(name: string) {
  return screen.getByRole("tab", { name, hidden: true });
}

function clickTab(name: string) {
  fireEvent.click(activeTab(name));
}

beforeEach(() => {
  setCurrentTenantId(TEST_IDS.tenant);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("CollabRequirementIntegrationPage draft guards", () => {
  it("guards dirty drafts across detail, workbench and roles tabs", async () => {
    const user = userEvent.setup();
    installIntegrationServer();
    const queryClient = createTestQueryClient();
    render(view(REQ_A, queryClient));

    // Detail tab: cancel keeps the draft, confirm discards it and switches.
    const message = await screen.findByLabelText("Message");
    await user.type(message, "Detail draft");
    clickTab("Workbench");
    expect(await screen.findByText("Discard unsaved changes and switch?")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(activeTab("Details")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByLabelText("Message")).toHaveValue("Detail draft");

    clickTab("Workbench");
    await user.click(await screen.findByRole("button", { name: "Discard and switch" }));
    expect(await screen.findByRole("button", { name: "New review" })).toBeVisible();
    expect(activeTab("Workbench")).toHaveAttribute("aria-selected", "true");

    // Workbench tab: a dirty review dialog blocks switching until discarded.
    await user.click(screen.getByRole("button", { name: "New review" }));
    const reviewDialog = await screen.findByRole("dialog", { name: "Submit review" });
    await user.type(within(reviewDialog).getByLabelText("Opinion"), "Workbench draft");
    clickTab("Details");
    expect(await screen.findByText("Discard unsaved changes and switch?")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(within(reviewDialog).getByLabelText("Opinion")).toHaveValue("Workbench draft");
    expect(activeTab("Workbench")).toHaveAttribute("aria-selected", "true");

    clickTab("Details");
    await user.click(await screen.findByRole("button", { name: "Discard and switch" }));
    expect(await screen.findByLabelText("Message")).toBeVisible();
    // Returning to the workbench shows an empty dialog: discard actually cleared.
    clickTab("Workbench");
    await user.click(await screen.findByRole("button", { name: "New review" }));
    const reopened = await screen.findByRole("dialog", { name: "Submit review" });
    expect(within(reopened).getByLabelText("Opinion")).toHaveValue("");
    await user.click(within(reopened).getByRole("button", { name: "Cancel" }));

    // Roles tab: a draft role row is guarded and cleared when discarded.
    clickTab("Roles");
    await user.click(await screen.findByRole("button", { name: "Add role" }));
    const roleInputs = screen.getAllByLabelText("Role");
    await user.type(roleInputs[roleInputs.length - 1]!, "approver");
    await user.keyboard("{Enter}");
    clickTab("Details");
    expect(await screen.findByText("Discard unsaved changes and switch?")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Keep editing" }));
    expect(activeTab("Roles")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("approver")).toBeInTheDocument();

    clickTab("Details");
    await user.click(await screen.findByRole("button", { name: "Discard and switch" }));
    expect(await screen.findByLabelText("Message")).toBeVisible();
    clickTab("Roles");
    await screen.findByRole("button", { name: "Add role" });
    expect(screen.getAllByLabelText("Role")).toHaveLength(1);
  });

  it("blocks repeated tab switching while a submission is pending", async () => {
    const user = userEvent.setup();
    const server = installIntegrationServer({ holdReviewSubmission: true });
    render(view(REQ_A, createTestQueryClient()));

    await screen.findByLabelText("Message");
    clickTab("Workbench");
    await user.click(await screen.findByRole("button", { name: "New review" }));
    const dialog = await screen.findByRole("dialog", { name: "Submit review" });
    await user.type(within(dialog).getByLabelText("Opinion"), "Pending opinion");
    await user.click(within(dialog).getByRole("button", { name: "Submit" }));

    await waitFor(() => {
      expect(activeTab("Details")).toBeDisabled();
      expect(activeTab("Roles")).toBeDisabled();
    });
    clickTab("Details");
    expect(screen.queryByText("Discard unsaved changes and switch?")).toBeNull();
    expect(activeTab("Workbench")).toHaveAttribute("aria-selected", "true");

    server.releaseReview();
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Submit review" })).toBeNull();
    });
    expect(await screen.findByText("Pending opinion")).toBeVisible();
    expect(activeTab("Workbench")).toHaveAttribute("aria-selected", "true");
  });

  it("resets tab and drafts without leaking them when the requirement changes", async () => {
    const user = userEvent.setup();
    installIntegrationServer();
    const queryClient = createTestQueryClient();
    const result = render(view(REQ_A, queryClient));

    await screen.findByText("Collaboration workbench");
    clickTab("Workbench");
    await user.click(await screen.findByRole("button", { name: "New review" }));
    const dialog = await screen.findByRole("dialog", { name: "Submit review" });
    await user.type(within(dialog).getByLabelText("Opinion"), "Draft for first requirement");

    result.rerender(view(REQ_B, queryClient));

    expect(await screen.findByText("Second requirement")).toBeVisible();
    expect(activeTab("Details")).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("dialog", { name: "Submit review" })).toBeNull();
    expect(screen.queryByText("Draft for first requirement")).toBeNull();
    const message = await screen.findByLabelText("Message");
    expect(message).toHaveValue("");
  });
});
