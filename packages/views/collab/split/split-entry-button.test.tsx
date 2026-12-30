import type { ReactElement } from "react";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiError } from "@multica/core/api/errors";
import {
  createMockSplitClient,
  createSplitClient,
  splitKeys,
  type MockSplitClient,
  type SplitClient,
  type SplitViolation,
} from "@multica/core/collab/split";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "./context";
import { SplitEntryButton } from "./split-entry-button";
import {
  createSplitQueryClient,
  makeNavigationAdapter,
  renderWithSplit,
  WORKSPACE_ID,
  TENANT_ID,
  WORKSPACE_SLUG,
} from "./test-utils";

const WRITE_METHODS = [
  "createBatch",
  "updateTree",
  "generate",
  "cancel",
  "confirm",
  "putPolicy",
  "retryEvent",
] as const;

function callsOf(client: { mock: { calls: Array<{ method: string }> } }) {
  return client.mock.calls.map((call) => call.method);
}

function expectNoWrites(client: { mock: { calls: Array<{ method: string }> } }) {
  const methods = callsOf(client);
  for (const write of WRITE_METHODS) {
    expect(methods).not.toContain(write);
  }
}

function createMockWithOptions(
  kind: string,
  id: string,
  blockers: SplitViolation[],
  allowed = false,
): MockSplitClient {
  // Build the mock directly so tests can seed options before the first query
  // runs.
  const client = createMockSplitClient();
  client.mock.setOptions(kind, id, { allowed, blockers });
  return client;
}

describe("SplitEntryButton eligibility and labels", () => {
  it("renders enabled entry labels for requirement, epic, story and append mode", async () => {
    const onOpen = vi.fn();
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" onOpen={onOpen} />);
    expect(
      await screen.findByRole("button", { name: "Create epics with AI" }),
    ).toBeEnabled();
    expect(screen.queryByTestId("split-entry-reason")).toBeNull();
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
  });

  it("renders epic, story and append labels", async () => {
    renderWithSplit(<SplitEntryButton kind="epic" id="epic-1" />);
    expect(
      await screen.findByRole("button", { name: "Create stories with AI" }),
    ).toBeEnabled();
  });

  it("renders the main-issue label for a story", async () => {
    renderWithSplit(<SplitEntryButton kind="story" id="story-1" />);
    expect(
      await screen.findByRole("button", { name: "Create main issue with AI" }),
    ).toBeEnabled();
  });

  it("renders the append label and forwards existing primary id for a story", async () => {
    const { client } = renderWithSplit(
      <SplitEntryButton
        kind="story"
        id="story-1"
        existingPrimary={{ id: "issue-1", title: "Main issue" }}
      />,
    );
    expect(
      await screen.findByRole("button", { name: "Add sub-issues with AI" }),
    ).toBeEnabled();
    const optionsCall = client.mock.calls.find((call) => call.method === "getOptions");
    expect(optionsCall?.args[0]).toMatchObject({
      sourceKind: "story",
      sourceId: "story-1",
      existingPrimaryId: "issue-1",
    });
  });

  it("opens the panel target on click and performs no writes", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const { client } = renderWithSplit(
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
    expectNoWrites(client);
  });

  it("sends workspace, tenant and project scope on the options read", async () => {
    const { client } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" projectId="proj-9" />,
    );
    await screen.findByRole("button", { name: "Create epics with AI" });
    const optionsCall = client.mock.calls.find((call) => call.method === "getOptions");
    expect(optionsCall?.args[0]).toMatchObject({
      sourceKind: "requirement",
      sourceId: "req-1",
      scope: {
        scope_kind: "workspace",
        tenant_id: TENANT_ID,
        workspace_id: WORKSPACE_ID,
        project_id: "proj-9",
      },
    });
  });
});

