import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiClient } from "@multica/core/api/client";
import {
  CollabClient,
  CollabContractSimulator,
  workspaceScope,
} from "@multica/core/collab/t08";
import type { MemberRole, MemberWithUser } from "@multica/core/types";
import { createMockSplitClient, type SplitClient } from "@multica/core/collab/split";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "../split/context";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { CollabApiProvider } from "./api-context";
import { ActivateSolutionDialog } from "./components/activate-solution-dialog";
import { EpicDetailPage } from "./components/epic-detail-page";
import { EpicsPage } from "./components/epics-page";
import { SolutionVersionsTab } from "./components/solution-versions-tab";
import { UploadSolutionDialog } from "./components/upload-solution-dialog";

const mocks = vi.hoisted(() => ({
  members: [] as MemberWithUser[],
  agents: [] as Array<{ id: string; name: string }>,
  wsId: "ws-1",
  workspace: { id: "ws-1", tenant_id: "tenant-1" } as
    | { id: string; tenant_id?: string | null }
    | undefined,
}));

const USER_ID = "user-1";
const WS = "ws-1";
const TENANT = "tenant-1";
const REQUIREMENT_EPIC = "33333333-3333-4333-8333-333333333333";
const CONFIRMED_BASELINE = "22222222-2222-4222-8222-222222222222";
const SCOPE_NOTICE =
  "Workspace scope isn't ready yet. Wait for the workspace to finish loading, then try again.";
const INVALID_WORKSPACES = [
  ["workspace not loaded", undefined],
  ["workspace id mismatch", { id: "ws-other", tenant_id: TENANT }],
  ["workspace tenant missing", { id: WS, tenant_id: null }],
] as const;

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  const hook = (select: (s: typeof state) => unknown) => select(state);
  return {
    useAuthStore: Object.assign(hook, { getState: () => state }),
  };
});

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => mocks.wsId,
}));

vi.mock("@multica/core/workspace/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/workspace/queries")>();
  return {
    ...actual,
    memberListOptions: () => ({
      queryKey: ["members", mocks.wsId],
      queryFn: async () => mocks.members,
    }),
    agentListOptions: () => ({
      queryKey: ["agents", mocks.wsId],
      queryFn: async () => mocks.agents,
    }),
  };
});

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
    useCurrentWorkspace: () => mocks.workspace,
  };
});

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

function setRole(role: MemberRole | null) {
  mocks.members = role
    ? [
        {
          id: "m-1",
          workspace_id: WS,
          user_id: USER_ID,
          role,
          created_at: "2026-01-01T00:00:00Z",
          name: "Ada Lovelace",
          email: "ada@example.com",
          avatar_url: null,
        },
      ]
    : [];
}

function setupSim(options?: ConstructorParameters<typeof CollabContractSimulator>[0]) {
  const sim = new CollabContractSimulator(options);
  vi.stubGlobal("fetch", sim.fetch);
  const http = new ApiClient("http://sim.local");
  const client = new CollabClient(http);
  return { sim, http, client };
}

function setupDelayedUpload(options?: ConstructorParameters<typeof CollabContractSimulator>[0]) {
  const sim = new CollabContractSimulator(options);
  const baseFetch = sim.fetch;
  let uploadCalls = 0;
  let signalUploadStarted: (() => void) | null = null;
  let releaseUploadGate: (() => void) | null = null;
  const uploadStarted = new Promise<void>((resolve) => {
    signalUploadStarted = resolve;
  });
  const uploadGate = new Promise<void>((resolve) => {
    releaseUploadGate = resolve;
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
        "http://sim.local",
      );
      const method = (
        init?.method ??
        (input instanceof Request ? input.method : "GET")
      ).toUpperCase();
      if (method === "POST" && url.pathname === "/api/collab/v1/attachments") {
        uploadCalls += 1;
        signalUploadStarted?.();
        await uploadGate;
      }
      return baseFetch(input, init);
    }),
  );
  const http = new ApiClient("http://sim.local");
  const client = new CollabClient(http);
  return {
    sim,
    client,
    uploadStarted,
    releaseUpload: () => releaseUploadGate?.(),
    uploadCalls: () => uploadCalls,
  };
}

function renderPage(ui: ReactNode, client: CollabClient, splitClient?: SplitClient) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/epics",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  const renderTree = (next: ReactNode) => {
    const tree = (
      <QueryClientProvider client={qc}>
        <CollabApiProvider client={client}>
          <NavigationProvider value={adapter}>{next}</NavigationProvider>
        </CollabApiProvider>
      </QueryClientProvider>
    );
    if (!splitClient) return tree;
    return (
      <WorkspaceSlugProvider slug="acme">
        <SplitClientProvider client={splitClient}>{tree}</SplitClientProvider>
      </WorkspaceSlugProvider>
    );
  };
  const result = renderWithI18n(renderTree(ui));
  return {
    ...result,
    qc,
    rerenderPage: (next: ReactNode) => result.rerender(renderTree(next)),
  };
}

async function seedEpic(client: CollabClient, title = "结算史诗") {
  return client.createEpic({
    scope: workspaceScope(WS, TENANT),
    title,
    baseline: CONFIRMED_BASELINE,
    owner: USER_ID,
  });
}

