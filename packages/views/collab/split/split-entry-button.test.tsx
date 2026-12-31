import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import type { SupportedLocale } from "@multica/core/i18n";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiError } from "@multica/core/api/errors";
import type { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  splitKeys,
  type MockSplitServer,
  type SplitBlocker,
} from "@multica/core/collab/split";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitEntryButton } from "./split-entry-button";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "tester" } }),
}));

const WORKSPACE_SLUG = "acme";

function makeNavigationAdapter(): NavigationAdapter & { pushed: string[] } {
  const pushed: string[] = [];
  return {
    pathname: `/acme/issues`,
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

function installApi(
  server: MockSplitServer,
  overrideRequest?: (path: string, init?: RequestInit) => Promise<unknown>,
) {
  setApiInstance({
    request: (path: string, init?: RequestInit) =>
      overrideRequest ? overrideRequest(path, init) : server.client.request(path, init),
    listWorkspaces: async () => [
      {
        id: SPLIT_FIXTURE_IDS.workspace,
        slug: WORKSPACE_SLUG,
        name: "Acme",
        tenant_id: SPLIT_FIXTURE_IDS.tenant,
        issue_prefix: "REQ",
      },
    ],
    listMembers: async () => [],
    listAgents: async () => [],
  } as unknown as ApiClient);
}

function renderEntry(
  ui: React.ReactElement,
  options: {
    server?: MockSplitServer;
    overrideRequest?: (path: string, init?: RequestInit) => Promise<unknown>;
    slug?: string | null;
    locale?: SupportedLocale;
  } = {},
) {
  const server = options.server ?? createSplitMockServer();
  installApi(server, options.overrideRequest);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const navigation = makeNavigationAdapter();
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <WorkspaceSlugProvider slug={options.slug === undefined ? WORKSPACE_SLUG : options.slug}>
        <NavigationProvider value={navigation}>{ui}</NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
    { locale: options.locale },
  );
  return { ...result, server, queryClient, navigation };
}

function expectNoWrites(server: MockSplitServer) {
  const writes = server.requests.filter((request) => request.method !== "GET");
  expect(writes).toHaveLength(0);
  expect(server.createdObjects()).toHaveLength(0);
}

function serverWithOptions(patch: {
  allowed?: boolean;
  blockers?: SplitBlocker[];
  prefill?: unknown;
  existing?: unknown;
}) {
  const server = createSplitMockServer();
  server.setOptions(patch as never);
  return server;
}

describe("SplitEntryButton eligibility and labels", () => {
  it("renders an enabled entry for a requirement", async () => {
    const onOpen = vi.fn();
    renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" onOpen={onOpen} />,
    );
    expect(
      await screen.findByRole("button", { name: "Create epics with AI" }),
    ).toBeEnabled();
    expect(screen.queryByTestId("split-entry-reason")).toBeNull();
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
  });

  it("renders epic, story and append labels", async () => {
    renderEntry(<SplitEntryButton kind="epic" id="epic-1" />);
    expect(
      await screen.findByRole("button", { name: "Create stories with AI" }),
    ).toBeEnabled();
  });

  it("renders the main-issue label for a story", async () => {
    renderEntry(<SplitEntryButton kind="story" id="story-1" />);
    expect(
      await screen.findByRole("button", { name: "Create main issue with AI" }),
    ).toBeEnabled();
  });

  it("renders the append label and forwards the existing primary id", async () => {
    const { server } = renderEntry(
      <SplitEntryButton
        kind="story"
        id="story-1"
        existingPrimary={{ id: "issue-1", title: "Main issue" }}
      />,
    );
    expect(
      await screen.findByRole("button", { name: "Add sub-issues with AI" }),
    ).toBeEnabled();
    const optionsRequest = server.requests.find((request) =>
      request.path.startsWith("/api/collab/v1/split/options"),
    );
    expect(optionsRequest?.path).toContain("existing_primary_id=issue-1");
  });

  it("opens the panel target on click and performs no writes", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const { server } = renderEntry(
      <SplitEntryButton
        kind="requirement"
        id="req-1"
        title="Requirement one"
        code="REQ-1"
        projectId="proj-1"
        baselineId="base-1"
        onOpen={onOpen}
      />,
    );
    await user.click(await screen.findByRole("button", { name: "Create epics with AI" }));
    expect(onOpen).toHaveBeenCalledWith({
      kind: "requirement",
      id: "req-1",
      title: "Requirement one",
      code: "REQ-1",
      projectId: "proj-1",
      baselineId: "base-1",
      existingPrimary: null,
    });
    expectNoWrites(server);
  });

  it("sends kind, id, workspace, tenant and project scope on the options read", async () => {
    const { server } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" projectId="proj-9" />,
    );
    await screen.findByRole("button", { name: "Create epics with AI" });
    const optionsRequest = server.requests.find((request) =>
      request.path.startsWith("/api/collab/v1/split/options"),
    );
    const params = new URL(optionsRequest?.path ?? "", "https://app.test").searchParams;
    expect(optionsRequest?.method).toBe("GET");
    expect(params.get("kind")).toBe("requirement");
    expect(params.get("id")).toBe("req-1");
    expect(params.get("scope_kind")).toBe("project");
    expect(params.get("tenant_id")).toBe(SPLIT_FIXTURE_IDS.tenant);
    expect(params.get("workspace_id")).toBe(SPLIT_FIXTURE_IDS.workspace);
    expect(params.get("project_id")).toBe("proj-9");
  });
});