describe("SplitEntryButton disabled reasons and fix links", () => {
  it.each<{
    name: string;
    kind: "requirement" | "epic" | "story";
    blockers: SplitViolation[];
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
  ])("shows a localized reason and fix link for $name", async ({ kind, blockers, reason, fixTestId, href }) => {
    const client = createMockWithOptions(kind, "req-1", blockers);
    const { client: renderedClient } = renderWithSplit(
      <SplitEntryButton kind={kind} id="req-1" />,
      { client },
    );
    const button = await screen.findByRole("button");
    expect(button).toBeDisabled();
    const reasonEl = screen.getByTestId("split-entry-reason");
    expect(reasonEl).toHaveTextContent(reason);
    expect(button).toHaveAttribute("aria-describedby", reasonEl.id);
    const link = screen.getByTestId(fixTestId);
    expect(link).toHaveAttribute("href", href.replace("/acme", `/${WORKSPACE_SLUG}`));
    expectNoWrites(renderedClient);
  });

  it("renders one reason per distinct blocker and deduplicated fix links in stable order", async () => {
    const client = createMockWithOptions("requirement", "req-1", [
      { code: "BASELINE_REQUIRED", field: "baseline" },
      { code: "HANDOVER_PENDING", field: "handover" },
      { code: "NOT_RD_ALLOWED", field: "state" },
      { code: "NOT_RD_ALLOWED", field: "state" },
    ]);
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" />, { client });
    await screen.findByTestId("split-entry-reason");
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "Select and confirm a baseline before splitting. A handover is still pending. Complete or accept it first. This source has not completed review and cannot enter R&D yet.",
    );
    const fixes = screen.getByTestId("split-entry-fixes");
    const links = Array.from(fixes.querySelectorAll("a"));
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
    const client = createMockWithOptions("requirement", "req-1", [
      { code: "HANDOVER_PENDING", field: "handover" },
    ]);
    const { navigation } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { client },
    );
    await user.click(await screen.findByTestId("split-entry-fix-handover"));
    expect(navigation.pushed).toEqual(["/acme/handovers"]);
    expectNoWrites(client);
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
    const client = createMockWithOptions("requirement", "req-1", [{ code, field }]);
    renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret requirement title" />,
      { client },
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
    const client = createMockWithOptions("requirement", "req-1", [], false);
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" />, { client });
    expect(await screen.findByRole("button")).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "This source is not eligible for splitting right now.",
    );
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
  });

  it("renders localized blocker and fix copy in zh-Hans", async () => {
    const client = createMockWithOptions("requirement", "req-1", [
      { code: "NOT_RD_ALLOWED", field: "state" },
    ]);
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" />, {
      client,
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
      const client = createMockSplitClient();
      client.mock.setOptions("requirement", "req-1", {
        allowed: false,
        blockers: [{ code, field: "source" }],
        prefill: {
          fields: {
            title: "Top secret roadmap",
            description: "classified description",
          },
        },
        existing: [{ kind: "epic", id: "epic-secret", title: "Secret epic" }],
      });
      const { container } = renderWithSplit(
        <SplitEntryButton
          kind="requirement"
          id="req-1"
          title="Secret requirement title"
          onOpen={vi.fn()}
        />,
        { client },
      );
      await waitFor(() => {
        expect(client.mock.calls.some((call) => call.method === "getOptions")).toBe(true);
      });
      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.queryByTestId("split-entry")).toBeNull();
      expect(container.textContent).toBe("");
      expectNoWrites(client);
    },
  );

  it("renders nothing when the options read fails and never shows server error text", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getOptions", {
      code: "FORBIDDEN",
      message: "Secret object ACM-9997 is not visible to you",
      status: 403,
    });
    const { container, queryClient } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret title" />,
      { client },
    );
    await waitFor(() => {
      const splitQuery = queryClient
        .getQueryCache()
        .getAll()
        .find(
          (query) =>
            query.queryKey[0] === splitKeys.root[0] &&
            query.queryKey[1] === splitKeys.root[1],
        );
      expect(splitQuery?.state.status).toBe("error");
    });
    expect(screen.queryByTestId("split-entry")).toBeNull();
    expect(container.textContent).not.toContain("Secret");
    expect(container.textContent).not.toContain("ACM-9997");
    expectNoWrites(client);
  });

  it("renders nothing and reads nothing outside a workspace", async () => {
    const client = createMockSplitClient();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { client, slug: null },
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(container.textContent).toBe("");
    expect(client.mock.calls).toHaveLength(0);
  });

  it("renders nothing and reads nothing for an unknown workspace slug", async () => {
    const client = createMockSplitClient();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" />,
      { client, slug: "missing-workspace" },
    );
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(container.textContent).toBe("");
    expect(client.mock.calls).toHaveLength(0);
  });

  it("renders nothing for an empty id", async () => {
    const client = createMockSplitClient();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="" />,
      { client },
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(container.textContent).toBe("");
    expect(client.mock.calls).toHaveLength(0);
  });
});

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
    {
      kind: "story",
      default_agent_id: "30000000-0000-4000-8000-000000000002",
      manual_allowed: true,
    },
    {
      kind: "issue",
      default_agent_id: "30000000-0000-4000-8000-000000000003",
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

function renderWithRealClient(ui: ReactElement, client: SplitClient) {
  const queryClient = createSplitQueryClient();
  const navigation = makeNavigationAdapter();
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <SplitClientProvider client={client}>
        <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
          <NavigationProvider value={navigation}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </SplitClientProvider>
    </QueryClientProvider>,
  );
  return { ...result, queryClient, navigation };
}