beforeEach(() => {
  mocks.wsId = WS;
  mocks.workspace = { id: WS, tenant_id: TENANT };
  setRole("member");
  vi.mocked(toast.success).mockReset();
  vi.mocked(toast.error).mockReset();
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("EpicsPage", () => {
  it("shows the empty state and creates an epic from a confirmed baseline", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    renderPage(<EpicsPage />, client);

    expect(await screen.findByText("No epics yet")).toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "New epic" })[0]!);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Create epic")).toBeInTheDocument();

    // Submitting without a title surfaces the field error and sends nothing.
    await user.click(within(dialog).getByRole("button", { name: "Create" }));
    expect(await within(dialog).findByText("Enter a title")).toBeInTheDocument();
    expect(sim.requests.some((r) => r.method === "POST" && r.path === "/epics")).toBe(false);

    await user.type(within(dialog).getByLabelText("Title"), "支付重构史诗");
    await waitFor(() =>
      expect(within(dialog).getByRole("option", { name: /BL-001/ })).toBeInTheDocument(),
    );
    await user.selectOptions(
      within(dialog).getByLabelText("Requirement baseline"),
      CONFIRMED_BASELINE,
    );
    await user.click(within(dialog).getByRole("button", { name: "Create" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Epic created"));
    const list = await screen.findByRole("list", { name: "Epics" });
    expect(within(list).getByText("支付重构史诗")).toBeInTheDocument();
    expect(within(list).getByText("Draft")).toBeInTheDocument();
    expect(within(list).getByText(/史诗与方案版本管理/)).toBeInTheDocument();
    expect(within(list).getByText(new RegExp(`Baseline: ${CONFIRMED_BASELINE}`))).toBeInTheDocument();
    const write = sim.requests.find((r) => r.method === "POST" && r.path === "/epics");
    expect(write?.headers["idempotency-key"]).toBeTruthy();
  });

  it("filters epics by code, title or requirement and shows the no-match state", async () => {
    const user = userEvent.setup();
    const { client } = setupSim();
    await seedEpic(client, "支付重构史诗");
    await seedEpic(client, "通知中心");
    renderPage(<EpicsPage />, client);

    expect(await screen.findByText("支付重构史诗")).toBeInTheDocument();
    await user.type(screen.getByRole("textbox", { name: "Search epics by code, title, or requirement" }), "通知");
    expect(screen.getByText("通知中心")).toBeInTheDocument();
    expect(screen.queryByText("支付重构史诗")).not.toBeInTheDocument();

    await user.clear(screen.getByRole("textbox", { name: "Search epics by code, title, or requirement" }));
    await user.type(screen.getByRole("textbox", { name: "Search epics by code, title, or requirement" }), "zzz");
    expect(screen.getByText("No matching epics")).toBeInTheDocument();
  });

  it("disables creation for guests", async () => {
    setRole("guest");
    const { client } = setupSim();
    renderPage(<EpicsPage />, client);
    expect(await screen.findByText("No epics yet")).toBeInTheDocument();
    const [button] = screen.getAllByRole("button", { name: "New epic" });
    expect(button).toBeDisabled();
  });

  it("surfaces a load error and recovers on retry", async () => {
    const user = userEvent.setup();
    const sim = new CollabContractSimulator();
    let failOnce = true;
    const fetchSpy = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (failOnce) {
        failOnce = false;
        return new Response(
          JSON.stringify({ code: "INTERNAL_ERROR", message: "boom", trace_id: "t-1", retryable: true }),
          { status: 500, headers: { "Content-Type": "application/json" } },
        );
      }
      return sim.fetch(input, init);
    });
    vi.stubGlobal("fetch", fetchSpy);
    const client = new CollabClient(new ApiClient("http://sim.local"));
    renderPage(<EpicsPage />, client);

    expect(await screen.findByText("Could not load epics")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No epics yet")).toBeInTheDocument();
  });
});

