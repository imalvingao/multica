import type { ReactElement } from "react";
import { screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiError } from "@multica/core/api/errors";
import {
  createMockSplitClient,
  createSplitClient,
  type SplitClient,
  type SplitTrace,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "./context";
import { SplitRunSummary } from "./split-run-summary";
import {
  createSplitQueryClient,
  makeNavigationAdapter,
  renderWithSplit,
  TENANT_ID,
  WORKSPACE_ID,
  WORKSPACE_SLUG,
} from "./test-utils";

function node(patch: Partial<SplitTraceNode>): SplitTraceNode {
  return {
    kind: "issue",
    id: "node-1",
    code: null,
    title: null,
    rev: null,
    status: null,
    url: null,
    ...patch,
  };
}

const TRACE: SplitTrace = {
  nodes: [
    node({
      kind: "epic",
      id: "epic-hidden",
      code: "EP-9",
      title: "Epic should not appear",
      url: "/acme/collab/epics/epic-hidden",
    }),
    node({
      kind: "story",
      id: "story-hidden",
      code: "ST-9",
      title: "Story should not appear",
      url: "/acme/collab/stories/story-hidden",
    }),
    node({
      kind: "issue",
      id: "issue-1",
      code: "ACM-12",
      title: "Build split policy editor",
      status: "in_progress",
      url: "/acme/issues/ACM-12",
    }),
    node({
      kind: "sub_issue",
      id: "sub-1",
      code: "ACM-13",
      title: "Add retry action",
      status: "done",
      url: "https://example.test/issues/ACM-13",
    }),
    node({
      kind: "run",
      id: "run-1",
      title: "Run for ACM-12",
      status: "active",
      url: "/acme/runs/run-1",
    }),
    node({
      kind: "issue",
      id: "issue-no-url",
      title: null,
      status: "blocked",
      url: null,
    }),
  ],
  edges: [],
  progress: { value: "in_progress", updated_at: "2026-12-31T08:00:00Z", sync_status: "ok" },
  next_cursor: null,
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

describe("SplitRunSummary", () => {
  it("lists linked issues and runs read-only with kind, status and safe links", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", TRACE);
    renderWithSplit(
      <SplitRunSummary kind="requirement" id="req-1" projectId="proj-7" />,
      { client },
    );

    const summary = await screen.findByTestId("split-run-summary");
    expect(screen.getByText("Run summary")).toBeInTheDocument();
    expect(screen.getByText("Read only")).toBeInTheDocument();
    expect(screen.getByText("Issues")).toBeInTheDocument();
    expect(screen.getByText("Runs")).toBeInTheDocument();

    const issueItems = within(summary).getAllByTestId("split-run-node-issue");
    expect(issueItems).toHaveLength(2);
    expect(issueItems[0]).toHaveTextContent("Issue");
    expect(issueItems[0]).toHaveTextContent("ACM-12 · Build split policy editor");
    expect(issueItems[0]).toHaveTextContent("In progress");
    const internalLink = within(issueItems[0]!).getByRole("link", {
      name: "ACM-12 · Build split policy editor",
    });
    expect(internalLink).toHaveAttribute("href", "/acme/issues/ACM-12");
    expect(internalLink).not.toHaveAttribute("target");

    expect(issueItems[1]).toHaveTextContent("issue-no-url");
    expect(issueItems[1]).toHaveTextContent("Blocked");
    expect(within(issueItems[1]!).queryByRole("link")).toBeNull();

    const subItem = within(summary).getByTestId("split-run-node-sub_issue");
    expect(subItem).toHaveTextContent("Sub-issue");
    expect(subItem).toHaveTextContent("ACM-13 · Add retry action");
    expect(subItem).toHaveTextContent("Done");
    const externalLink = within(subItem).getByRole("link", {
      name: "ACM-13 · Add retry action",
    });
    expect(externalLink).toHaveAttribute("href", "https://example.test/issues/ACM-13");
    expect(externalLink).toHaveAttribute("target", "_blank");
    expect(externalLink.getAttribute("rel")).toContain("noopener");
    expect(externalLink.getAttribute("rel")).toContain("noreferrer");

    const runItem = within(summary).getByTestId("split-run-node-run");
    expect(runItem).toHaveTextContent("Run");
    expect(runItem).toHaveTextContent("Run for ACM-12");
    expect(runItem).toHaveTextContent("Active");
    expect(within(runItem).getByRole("link")).toHaveAttribute("href", "/acme/runs/run-1");

    expect(summary.textContent).not.toContain("EP-9");
    expect(summary.textContent).not.toContain("ST-9");
    expect(within(summary).queryByRole("button")).toBeNull();
    expect(within(summary).queryByRole("textbox")).toBeNull();
    expect(within(summary).queryByRole("combobox")).toBeNull();

    const traceCall = client.mock.calls.find((call) => call.method === "getTrace")!;
    expect(traceCall.args[0]).toMatchObject({
      kind: "requirement",
      id: "req-1",
      scope: {
        scope_kind: "workspace",
        tenant_id: TENANT_ID,
        workspace_id: WORKSPACE_ID,
        project_id: "proj-7",
      },
    });
    expect(
      client.mock.calls.some(
        (call) => call.method !== "getTrace" && call.method !== "getOptions",
      ),
    ).toBe(false);
  });

  it("renders an empty state when the trace has no issue or run nodes", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("issue", "issue-1", { ...TRACE, nodes: TRACE.nodes.slice(0, 2) });
    renderWithSplit(<SplitRunSummary kind="issue" id="issue-1" />, { client });
    await screen.findByTestId("split-run-summary");
    expect(screen.getByText("No linked issues or runs yet.")).toBeInTheDocument();
    expect(screen.queryByTestId("split-run-summary-list")).toBeNull();
  });

  it("hides the summary when the trace is forbidden", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getTrace", {
      code: "FORBIDDEN",
      message: "Run run-secret is not visible",
      status: 403,
    });
    const { container } = renderWithSplit(
      <SplitRunSummary kind="run" id="run-secret" />,
      { client },
    );
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-run-summary")).toBeNull();
    });
    expect(container.textContent).not.toContain("run-secret");
  });

  it("localizes kind and status labels in zh-Hans", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("issue", "issue-1", TRACE);
    renderWithSplit(<SplitRunSummary kind="issue" id="issue-1" />, {
      client,
      locale: "zh-Hans",
    });
    const summary = await screen.findByTestId("split-run-summary");
    expect(screen.getByText("运行摘要", { selector: '[data-slot="card-title"]' })).toBeInTheDocument();
    expect(summary).toHaveTextContent("子 issue");
    expect(summary).toHaveTextContent("已完成");
    expect(summary).toHaveTextContent("进行中");
  });
});

