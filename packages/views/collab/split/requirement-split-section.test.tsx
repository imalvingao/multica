// @vitest-environment jsdom

import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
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
  type SplitTrace,
} from "@multica/core/collab/split";
import type { Agent, MemberWithUser } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { RequirementSplitSection } from "./requirement-split-section";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: SPLIT_FIXTURE_IDS.user } }),
}));

const WORKSPACE_SLUG = "acme";
const REQUIREMENT_ID = SPLIT_FIXTURE_IDS.requirement;

const MEMBERS: MemberWithUser[] = [
  {
    id: "member-1",
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    user_id: SPLIT_FIXTURE_IDS.user,
    role: "member",
    created_at: "2026-01-01T00:00:00Z",
    name: "Ada Lovelace",
    email: "ada@example.test",
    avatar_url: null,
  },
];

const AGENTS: Agent[] = [
  {
    id: SPLIT_FIXTURE_IDS.agentEpic,
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    name: "Epic Bot",
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent,
];

function makeNavigationAdapter(): NavigationAdapter & { pushed: string[] } {
  const pushed: string[] = [];
  return {
    pathname: `/acme/collab/requirements/${REQUIREMENT_ID}`,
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
    request: (path: string, init?: RequestInit) => {
      if (overrideRequest) return overrideRequest(path, init);
      if (path.startsWith("/api/collab/v1/split")) {
        return server.client.request(path, init);
      }
      return Promise.reject(new Error(`unexpected request ${path}`));
    },
    listWorkspaces: async () => [
      {
        id: SPLIT_FIXTURE_IDS.workspace,
        slug: WORKSPACE_SLUG,
        name: "Acme",
        tenant_id: SPLIT_FIXTURE_IDS.tenant,
        issue_prefix: "REQ",
      },
    ],
    listMembers: async () => MEMBERS,
    listAgents: async () => AGENTS,
  } as unknown as ApiClient);
}

function renderSection(options: {
  server?: MockSplitServer;
  overrideRequest?: (path: string, init?: RequestInit) => Promise<unknown>;
  locale?: SupportedLocale;
} = {}) {
  const server = options.server ?? createSplitMockServer();
  installApi(server, options.overrideRequest);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const navigation = makeNavigationAdapter();
  const view = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
        <NavigationProvider value={navigation}>
          <RequirementSplitSection
            requirementId={REQUIREMENT_ID}
            requirementTitle="Project filtering requirement"
            scope={{ kind: "workspace", project_id: null }}
          />
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
    { locale: options.locale },
  );
  return { ...view, server, queryClient, navigation };
}

function traceWithEpics(): SplitTrace {
  return {
    nodes: [
      {
        kind: "requirement",
        id: REQUIREMENT_ID,
        code: "REQ-1",
        title: "Project filtering requirement",
        rev: 5,
        status: "in_development",
        url: `/collab/requirements/${REQUIREMENT_ID}`,
      },
      {
        kind: "epic",
        id: "epic-1",
        code: "EP-7",
        title: "Project filtering",
        rev: 1,
        status: "active",
        url: "",
      },
      {
        kind: "epic",
        id: "epic-2",
        code: "EP-8",
        title: "Manual follow-up",
        rev: 1,
        status: "done",
        url: "",
      },
    ],
    edges: [
      { from: `requirement/${REQUIREMENT_ID}`, to: "epic-1", type: "split", primary: true },
      { from: `requirement/${REQUIREMENT_ID}`, to: "epic-2", type: "manual_link", primary: false },
    ],
    progress: { value: "in_progress", updated_at: "2026-12-31T09:00:00Z", sync_status: "success" },
    next_cursor: "",
  };
}