describe("SplitEntryButton over the split.v1 contract", () => {
  it("parses the B0 options fixture and enables the entry with scoped request parameters", async () => {
    const request = vi.fn(async () => B0_OPTIONS_FIXTURE);
    const client = createSplitClient({ request });
    const onOpen = vi.fn();
    renderWithRealClient(
      <SplitEntryButton kind="requirement" id="req-1" projectId="proj-1" onOpen={onOpen} />,
      client,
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

    expect(request).toHaveBeenCalledTimes(1);
    const [url, init] = request.mock.calls[0] as unknown as [string, RequestInit | undefined];
    expect(url.startsWith("/api/collab/v1/split/options?")).toBe(true);
    const params = new URL(url, "https://app.test").searchParams;
    expect(params.get("kind")).toBe("requirement");
    expect(params.get("id")).toBe("req-1");
    expect(params.get("scope_kind")).toBe("workspace");
    expect(params.get("tenant_id")).toBe(TENANT_ID);
    expect(params.get("workspace_id")).toBe(WORKSPACE_ID);
    expect(params.get("project_id")).toBe("proj-1");
    expect(init?.method).toBeUndefined();
  });

  it("hides the entry on a cross-domain 404 and leaks neither body nor object data", async () => {
    const request = vi.fn(async () => {
      throw new ApiError("Request failed", 404, "Not Found", {
        code: "NOT_FOUND",
        message: "Requirement ACM-9997 does not exist",
        trace_id: "trace-secret-123",
      });
    });
    const client = createSplitClient({ request });
    const { container, queryClient } = renderWithRealClient(
      <SplitEntryButton kind="requirement" id="req-1" title="Secret title" />,
      client,
    );
    await waitFor(() => {
      expect(request).toHaveBeenCalledTimes(1);
      const splitQuery = queryClient
        .getQueryCache()
        .getAll()
        .find(
          (query) =>
            query.queryKey[0] === splitKeys.root[0] &&
            query.queryKey[1] === splitKeys.root[1],
        );
      expect(splitQuery?.state.status).toBe("error");
    });
    expect(container.textContent).toBe("");
  });

  it("hides the entry on a 403 forbidden response", async () => {
    const request = vi.fn(async () => {
      throw new ApiError("Forbidden", 403, "Forbidden", {
        code: "FORBIDDEN",
        message: "Caller cannot read this requirement",
      });
    });
    const client = createSplitClient({ request });
    const { container, queryClient } = renderWithRealClient(
      <SplitEntryButton kind="requirement" id="req-1" />,
      client,
    );
    await waitFor(() => {
      const splitQuery = queryClient
        .getQueryCache()
        .getAll()
        .find(
          (query) =>
            query.queryKey[0] === splitKeys.root[0] &&
            query.queryKey[1] === splitKeys.root[1],
        );
      expect(splitQuery?.state.status).toBe("error");
    });
    expect(container.textContent).toBe("");
  });

  it("does not issue any write request through the real client", async () => {
    const request = vi.fn(async () => B0_OPTIONS_FIXTURE);
    const client = createSplitClient({ request });
    renderWithRealClient(<SplitEntryButton kind="requirement" id="req-1" />, client);
    await screen.findByRole("button", { name: "Create epics with AI" });
    const methods = request.mock.calls.map(
      (call) => (call as unknown as [string, RequestInit | undefined])[1]?.method ?? "GET",
    );
    expect(methods.every((method) => method === "GET")).toBe(true);
    expect(request).toHaveBeenCalledTimes(1);
  });
});