describe("SplitEntryButton disabled reasons and fix links", () => {
  it.each<{
    name: string;
    kind: "requirement" | "epic" | "story";
    blockers: SplitBlocker[];
    reason: string;
    fixTestId: string;
    href: string;
  }>([
    {
      name: "NOT_RD_ALLOWED state on a requirement",
      kind: "requirement",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
      reason: "This source has not completed review and cannot enter R&D yet.",
      fixTestId: "split-entry-fix-review",
      href: "/acme/collab/reviews?requirement_id=req-1",
    },
    {
      name: "NOT_RD_ALLOWED state on an epic",
      kind: "epic",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
      reason: "This source has not completed review and cannot enter R&D yet.",
      fixTestId: "split-entry-fix-review",
      href: "/acme/collab/reviews",
    },
    {
      name: "NOT_RD_ALLOWED template",
      kind: "requirement",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "template" }],
      reason: "This template is not open for R&D. Enable R&D on the template first.",
      fixTestId: "split-entry-fix-template",
      href: "/acme/collab/templates",
    },
    {
      name: "HANDOVER_PENDING",
      kind: "requirement",
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
      reason: "A handover is still pending. Complete or accept it first.",
      fixTestId: "split-entry-fix-handover",
      href: "/acme/handovers",
    },
    {
      name: "BASELINE_REQUIRED on a requirement",
      kind: "requirement",
      blockers: [{ code: "BASELINE_REQUIRED", field: "baseline" }],
      reason: "Select and confirm a baseline before splitting.",
      fixTestId: "split-entry-fix-baseline",
      href: "/acme/collab/baselines?requirement_id=req-1",
    },
    {
      name: "BASELINE_CHANGED on a story",
      kind: "story",
      blockers: [{ code: "BASELINE_CHANGED", field: "baseline" }],
      reason: "The baseline changed. Review the latest baseline and try again.",
      fixTestId: "split-entry-fix-baseline",
      href: "/acme/collab/baselines",
    },
  ])(
    "shows a localized reason and fix link for $name",
    async ({ kind, blockers, reason, fixTestId, href }) => {
      const server = serverWithOptions({ allowed: false, blockers });
      renderEntry(<SplitEntryButton kind={kind} id="req-1" />, { server });
      const button = await screen.findByRole("button");
      expect(button).toBeDisabled();
      const reasonEl = screen.getByTestId("split-entry-reason");
      expect(reasonEl).toHaveTextContent(reason);
      expect(button).toHaveAttribute("aria-describedby", reasonEl.id);
      const link = screen.getByTestId(fixTestId);
      expect(link).toHaveAttribute("href", href);
      expectNoWrites(server);
    },
  );

  it("renders one reason per distinct blocker and deduplicated fix links in stable order", async () => {
    const server = serverWithOptions({
      allowed: false,
      blockers: [
        { code: "BASELINE_REQUIRED", field: "baseline" },
        { code: "HANDOVER_PENDING", field: "handover" },
        { code: "NOT_RD_ALLOWED", field: "state" },
        { code: "NOT_RD_ALLOWED", field: "state" },
      ],
    });
    renderEntry(<SplitEntryButton kind="requirement" id="req-1" />, { server });
    await screen.findByTestId("split-entry-reason");
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "Select and confirm a baseline before splitting. A handover is still pending. Complete or accept it first. This source has not completed review and cannot enter R&D yet.",
    );
    const links = Array.from(
      screen.getByTestId("split-entry-fixes").querySelectorAll("a"),
    );
    expect(links.map((a) => a.getAttribute("data-testid"))).toEqual([
      "split-entry-fix-review",
      "split-entry-fix-handover",
      "split-entry-fix-baseline",
    ]);
    expect(links.map((a) => a.getAttribute("href"))).toEqual([
      "/acme/collab/reviews?requirement_id=req-1",
      "/acme/handovers",
      "/acme/collab/baselines?requirement_id=req-1",
    ]);
  });

  it("navigates through a fix link without issuing writes", async () => {
    const user = userEvent.setup();
    const server = serverWithOptions({
      allowed: false,
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
    });
    const { navigation } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { server },
    );
    await user.click(await screen.findByTestId("split-entry-fix-handover"));
    expect(navigation.pushed).toEqual(["/acme/handovers"]);
    expectNoWrites(server);
  });

  it.each<{ code: string; field: string; reason: string }>([
    {
      code: "ARCHIVED",
      field: "source",
      reason: "This source is archived and cannot be split.",
    },
    {
      code: "ROLE_UNMAPPED",
      field: "roles.owner",
      reason: "A required role has no assignee. Assign the roles before splitting.",
    },
    {
      code: "SOLUTION_REQUIRED",
      field: "solution",
      reason: "Select a solution before splitting.",
    },
    {
      code: "ALREADY_LINKED",
      field: "existing",
      reason: "This source is already linked to another item.",
    },
    {
      code: "SOME_FUTURE_CODE",
      field: "unknown",
      reason: "This source is not eligible for splitting right now.",
    },
  ])("maps $code to a localized reason without object data", async ({ code, field, reason }) => {
    const server = serverWithOptions({
      allowed: false,
      blockers: [{ code, field }],
    });
    renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret requirement title" />,
      { server },
    );
    await screen.findByTestId("split-entry-reason");
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(reason);
    expect(screen.getByRole("button")).toBeDisabled();
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
    expect(screen.getByTestId("split-entry").textContent).not.toContain(
      "Secret requirement title",
    );
  });

  it("treats allowed=false without blockers as blocked with a generic reason", async () => {
    const server = serverWithOptions({ allowed: false, blockers: [] });
    renderEntry(<SplitEntryButton kind="requirement" id="req-1" />, { server });
    expect(await screen.findByRole("button")).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "This source is not eligible for splitting right now.",
    );
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
  });

  it("renders localized blocker and fix copy in zh-Hans", async () => {
    const server = serverWithOptions({
      allowed: false,
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
    });
    renderEntry(<SplitEntryButton kind="requirement" id="req-1" />, {
      server,
      locale: "zh-Hans",
    });
    expect(
      await screen.findByRole("button", { name: "用 AI 创建史诗" }),
    ).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "该来源尚未完成评审，暂不能进入研发。",
    );
    expect(screen.getByTestId("split-entry-fix-review")).toHaveTextContent("前往评审");
  });
});