describe("EpicDetailPage", () => {
  it("shows the epic, requirement, stories, stale prompts and switches to solution versions", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    const s1 = await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "首版方案",
    });
    const s2 = await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v2",
      tag: "final",
      reason: "评审修订",
    });
    await client.activateSolution(s2.id, s2.rev, "切到新版");
    sim.seedStory({
      epic: epic.id,
      title: "用户可查看历史方案",
      type: "user_story",
      solution_refs: [s1.id],
    });
    sim.seedStory({
      epic: epic.id,
      title: "使能：方案存储",
      type: "enabler_story",
      solution_refs: [],
    });

    renderPage(<EpicDetailPage epicId={epic.id} />, client);

    expect(await screen.findByRole("heading", { name: "结算史诗" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to epics" })).toHaveAttribute(
      "href",
      "/acme/collab/epics",
    );
    expect(screen.getByText("史诗与方案版本管理")).toBeInTheDocument();
    expect(screen.getByText("Baseline")).toBeInTheDocument();
    expect(screen.getByText(CONFIRMED_BASELINE)).toBeInTheDocument();
    expect(screen.getByText("User story")).toBeInTheDocument();
    expect(screen.getByText("用户可查看历史方案")).toBeInTheDocument();
    expect(screen.getByText("Enabler story")).toBeInTheDocument();
    expect(screen.getByText("No solution references")).toBeInTheDocument();

    // Stale references: the story points at a superseded product version.
    expect(screen.getByText("References to non-current versions: 2")).toBeInTheDocument();
    expect(screen.getByText("Product solution v1 (not current)")).toBeInTheDocument();
    expect(
      screen.getByText("This story references a solution version that is no longer current"),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Solution versions" }));
    expect(await screen.findByText("Version v2")).toBeInTheDocument();
    expect(screen.getByText("Version v1")).toBeInTheDocument();
    expect(screen.getByText("Current")).toBeInTheDocument();
  });

  it("mounts the split entry on the epic header and opens the split panel", async () => {
    const user = userEvent.setup();
    const { client } = setupSim();
    const epic = await seedEpic(client, "Split epic");
    const splitClient = createMockSplitClient();
    renderPage(<EpicDetailPage epicId={epic.id} />, client, splitClient);

    expect(await screen.findByRole("heading", { name: "Split epic" })).toBeInTheDocument();
    const entry = await screen.findByTestId("split-entry-button");
    expect(entry).toHaveTextContent("Create stories with AI");
    await user.click(entry);
    expect(await screen.findByTestId("split-panel")).toBeInTheDocument();
    expect(await screen.findByTestId("split-setup")).toBeInTheDocument();
    const call = splitClient.mock.calls.find((item) => item.method === "getOptions");
    expect((call!.args[0] as { sourceKind: string; sourceId: string }).sourceKind).toBe("epic");
    expect((call!.args[0] as { sourceKind: string; sourceId: string }).sourceId).toBe(epic.id);
  });

  it("shows a not-found state for a missing epic", async () => {
    const { client } = setupSim();
    renderPage(<EpicDetailPage epicId="missing" />, client);
    expect(await screen.findByText("Epic not found")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });
});