describe("RequirementSplitSection epic list", () => {
  it("shows code, title, status, source and open link for linked epics", async () => {
    const server = createSplitMockServer();
    server.setTrace(traceWithEpics());
    const { navigation } = renderSection({ server });

    await screen.findByTestId("requirement-epic-list");
    const first = screen.getByTestId("requirement-epic-epic-1");
    expect(within(first).getByTestId("epic-code").textContent).toBe("EP-7");
    expect(within(first).getByTestId("epic-title").textContent).toBe("Project filtering");
    expect(within(first).getByTestId("epic-status").textContent).toBe("Active");
    expect(within(first).getByTestId("epic-source").textContent).toBe("Split");
    const link = within(first).getByTestId("epic-open");
    expect(link).toHaveAttribute("href", "/acme/collab/epics/epic-1");

    const second = screen.getByTestId("requirement-epic-epic-2");
    expect(within(second).getByTestId("epic-code").textContent).toBe("EP-8");
    expect(within(second).getByTestId("epic-status").textContent).toBe("Done");
    expect(within(second).getByTestId("epic-source").textContent).toBe("Linked");

    await userEvent.setup().click(link);
    expect(navigation.pushed).toEqual(["/acme/collab/epics/epic-1"]);
  });

  it("shows an empty state when no epics are linked yet", async () => {
    const server = createSplitMockServer();
    server.setTrace({ nodes: [], edges: [], progress: { value: "", updated_at: null, sync_status: "" }, next_cursor: "" });
    renderSection({ server });
    expect(await screen.findByTestId("requirement-epic-empty")).toBeTruthy();
  });

  it("renders localized copy in zh-Hans", async () => {
    const server = createSplitMockServer();
    server.setTrace(traceWithEpics());
    renderSection({ server, locale: "zh-Hans" });
    await screen.findByTestId("requirement-epic-list");
    expect(screen.getByText("已关联史诗")).toBeTruthy();
    const first = screen.getByTestId("requirement-epic-epic-1");
    expect(within(first).getByTestId("epic-status").textContent).toBe("进行中");
    expect(within(first).getByTestId("epic-source").textContent).toBe("拆分创建");
    expect(within(first).getByTestId("epic-open").textContent).toBe("打开");
  });
});