describe("SplitEntryButton hides unreadable sources without leaking", () => {
  it.each(["FORBIDDEN", "NOT_FOUND", "ROLE_FORBIDDEN"])(
    "renders nothing for a %s blocker even when payload carries object data",
    async (code) => {
      const server = serverWithOptions({
        allowed: false,
        blockers: [{ code, field: "source" }],
        prefill: {
          title: "Top secret roadmap",
          description: "classified description",
        },
        existing: [{ kind: "epic", id: "epic-secret", title: "Secret epic" }],
      });
      const { container } = renderEntry(
        <SplitEntryButton
          kind="requirement"
          id="req-1"
          title="Secret requirement title"
          onOpen={vi.fn()}
        />,
        { server },
      );
      await waitFor(() => {
        expect(
          server.requests.some((request) =>
            request.path.startsWith("/api/collab/v1/split/options"),
          ),
        ).toBe(true);
      });
      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.queryByTestId("split-entry")).toBeNull();
      expect(container.textContent).toBe("");
      expectNoWrites(server);
    },
  );

  it("renders nothing when the options read fails and never shows server error text", async () => {
    const server = createSplitMockServer();
    const { container, queryClient } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret title" />,
      {
        server,
        overrideRequest: async () => {
          throw new ApiError("Forbidden", 403, "Forbidden", {
            code: "FORBIDDEN",
            message: "Secret object ACM-9997 is not visible to you",
            trace_id: "trace-secret-123",
          });
        },
      },
    );
    await waitFor(() => {
      const splitQuery = queryClient
        .getQueryCache()
        .getAll()
        .find((query) => query.queryKey[0] === splitKeys.root[0]);
      expect(splitQuery?.state.status).toBe("error");
    });
    expect(screen.queryByTestId("split-entry")).toBeNull();
    expect(container.textContent).not.toContain("Secret");
    expect(container.textContent).not.toContain("ACM-9997");
    expect(container.textContent).not.toContain("trace-secret-123");
    expectNoWrites(server);
  });

  it("renders nothing and reads nothing outside a workspace", async () => {
    const server = createSplitMockServer();
    const { container } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { server, slug: null },
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(container.textContent).toBe("");
    expect(server.requests).toHaveLength(0);
  });

  it("renders nothing and reads nothing for an unknown workspace slug", async () => {
    const server = createSplitMockServer();
    const { container } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { server, slug: "missing-workspace" },
    );
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(container.textContent).toBe("");
    expect(server.requests).toHaveLength(0);
  });

  it("renders nothing for an empty id", async () => {
    const server = createSplitMockServer();
    const { container } = renderEntry(
      <SplitEntryButton kind="requirement" id="" />,
      { server },
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(container.textContent).toBe("");
    expect(server.requests).toHaveLength(0);
  });
});