describe("SolutionVersionsTab", () => {
  async function seedTwoVersions(
    client: CollabClient,
    sim?: CollabContractSimulator,
  ) {
    const epic = await seedEpic(client);
    const s1 = await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "首版方案",
    });
    const s2 = await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v2",
      tag: "final",
      reason: "评审修订",
    });
    await client.activateSolution(s1.id, s1.rev, "启用首版");
    sim?.seedStory({ epic: epic.id, title: "故事引用首版", solution_refs: [s1.id] });
    return { epic, s1, s2 };
  }

  it("lists versions by type with current badge and enables activating another version", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const { epic } = await seedTwoVersions(client, sim);
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    expect(await screen.findByText("Version v1")).toBeInTheDocument();
    expect(screen.getByText("Version v2")).toBeInTheDocument();
    expect(screen.getByText("Total versions: 2")).toBeInTheDocument();
    expect(screen.getByText("Current")).toBeInTheDocument();
    expect(screen.getByText("首版方案")).toBeInTheDocument();
    expect(screen.getByText(/No Technical solution versions yet/)).toBeInTheDocument();
    const v1Card = screen.getByText("Version v1").closest("li")!;
    expect(within(v1Card).queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
    const v2Card = screen.getByText("Version v2").closest("li")!;
    expect(within(v2Card).getByRole("button", { name: "Archive" })).toBeInTheDocument();
    await user.click(within(v2Card).getByRole("button", { name: "Set current" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Set current" }));
    expect(await within(dialog).findByText("Enter a reason")).toBeInTheDocument();

    await user.type(within(dialog).getByLabelText("Reason"), "切换到终版");
    await user.click(within(dialog).getByRole("button", { name: "Set current" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Current version updated"));

    // Invalidation refreshes the list and epic callers; the current badge moves.
    await waitFor(() => {
      const v2After = screen.getByText("Version v2").closest("li")!;
      expect(within(v2After).getByText("Current")).toBeInTheDocument();
    });
    const v1After = screen.getByText("Version v1").closest("li")!;
    expect(within(v1After).queryByText("Current")).not.toBeInTheDocument();
    expect(within(v1After).getByText("This version is referenced but no longer current")).toBeInTheDocument();
  });

  it("uploads a solution version with an attachment and refreshes the list", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    renderPage(
      <SolutionVersionsTab epicId={epic.id} requirementId={epic.requirementId} />,
      client,
    );

    expect(await screen.findByText("No solution versions yet")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Upload version" }));
    const dialog = await screen.findByRole("dialog");

    // Validation: required fields.
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
    expect(await within(dialog).findByText("Enter a version number")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Version number"), "v1");
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
    expect(await within(dialog).findByText("Enter a tag")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Tag"), "final");
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
    expect(await within(dialog).findByText("Enter a change note")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("Change note"), "提交首版");
    await user.selectOptions(within(dialog).getByLabelText("Type"), "tech");

    // SVG attachments are rejected before any request is sent.
    const svg = new File(["<svg></svg>"], "diagram.svg", { type: "image/svg+xml" });
    await user.upload(within(dialog).getByLabelText("Attachment"), svg);
    expect(await within(dialog).findByText("SVG files are not accepted")).toBeInTheDocument();
    expect(sim.requests.some((r) => r.path === "/attachments")).toBe(false);

    // Empty attachments are rejected too.
    const empty = new File([], "empty.txt", { type: "text/plain" });
    await user.upload(within(dialog).getByLabelText("Attachment"), empty);
    expect(await within(dialog).findByText("The file is empty")).toBeInTheDocument();
    expect(sim.requests.some((r) => r.path === "/attachments")).toBe(false);

    const pdf = new File(["solution pdf"], "solution.pdf", { type: "application/pdf" });
    await user.upload(within(dialog).getByLabelText("Attachment"), pdf);
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"));
    const uploadRequest = sim.requests.find((r) => r.method === "POST" && r.path === "/attachments");
    expect(uploadRequest).toBeTruthy();
    expect(uploadRequest?.form?.get("requirement_id")).toBe(REQUIREMENT_EPIC);
    expect(uploadRequest?.form?.get("tenant_id")).toBe(TENANT);
    expect(uploadRequest?.form?.has("scope")).toBe(false);
    expect(sim.requests.some((r) => r.method === "POST" && r.path === "/solutions")).toBe(true);
    expect(await screen.findByText("Version v1")).toBeInTheDocument();
    expect(screen.getByText(/solution\.pdf/)).toBeInTheDocument();
    // Uploaded under the Technical solution section.
    const techSection = screen.getByRole("region", { name: "Technical solution" });
    expect(within(techSection).getByText("Version v1")).toBeInTheDocument();
  });

  it("archives an unreferenced version as admin and blocks referenced ones", async () => {
    const user = userEvent.setup();
    setRole("admin");
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    const referenced = await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "被故事引用",
    });
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v2",
      tag: "final",
      reason: "未引用",
    });
    sim.seedStory({ epic: epic.id, title: "故事", solution_refs: [referenced.id] });
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    const refCard = (await screen.findByText("Version v1")).closest("li")!;
    await user.click(within(refCard).getByRole("button", { name: "Archive" }));
    let dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));
    expect(
      await within(dialog).findByText("Only unreferenced draft versions can be archived."),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    await user.click(
      within(screen.getByText("Version v2").closest("li")!).getByRole("button", { name: "Archive" }),
    );
    dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Version archived"));
    await waitFor(() => expect(screen.queryByText("Version v2")).not.toBeInTheDocument());
  });

  it("shows a rev-conflict message when a version changes concurrently", async () => {
    const user = userEvent.setup();
    setRole("admin");
    const { http, client } = setupSim();
    const { epic, s2 } = await seedTwoVersions(client);
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);
    await screen.findByText("Version v2");
    // Another editor updates the draft's rev behind the loaded list.
    await http.request(`/api/collab/v1/solutions/${s2.id}`, {
      method: "PATCH",
      headers: {
        "Content-Type": "application/json",
        "Idempotency-Key": "rev-conflict-patch",
        "If-Match": String(s2.rev),
      },
      body: JSON.stringify({ tag: "edited elsewhere" }),
    });
    await user.click(
      within(screen.getByText("Version v2").closest("li")!).getByRole("button", { name: "Archive" }),
    );
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));
    expect(
      await within(dialog).findByText("This version changed since you loaded it. Refresh and try again."),
    ).toBeInTheDocument();
  });

  it("downloads an attachment through the collab client", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    const uploaded = await client.uploadAttachment(
      new File(["hello"], "solution.pdf", { type: "application/pdf" }),
      workspaceScope(WS, TENANT),
      REQUIREMENT_EPIC,
    );
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "final",
      reason: "有附件",
      file: uploaded.id,
    });
    const downloadSpy = vi.spyOn(client, "downloadAttachment");
    const createObjectURL = vi.fn(() => "blob:mock-url");
    const revokeObjectURL = vi.fn();
    const urlRecord = URL as unknown as Record<string, unknown>;
    const hadCreate = Object.prototype.hasOwnProperty.call(URL, "createObjectURL");
    const hadRevoke = Object.prototype.hasOwnProperty.call(URL, "revokeObjectURL");
    const savedCreate = urlRecord.createObjectURL;
    const savedRevoke = urlRecord.revokeObjectURL;
    urlRecord.createObjectURL = createObjectURL;
    urlRecord.revokeObjectURL = revokeObjectURL;
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    try {
      renderPage(
        <SolutionVersionsTab epicId={epic.id} requirementId={epic.requirementId} />,
        client,
      );
      const card = (await screen.findByText("Version v1")).closest("li")!;
      await user.click(within(card).getByRole("button", { name: "Download" }));
      await waitFor(() => expect(downloadSpy).toHaveBeenCalledWith(uploaded.id));
      expect(createObjectURL).toHaveBeenCalled();
      expect(clickSpy).toHaveBeenCalled();
      expect(revokeObjectURL).toHaveBeenCalled();
      expect(sim.requests.some((r) => r.path.endsWith("/download"))).toBe(true);
    } finally {
      if (hadCreate) urlRecord.createObjectURL = savedCreate;
      else delete urlRecord.createObjectURL;
      if (hadRevoke) urlRecord.revokeObjectURL = savedRevoke;
      else delete urlRecord.revokeObjectURL;
    }
  });

  it("reports a rev conflict when activating a version changed by someone else and offers reload", async () => {
    const user = userEvent.setup();
    const { client } = setupSim();
    const { epic, s2 } = await seedTwoVersions(client);
    // Someone else activates v2 after the page captured rev 1.
    await client.activateSolution(s2.id, s2.rev, "后台切换");
    const onReload = vi.fn();
    renderPage(
      <ActivateSolutionDialog
        open
        onOpenChange={() => {}}
        solution={{ ...s2 }}
        epicId={epic.id}
        onReload={onReload}
      />,
      client,
    );

    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Reason"), "切换");
    await user.click(within(dialog).getByRole("button", { name: "Set current" }));
    expect(
      await within(dialog).findByText("This version changed since you loaded it. Refresh and try again."),
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Refresh" }));
    expect(onReload).toHaveBeenCalledTimes(1);
  });

  it("disables mutation controls for guests and non-admin archive", async () => {
    setRole("guest");
    const { client } = setupSim();
    const { epic } = await seedTwoVersions(client);
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    const v2Card = (await screen.findByText("Version v2")).closest("li")!;
    expect(screen.getByRole("button", { name: "Upload version" })).toBeDisabled();
    expect(within(v2Card).getByRole("button", { name: "Set current" })).toBeDisabled();
    expect(within(v2Card).getByRole("button", { name: "Archive" })).toBeDisabled();
  });
});