describe("RequirementSplitSection eligibility rejection (AC1)", () => {
  it.each<{ name: string; blockers: SplitBlocker[]; reason: string }>([
    {
      name: "not reviewed",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
      reason: "This source has not completed review and cannot enter R&D yet.",
    },
    {
      name: "handover not accepted",
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
      reason: "A handover is still pending. Complete or accept it first.",
    },
    {
      name: "baseline not confirmed",
      blockers: [{ code: "BASELINE_REQUIRED", field: "baseline" }],
      reason: "Select and confirm a baseline before splitting.",
    },
    {
      name: "stale baseline version",
      blockers: [{ code: "BASELINE_CHANGED", field: "baseline" }],
      reason: "The baseline changed. Review the latest baseline and try again.",
    },
  ])(
    "rejects $name with a localized reason and zero runs or creations",
    async ({ blockers, reason }) => {
      const server = createSplitMockServer();
      server.setOptions({ allowed: false, blockers });
      server.setTrace(traceWithEpics());
      renderSection({ server });

      const button = await screen.findByRole("button", { name: "Create epics with AI" });
      expect(button).toBeDisabled();
      expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(reason);
      // No batch was created and no object was written or run started.
      expect(server.requests.filter((request) => request.method !== "GET")).toHaveLength(0);
      expect(server.createdObjects()).toHaveLength(0);
      expect(server.requests.some((request) => request.method === "POST")).toBe(false);
    },
  );

  it.each(["FORBIDDEN", "NOT_FOUND"])(
    "hides the whole section on a %s blocker without leaking data",
    async (code) => {
      const server = createSplitMockServer();
      server.setOptions({ allowed: false, blockers: [{ code, field: "source" }] });
      server.setTrace(traceWithEpics());
      const { container } = renderSection({ server });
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
      expect(screen.queryByTestId("requirement-split-section")).toBeNull();
      expect(container.textContent).toBe("");
    },
  );

  it("hides the section when the options read is denied", async () => {
    const server = createSplitMockServer();
    const { container } = renderSection({
      server,
      overrideRequest: async (path) => {
        if (path.startsWith("/api/collab/v1/split")) {
          throw new ApiError("Forbidden", 403, "Forbidden", {
            code: "FORBIDDEN",
            message: "Requirement ACM-9997 is not visible",
            trace_id: "trace-secret-1",
          });
        }
        return Promise.reject(new Error("unexpected"));
      },
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(screen.queryByTestId("requirement-split-section")).toBeNull();
    expect(container.textContent).toBe("");
  });
});

describe("RequirementSplitSection split flow (AC1)", () => {
  it("opens the shared sidebar with breadcrumb and fixed baseline, creates two epics, and lists both", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({
      sourceRev: 7,
      baselineId: SPLIT_FIXTURE_IDS.baseline,
      snapshotHash: "snap-fixed-baseline",
      existing: [],
    });
    server.setTrace({ nodes: [], edges: [], progress: { value: "", updated_at: null, sync_status: "" }, next_cursor: "" });
    const { navigation, queryClient } = renderSection({ server });

    const entry = await screen.findByRole("button", { name: "Create epics with AI" });
    expect(entry).toBeEnabled();
    await user.click(entry);

    // Shared sidebar shows the fixed source breadcrumb, baseline and scope.
    const panel = await screen.findByTestId("split-sidebar-panel");
    expect(within(panel).getByText("Requirements")).toBeTruthy();
    expect(within(panel).getByText("Project filtering requirement")).toBeTruthy();
    expect(screen.getByTestId("split-baseline").textContent).toContain(
      SPLIT_FIXTURE_IDS.baseline,
    );
    expect(screen.getByTestId("split-scope").textContent).toContain("Workspace");

    // Manual start carries the fixed source rev and snapshot hash.
    await user.click(screen.getByTestId("split-start-manual"));
    await screen.findByTestId("split-tree-empty");
    const createRequest = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/batches"),
    );
    expect(createRequest?.body).toMatchObject({
      source: { kind: "requirement", id: REQUIREMENT_ID, rev: 7 },
      snapshot_hash: "snap-fixed-baseline",
      include_children: false,
    });
    expect(
      (createRequest?.body as { steps: Array<{ agent_id: string | null }> }).steps.every(
        (step) => step.agent_id === null,
      ),
    ).toBe(true);
    expect(server.createdObjects()).toHaveLength(0);

    // Build two epics in one batch.
    await user.click(screen.getByTestId("split-add-root"));
    await screen.findByTestId("split-node-e1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Epic Alpha" },
    });
    await user.click(screen.getByTestId("split-add-root"));
    await screen.findByTestId("split-node-e2");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Epic Beta" },
    });
    await screen.findByTestId("split-validation-ok");

    queryClient.setQueryData(["collab", "requirements"], { items: [] });
    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-result-e1");
    expect(screen.getByTestId("split-result-e2")).toBeTruthy();

    const confirmRequest = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/confirm"),
    );
    expect(Object.keys(confirmRequest?.body as object).sort()).toEqual([
      "snapshot_hash",
      "tree_hash",
    ]);
    expect((confirmRequest?.body as { snapshot_hash: string }).snapshot_hash).toBe(
      "snap-fixed-baseline",
    );

    const created = server.createdObjects();
    expect(created).toHaveLength(2);
    expect(created.map((item) => item.kind)).toEqual(["epic", "epic"]);
    expect(created.map((item) => item.title).sort()).toEqual(["Epic Alpha", "Epic Beta"]);

    // Both created epics are listed for lookup with code, title, status,
    // source and open link; the collab cache is refreshed.
    await waitFor(() => {
      const list = screen.getByTestId("requirement-epic-list");
      expect(within(list).getAllByTestId("epic-code").map((el) => el.textContent).sort()).toEqual(
        created.map((item) => item.code).sort(),
      );
    });
    const list = screen.getByTestId("requirement-epic-list");
    expect(list.textContent).toContain("Epic Alpha");
    expect(list.textContent).toContain("Epic Beta");
    expect(within(list).getAllByTestId("epic-status")[0]!.textContent).toBe("—");
    expect(within(list).getAllByTestId("epic-source")[0]!.textContent).toBe("Split");
    const openHrefs = within(list)
      .getAllByTestId("epic-open")
      .map((el) => el.getAttribute("href"))
      .sort();
    expect(openHrefs).toEqual(
      created.map((item) => `/acme/collab/epics/${item.id}`).sort(),
    );
    await waitFor(() => {
      expect(
        queryClient.getQueryState(["collab", "requirements"])?.isInvalidated,
      ).toBe(true);
    });

    // The result list can open the created epic detail.
    navigation.pushed.length = 0;
    await user.click(screen.getByTestId("split-open-e1"));
    expect(navigation.pushed[0]).toMatch(/^\/acme\/collab\/epics\//);

    // Once the server trace catches up, the same epics are looked up from the
    // trace without duplicating the immediately-shown committed results.
    server.setTrace({
      nodes: created.map((item) => ({
        kind: "epic",
        id: item.id,
        code: item.code,
        title: item.title,
        rev: 1,
        status: "draft",
        url: "",
      })),
      edges: created.map((item) => ({
        from: REQUIREMENT_ID,
        to: item.id,
        type: "split",
        primary: true,
      })),
      progress: { value: "", updated_at: null, sync_status: "" },
      next_cursor: "",
    });
    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: splitKeys.root });
    });
    await waitFor(() => {
      const items = within(screen.getByTestId("requirement-epic-list")).getAllByTestId(
        "epic-code",
      );
      expect(items).toHaveLength(2);
      expect(
        within(screen.getByTestId("requirement-epic-list"))
          .getAllByTestId("epic-status")
          .map((el) => el.textContent),
      ).toEqual(["Draft", "Draft"]);
    });
  });
});