describe("SplitEntryButton over the split.v1 contract", () => {
  it("parses the B0 options fixture and enables the entry", async () => {
    const B0_OPTIONS_FIXTURE = {
      allowed: true,
      blockers: [],
      source_rev: 5,
      baseline_id: "21000000-0000-4000-8000-000000000001",
      snapshot_hash:
        "3f7c9a2e5b1d4c8a9e6f0b2d4a8c1e7f3b5d9a0c2e4f6b8d1a3c5e7f9b0d2a4c",
      steps: [
        {
          kind: "epic",
          default_agent_id: "30000000-0000-4000-8000-000000000001",
          manual_allowed: true,
        },
      ],
      prefill: {
        title: "Project filtering requirement",
        description: "Let users narrow lists to one project",
        criteria: ["Filtering works on every list view"],
        priority: "high",
        owner: { type: "user", id: "50000000-0000-4000-8000-000000000001" },
        followers: ["50000000-0000-4000-8000-000000000002"],
        solution_refs: [],
        custom: {},
      },
      existing: [
        {
          kind: "epic",
          id: "80000000-0000-4000-8000-000000000001",
          title: "Project filtering",
        },
      ],
      policy_rev: 1,
    };
    const onOpen = vi.fn();
    const { server } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" projectId="proj-1" onOpen={onOpen} />,
      {
        overrideRequest: async () => B0_OPTIONS_FIXTURE,
      },
    );
    const button = await screen.findByRole("button", { name: "Create epics with AI" });
    expect(button).toBeEnabled();
    await userEvent.click(button);
    expect(onOpen).toHaveBeenCalledWith(
      expect.objectContaining({
        kind: "requirement",
        id: "req-1",
        projectId: "proj-1",
      }),
    );
    expectNoWrites(server);
  });

  it("hides the entry on a cross-domain 404 and leaks neither body nor object data", async () => {
    const server = createSplitMockServer();
    const { container } = renderEntry(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret title" />,
      {
        server,
        overrideRequest: async () => {
          throw new ApiError("Request failed", 404, "Not Found", {
            code: "NOT_FOUND",
            message: "Requirement ACM-9997 does not exist",
            trace_id: "trace-secret-123",
          });
        },
      },
    );
    await waitFor(() => {
      expect(screen.queryByTestId("split-entry")).toBeNull();
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByTestId("split-entry")).toBeNull();
    expect(container.textContent).toBe("");
  });

  it("does not issue any write request", async () => {
    const { server } = renderEntry(<SplitEntryButton kind="requirement" id="req-1" />);
    await screen.findByRole("button", { name: "Create epics with AI" });
    expectNoWrites(server);
    expect(server.requests.every((request) => request.method === "GET")).toBe(true);
  });
});