describe("Collab write scope gates", () => {
  it.each(INVALID_WORKSPACES)(
    "disables epic creation with no writes when %s, then recovers",
    async (_label, workspace) => {
      mocks.workspace = workspace;
      const user = userEvent.setup();
      const { sim, client } = setupSim();
      const { rerenderPage } = renderPage(<EpicsPage />, client);

      expect(await screen.findByText("No epics yet")).toBeInTheDocument();
      expect(screen.getByText(SCOPE_NOTICE)).toBeInTheDocument();
      for (const button of screen.getAllByRole("button", { name: "New epic" })) {
        expect(button).toBeDisabled();
      }
      expect(sim.requests.filter((r) => r.method !== "GET")).toEqual([]);

      mocks.workspace = { id: WS, tenant_id: TENANT };
      rerenderPage(<EpicsPage />);
      await waitFor(() =>
        expect(screen.getAllByRole("button", { name: "New epic" })[0]).toBeEnabled(),
      );
      await user.click(screen.getAllByRole("button", { name: "New epic" })[0]!);
      const dialog = await screen.findByRole("dialog");
      await user.type(within(dialog).getByLabelText("Title"), "恢复后史诗");
      await waitFor(() =>
        expect(within(dialog).getByRole("option", { name: /BL-001/ })).toBeInTheDocument(),
      );
      await user.selectOptions(
        within(dialog).getByLabelText("Requirement baseline"),
        CONFIRMED_BASELINE,
      );
      await user.click(within(dialog).getByRole("button", { name: "Create" }));
      await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Epic created"));
      const write = sim.requests.find((r) => r.method === "POST" && r.path === "/epics");
      expect(write?.body).toMatchObject({
        scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
      });
    },
  );

  it("blocks epic creation if the write scope becomes unavailable while the dialog is open", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const { rerenderPage } = renderPage(<EpicsPage />, client);
    await screen.findByText("No epics yet");
    await user.click(screen.getAllByRole("button", { name: "New epic" })[0]!);
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Title"), "范围检查");
    await waitFor(() =>
      expect(within(dialog).getByRole("option", { name: /BL-001/ })).toBeInTheDocument(),
    );
    await user.selectOptions(
      within(dialog).getByLabelText("Requirement baseline"),
      CONFIRMED_BASELINE,
    );

    mocks.workspace = { id: WS, tenant_id: null };
    rerenderPage(<EpicsPage />);
    expect(await within(dialog).findByText(SCOPE_NOTICE)).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Create" })).toBeDisabled();
    expect(sim.requests.some((r) => r.method === "POST")).toBe(false);
  });

  it.each(INVALID_WORKSPACES)(
    "disables solution upload with no writes when %s, then recovers",
    async (_label, workspace) => {
      mocks.workspace = workspace;
      const user = userEvent.setup();
      const { sim, client } = setupSim();
      const epic = await seedEpic(client);
      const { rerenderPage } = renderPage(
        <SolutionVersionsTab epicId={epic.id} requirementId={epic.requirementId} />,
        client,
      );

      expect(await screen.findByText("No solution versions yet")).toBeInTheDocument();
      expect(screen.getByText(SCOPE_NOTICE)).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Upload version" })).toBeDisabled();
      expect(
        sim.requests.some(
          (r) =>
            r.method === "POST" && (r.path === "/attachments" || r.path === "/solutions"),
        ),
      ).toBe(false);

      mocks.workspace = { id: WS, tenant_id: TENANT };
      rerenderPage(
        <SolutionVersionsTab epicId={epic.id} requirementId={epic.requirementId} />,
      );
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Upload version" })).toBeEnabled(),
      );
      await user.click(screen.getByRole("button", { name: "Upload version" }));
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).queryByText(SCOPE_NOTICE)).not.toBeInTheDocument();
      await user.type(within(dialog).getByLabelText("Version number"), "v1");
      await user.type(within(dialog).getByLabelText("Tag"), "final");
      await user.type(within(dialog).getByLabelText("Change note"), "首版");
      const pdf = new File(["solution pdf"], "solution.pdf", { type: "application/pdf" });
      await user.upload(within(dialog).getByLabelText("Attachment"), pdf);
      await user.click(within(dialog).getByRole("button", { name: "Upload" }));
      await waitFor(
        () => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"),
        { timeout: 3000 },
      );

      const uploadRequest = sim.requests.find(
        (r) => r.method === "POST" && r.path === "/attachments",
      );
      expect(uploadRequest?.form?.get("tenant_id")).toBe(TENANT);
      const create = sim.requests.find((r) => r.method === "POST" && r.path === "/solutions");
      expect(create?.body).toMatchObject({
        scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
      });
      expect(await screen.findByText("Version v1")).toBeInTheDocument();
    },
  );

  it("blocks the upload dialog when the write scope becomes unavailable while it is open, then recovers", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    const dialogProps = {
      open: true,
      onOpenChange: () => {},
      epicId: epic.id,
      requirementId: epic.requirementId,
      defaultType: "tech" as const,
    };
    const { rerenderPage } = renderPage(<UploadSolutionDialog {...dialogProps} />, client);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Type")).toHaveValue("tech");
    await user.type(within(dialog).getByLabelText("Version number"), "v1");
    await user.type(within(dialog).getByLabelText("Tag"), "final");
    await user.type(within(dialog).getByLabelText("Change note"), "技术首版");
    const pdf = new File(["solution pdf"], "solution.pdf", { type: "application/pdf" });
    await user.upload(within(dialog).getByLabelText("Attachment"), pdf);

    mocks.workspace = undefined;
    rerenderPage(<UploadSolutionDialog {...dialogProps} />);
    expect(await within(dialog).findByText(SCOPE_NOTICE)).toBeInTheDocument();
    const submit = within(dialog).getByRole("button", { name: "Upload" });
    expect(submit).toBeDisabled();
    await user.click(submit);
    expect(
      sim.requests.some(
        (r) =>
          r.method === "POST" && (r.path === "/attachments" || r.path === "/solutions"),
      ),
    ).toBe(false);

    mocks.workspace = { id: WS, tenant_id: TENANT };
    rerenderPage(<UploadSolutionDialog {...dialogProps} />);
    await waitFor(() =>
      expect(within(dialog).getByRole("button", { name: "Upload" })).toBeEnabled(),
    );
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
    await waitFor(
      () => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"),
      { timeout: 3000 },
    );
    const uploadRequest = sim.requests.find(
      (r) => r.method === "POST" && r.path === "/attachments",
    );
    expect(uploadRequest?.form?.get("tenant_id")).toBe(TENANT);
    const create = sim.requests.find((r) => r.method === "POST" && r.path === "/solutions");
    expect(create?.body).toMatchObject({
      scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
      type: "tech",
    });
  });
});