describe("SplitRunSummary over the split.v1 contract", () => {
  it("reads only the split trace endpoint with the expected query parameters", async () => {
    const request = vi.fn(async () => TRACE);
    const client = createSplitClient({ request });
    renderWithRealClient(
      <SplitRunSummary kind="requirement" id="req-1" projectId="proj-1" />,
      client,
    );
    await screen.findByTestId("split-run-summary");
    expect(request).toHaveBeenCalledTimes(1);
    const [url, init] = request.mock.calls[0] as unknown as [string, RequestInit | undefined];
    expect(String(url)).toMatch(/\/api\/collab\/v1\/split\/trace\?/);
    expect(init?.method ?? "GET").toBe("GET");
    const params = new URL(String(url), "https://app.test").searchParams;
    expect(params.get("kind")).toBe("requirement");
    expect(params.get("id")).toBe("req-1");
    expect(params.get("scope_kind")).toBe("workspace");
    expect(params.get("tenant_id")).toBe(TENANT_ID);
    expect(params.get("workspace_id")).toBe(WORKSPACE_ID);
    expect(params.get("project_id")).toBe("proj-1");
  });

  it("hides the summary when the real client receives a 403", async () => {
    const request = vi.fn(async () => {
      throw new ApiError("Forbidden", 403, "Forbidden", {
        code: "DENIED",
        message: "Run run-secret is not visible",
      });
    });
    const client = createSplitClient({ request });
    const { container } = renderWithRealClient(
      <SplitRunSummary kind="run" id="run-secret" />,
      client,
    );
    await waitFor(() => {
      expect(request).toHaveBeenCalledTimes(1);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-run-summary")).toBeNull();
    });
    expect(container.textContent).not.toContain("run-secret");
  });
});