describe("Collab archived epic and permission edges", () => {
  it("shows an archived epic detail and blocks uploads with no write requests", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    await client.archiveEpic(epic.id, epic.rev);
    const writesBefore = sim.requests.filter((r) => r.method !== "GET").length;

    renderPage(<EpicDetailPage epicId={epic.id} />, client);

    expect(await screen.findByRole("heading", { name: "结算史诗" })).toBeInTheDocument();
    expect(screen.getByText("Archived")).toBeInTheDocument();
    expect(screen.getByText(CONFIRMED_BASELINE)).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Solution versions" }));
    const upload = await screen.findByRole("button", { name: "Upload version" });
    expect(upload).toBeDisabled();
    expect(
      screen.getByText("This epic is archived, so new solution versions can't be uploaded."),
    ).toBeInTheDocument();
    await user.click(upload);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(sim.requests.filter((r) => r.method !== "GET").length).toBe(writesBefore);
  });

  it("disables type-group upload entry points when the parent epic is archived", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "产品首版",
    });
    const writesBefore = sim.requests.filter((r) => r.method !== "GET").length;
    renderPage(<SolutionVersionsTab epicId={epic.id} epicArchived />, client);

    expect(await screen.findByText("Version v1")).toBeInTheDocument();
    const region = screen.getByRole("region", { name: "Product solution" });
    const groupUpload = within(region).getByRole("button", {
      name: "Upload Product solution",
    });
    const topUpload = screen.getByRole("button", { name: "Upload version" });
    expect(groupUpload).toBeDisabled();
    expect(topUpload).toBeDisabled();
    expect(
      screen.getByText("This epic is archived, so new solution versions can't be uploaded."),
    ).toBeInTheDocument();
    await user.click(groupUpload);
    await user.click(topUpload);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(sim.requests.filter((r) => r.method !== "GET").length).toBe(writesBefore);
  });

  it("denies admin actions when the solutions list carries explicit empty allowed_actions", async () => {
    setRole("admin");
    const user = userEvent.setup();
    const sim = new CollabContractSimulator();
    const realFetch = sim.fetch;
    const wrappedFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const res = await realFetch(input, init);
      const url = new URL(
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
        "http://sim.local",
      );
      const method = (
        init?.method ??
        (input instanceof Request ? input.method : "GET")
      ).toUpperCase();
      if (method === "GET" && url.pathname === "/api/collab/v1/solutions") {
        const json = (await res.json()) as { items: Record<string, unknown>[] };
        json.items = json.items.map((item) => ({ ...item, allowed_actions: [] }));
        return new Response(JSON.stringify(json), {
          status: res.status,
          headers: { "Content-Type": "application/json" },
        });
      }
      return res;
    });
    vi.stubGlobal("fetch", wrappedFetch);
    const client = new CollabClient(new ApiClient("http://sim.local"));
    const epic = await seedEpic(client);
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "草稿",
    });
    const writesBefore = sim.requests.filter((r) => r.method !== "GET").length;
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    const card = (await screen.findByText("Version v1")).closest("li")!;
    const activate = within(card).getByRole("button", { name: "Set current" });
    const archive = within(card).getByRole("button", { name: "Archive" });
    expect(activate).toBeDisabled();
    expect(archive).toBeDisabled();
    await user.click(activate);
    await user.click(archive);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(sim.requests.filter((r) => r.method !== "GET").length).toBe(writesBefore);
  });

  it("uses role defaults when solution list items omit allowed_actions", async () => {
    setRole("member");
    const { client } = setupSim();
    const epic = await seedEpic(client);
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "v1",
      tag: "draft",
      reason: "草稿",
    });
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    const card = (await screen.findByText("Version v1")).closest("li")!;
    expect(within(card).getByRole("button", { name: "Set current" })).toBeEnabled();
    expect(within(card).getByRole("button", { name: "Archive" })).toBeDisabled();
  });

  it("hides archive when activation fields or archived_at are set on a draft-looking version", async () => {
    setRole("admin");
    const sim = new CollabContractSimulator();
    const realFetch = sim.fetch;
    vi.stubGlobal("fetch", sim.fetch);
    const client = new CollabClient(new ApiClient("http://sim.local"));
    const epic = await seedEpic(client);
    for (const no of ["by", "reason", "archivedAt", "clean"]) {
      await client.createSolution({
        scope: workspaceScope(WS, TENANT),
        epic: epic.id,
        type: "product",
        no,
        tag: "draft",
        reason: "草稿",
      });
    }
    const overrides: Record<string, Record<string, unknown>> = {
      by: { activated_by: "user-1", activation_reason: null, activated_at: null },
      reason: { activated_by: null, activation_reason: "曾启用", activated_at: null },
      archivedAt: { archived_at: "2026-01-01T00:00:00Z" },
    };
    const wrappedFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const res = await realFetch(input, init);
      const url = new URL(
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url,
        "http://sim.local",
      );
      const method = (
        init?.method ??
        (input instanceof Request ? input.method : "GET")
      ).toUpperCase();
      if (method === "GET" && url.pathname === "/api/collab/v1/solutions") {
        const json = (await res.json()) as { items: Record<string, unknown>[] };
        json.items = json.items.map((item) => {
          const override = overrides[String(item.no)];
          return override ? { ...item, ...override } : item;
        });
        return new Response(JSON.stringify(json), {
          status: res.status,
          headers: { "Content-Type": "application/json" },
        });
      }
      return res;
    });
    vi.stubGlobal("fetch", wrappedFetch);
    renderPage(<SolutionVersionsTab epicId={epic.id} />, client);

    for (const no of ["by", "reason", "archivedAt"]) {
      const card = (await screen.findByText(`Version ${no}`)).closest("li")!;
      expect(within(card).queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
    }
    const cleanCard = screen.getByText("Version clean").closest("li")!;
    expect(within(cleanCard).getByRole("button", { name: "Archive" })).toBeInTheDocument();
  });

  it("syncs the upload type when opened from the technical group and creates a tech solution", async () => {
    const user = userEvent.setup();
    const { sim, client } = setupSim();
    const epic = await seedEpic(client);
    await client.createSolution({
      scope: workspaceScope(WS, TENANT),
      epic: epic.id,
      type: "product",
      no: "p1",
      tag: "draft",
      reason: "产品首版",
    });
    renderPage(
      <SolutionVersionsTab epicId={epic.id} requirementId={epic.requirementId} />,
      client,
    );

    expect(await screen.findByText("Version p1")).toBeInTheDocument();
    const techSection = screen.getByRole("region", { name: "Technical solution" });
    await user.click(
      within(techSection).getByRole("button", { name: "Upload Technical solution" }),
    );
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Type")).toHaveValue("tech");
    await user.type(within(dialog).getByLabelText("Version number"), "t1");
    await user.type(within(dialog).getByLabelText("Tag"), "final");
    await user.type(within(dialog).getByLabelText("Change note"), "技术首版");
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"));

    const create = sim.requests
      .filter((r) => r.method === "POST" && r.path === "/solutions")
      .at(-1);
    expect(create?.body).toMatchObject({ type: "tech", no: "t1" });
    const techRegion = screen.getByRole("region", { name: "Technical solution" });
    expect(await within(techRegion).findByText("Version t1")).toBeInTheDocument();
  });
});

describe("Collab delayed upload context revalidation (C02-M)", () => {
  const ARCHIVED_NOTICE =
    "This epic is archived, so new solution versions can't be uploaded.";

  async function fillAndSubmitUpload(
    user: ReturnType<typeof userEvent.setup>,
    dialog: HTMLElement,
    note: string,
  ) {
    await user.type(within(dialog).getByLabelText("Version number"), "v1");
    await user.type(within(dialog).getByLabelText("Tag"), "final");
    await user.type(within(dialog).getByLabelText("Change note"), note);
    const pdf = new File(["solution pdf"], "solution.pdf", { type: "application/pdf" });
    await user.upload(within(dialog).getByLabelText("Attachment"), pdf);
    await user.click(within(dialog).getByRole("button", { name: "Upload" }));
  }

  it("aborts solution creation when a workspace switch unmounts the dialog during upload", async () => {
    const user = userEvent.setup();
    const { sim, client, uploadStarted, releaseUpload, uploadCalls } =
      setupDelayedUpload();
    const epic = await seedEpic(client);
    const { rerenderPage } = renderPage(<EpicDetailPage epicId={epic.id} />, client);
    expect(await screen.findByRole("heading", { name: "结算史诗" })).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Solution versions" }));
    expect(await screen.findByText("No solution versions yet")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Upload version" }));
    const dialog = await screen.findByRole("dialog");
    await fillAndSubmitUpload(user, dialog, "切换工作区");
    await uploadStarted;
    expect(uploadCalls()).toBe(1);

    mocks.wsId = "ws-2";
    mocks.workspace = { id: "ws-2", tenant_id: "tenant-2" };
    rerenderPage(<EpicDetailPage epicId={epic.id} />);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    releaseUpload();
    await waitFor(() =>
      expect(
        sim.requests.filter((r) => r.method === "POST" && r.path === "/attachments"),
      ).toHaveLength(1),
    );
    await new Promise((resolve) => setTimeout(resolve, 25));
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/solutions"),
    ).toEqual([]);
    expect(toast.success).not.toHaveBeenCalledWith("Solution version uploaded");
  });

  it("aborts solution creation when the tenant changes in the same workspace during upload", async () => {
    const user = userEvent.setup();
    const { sim, client, uploadStarted, releaseUpload, uploadCalls } =
      setupDelayedUpload();
    const epic = await seedEpic(client);
    const dialogProps = {
      open: true,
      onOpenChange: () => {},
      epicId: epic.id,
      requirementId: epic.requirementId,
    };
    const { rerenderPage } = renderPage(<UploadSolutionDialog {...dialogProps} />, client);
    const dialog = await screen.findByRole("dialog");
    await fillAndSubmitUpload(user, dialog, "租户变更");
    await uploadStarted;
    expect(uploadCalls()).toBe(1);

    mocks.workspace = { id: WS, tenant_id: "tenant-2" };
    rerenderPage(<UploadSolutionDialog {...dialogProps} />);
    releaseUpload();

    const alert = await within(dialog).findByRole("alert");
    expect(alert).toHaveTextContent(SCOPE_NOTICE);
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/attachments"),
    ).toHaveLength(1);
    const uploadRequest = sim.requests.find(
      (r) => r.method === "POST" && r.path === "/attachments",
    );
    expect(uploadRequest?.form?.get("tenant_id")).toBe(TENANT);
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/solutions"),
    ).toEqual([]);
  });

  it("aborts solution creation when the parent epic detail refreshes as archived during upload", async () => {
    const user = userEvent.setup();
    const { sim, client, uploadStarted, releaseUpload, uploadCalls } =
      setupDelayedUpload();
    const epic = await seedEpic(client);
    const { qc } = renderPage(<EpicDetailPage epicId={epic.id} />, client);
    expect(await screen.findByRole("heading", { name: "结算史诗" })).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: "Solution versions" }));
    expect(await screen.findByText("No solution versions yet")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Upload version" }));
    const dialog = await screen.findByRole("dialog");
    await fillAndSubmitUpload(user, dialog, "父史诗归档");
    await uploadStarted;
    expect(uploadCalls()).toBe(1);

    await client.archiveEpic(epic.id, epic.rev);
    await act(async () => {
      await qc.refetchQueries({ queryKey: ["collab"] });
    });
    expect(await screen.findByText("Archived")).toBeInTheDocument();
    expect(within(dialog).getByText(ARCHIVED_NOTICE)).toBeInTheDocument();
    releaseUpload();

    const alert = await within(dialog).findByRole("alert");
    expect(alert).toHaveTextContent(ARCHIVED_NOTICE);
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/attachments"),
    ).toHaveLength(1);
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/solutions"),
    ).toEqual([]);
    expect(toast.success).not.toHaveBeenCalledWith("Solution version uploaded");
  });

  it("creates the solution exactly once when the upload context stays stable", async () => {
    const user = userEvent.setup();
    const { sim, client, uploadStarted, releaseUpload, uploadCalls } =
      setupDelayedUpload();
    const epic = await seedEpic(client);
    renderPage(
      <UploadSolutionDialog
        open
        onOpenChange={() => {}}
        epicId={epic.id}
        requirementId={epic.requirementId}
      />,
      client,
    );
    const dialog = await screen.findByRole("dialog");
    await fillAndSubmitUpload(user, dialog, "上下文稳定");
    await uploadStarted;
    releaseUpload();

    await waitFor(
      () => expect(toast.success).toHaveBeenCalledWith("Solution version uploaded"),
      { timeout: 3000 },
    );
    expect(uploadCalls()).toBe(1);
    expect(
      sim.requests.filter((r) => r.method === "POST" && r.path === "/attachments"),
    ).toHaveLength(1);
    const creates = sim.requests.filter(
      (r) => r.method === "POST" && r.path === "/solutions",
    );
    expect(creates).toHaveLength(1);
    expect(creates[0]?.body).toMatchObject({
      scope: { kind: "workspace", workspace_id: WS, tenant_id: TENANT },
      epic: epic.id,
      type: "product",
    });
  });
});
