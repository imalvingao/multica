// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  MOCK_COLLAB_IDS as IDS,
  createCollabMockServer,
  createSeedStories,
  type MockCollabServer,
} from "@multica/core/collab/t07/mock";
import type { Story } from "@multica/core/collab/t07/schema";
import type { Agent, MemberWithUser } from "@multica/core/types";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import {
  resetTenantContextForTests,
  setCurrentTenantId,
} from "@multica/core/tenant/store";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { StoryDetailPage } from "./story-detail-page";
import { StoryListPage } from "./story-list-page";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

const copyTextMock = vi.hoisted(() => vi.fn().mockResolvedValue(true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyTextMock }));

// Imported after vi.mock so assertions observe the mocked toast.
import { toast } from "sonner";

const SCOPE = {
  kind: "workspace",
  tenant_id: IDS.tenant,
  workspace_id: IDS.workspace,
};

function makeAdapter(pathname = "/acme/collab/stories") {
  const push = vi.fn();
  const replace = vi.fn();
  const adapter: NavigationAdapter = {
    push,
    replace,
    back: vi.fn(),
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    openInNewTab: vi.fn(),
  };
  return { adapter, push, replace };
}

let workspaceMembers: MemberWithUser[] = [];
let workspaceAgents: Agent[] = [];

function makeMember(userId: string, name: string, email: string): MemberWithUser {
  return {
    id: `member-${userId}`,
    workspace_id: IDS.workspace,
    user_id: userId,
    role: "member",
    created_at: "2026-01-01T00:00:00Z",
    name,
    email,
    avatar_url: null,
  };
}

function makeAgent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: IDS.workspace,
    name,
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent;
}

const pickerFixtures = vi.hoisted(() => ({
  options: [
    { kind: "epic", id: "33333333-3333-4333-8333-333333333333", label: "Epic One" },
    { kind: "epic", id: "33333333-3333-4333-8333-333333333334", label: "Epic Two" },
    {
      kind: "baseline",
      id: "44444444-4444-4444-8444-444444444442",
      label: "BL-001",
    },
    {
      kind: "solution",
      id: "55555555-5555-4555-8555-555555555551",
      label: "Solution v1",
    },
    {
      kind: "solution",
      id: "55555555-5555-4555-8555-555555555550",
      label: "Solution v0",
    },
    {
      kind: "iteration",
      id: "66666666-6666-4666-8666-666666666661",
      label: "Sprint 12",
    },
    {
      kind: "release",
      id: "77777777-7777-4777-8777-777777777771",
      label: "Release 1.0.0",
    },
    {
      kind: "release",
      id: "77777777-7777-4777-8777-777777777772",
      label: "Release 1.0.1",
    },
    { kind: "issue", id: "88888888-8888-4888-8888-888888888811", label: "Issue 101" },
    { kind: "issue", id: "88888888-8888-4888-8888-888888888812", label: "Issue 102" },
    { kind: "issue", id: "88888888-8888-4888-8888-888888888813", label: "Issue 103" },
    { kind: "issue", id: "88888888-8888-4888-8888-888888888821", label: "Issue 201" },
  ] as Array<{ kind: string; id: string; label: string }>,
}));

vi.mock("@multica/core/collab/pickers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/pickers")>();
  return {
    ...actual,
    loadPickerPage: async (kind: string, input: { q?: string | null }) => {
      const q = (input.q ?? "").trim().toLowerCase();
      return {
        items: pickerFixtures.options.filter(
          (item) =>
            item.kind === kind &&
            (!q ||
              item.label.toLowerCase().includes(q) ||
              item.id.toLowerCase().includes(q)),
        ),
        nextCursor: null,
      };
    },
    resolvePickerOption: async (kind: string, id: string) =>
      pickerFixtures.options.find(
        (item) => item.kind === kind && item.id.toLowerCase() === id.toLowerCase(),
      ) ?? null,
  };
});

function install(server: MockCollabServer) {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
    listWorkspaces: async () => [
      {
        id: IDS.workspace,
        slug: "acme",
        name: "Acme",
        tenant_id: IDS.tenant,
        issue_prefix: "COLL",
      },
    ],
    listMembers: async () => workspaceMembers,
    listAgents: async () => workspaceAgents,
  } as unknown as ApiClient);
}

async function pickActor(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: RegExp,
) {
  await user.click(trigger);
  await user.click(await screen.findByRole("option", { name: optionName }));
}

async function pickInPicker(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: RegExp,
) {
  await user.click(trigger);
  await user.click(await screen.findByRole("option", { name: optionName }));
}

function renderPage(ui: React.ReactElement, pathname?: string) {
  const adapter = makeAdapter(pathname);
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={adapter.adapter}>{ui}</NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { ...view, ...adapter, qc };
}

function cloneStory(index: number): Story {
  const base = createSeedStories()[1]!;
  const padded = String(index).padStart(2, "0");
  return {
    ...base,
    id: `00000000-0000-4000-8000-000000000${padded}`,
    code: `ST-2${padded}`,
    title: `Paged story ${index}`,
    owner_type: "agent",
    owner_id: `bbbbbbbb-bbbb-4bbb-8bbb-${"0000000000" + padded}`,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  workspaceMembers = [];
  workspaceAgents = [];
  copyTextMock.mockClear();
  copyTextMock.mockResolvedValue(true);
  resetTenantContextForTests();
  setCurrentTenantId(IDS.tenant);
});

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  resetTenantContextForTests();
  vi.restoreAllMocks();
});

describe("StoryListPage against the collab contract mock", () => {
  it("loads stories with flat contract fields and working story links", async () => {
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryListPage />);

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    expect(screen.getByText("Add story evidence lookup endpoint")).toBeInTheDocument();
    expect(screen.getByText("Show stale solution reference marker")).toBeInTheDocument();
    expect(screen.getByText("ST-CCCCCC01")).toBeInTheDocument();
    expect(screen.getByText("ST-CCCCCC02")).toBeInTheDocument();
    expect(screen.getByText("ST-CCCCCC03")).toBeInTheDocument();
    expect(screen.getByText(IDS.user1)).toBeInTheDocument();
    expect(screen.getByText(IDS.agent2)).toBeInTheDocument();
    expect(screen.getByText(IDS.user2)).toBeInTheDocument();
    expect(await screen.findAllByText("Epic One")).toHaveLength(2);
    expect(screen.getByText("In progress")).toBeInTheDocument();
    expect(screen.getByText("Draft")).toBeInTheDocument();
    expect(screen.getByText("Done")).toBeInTheDocument();
    expect(screen.getByText("65%")).toBeInTheDocument();
    expect(screen.getByText("100%")).toBeInTheDocument();
    expect(screen.getAllByText("Stale")).toHaveLength(2);

    const storyLink = screen.getByRole("link", { name: /Export tenant audit log as CSV/ });
    expect(storyLink).toHaveAttribute(
      "href",
      `/acme/collab/stories/${IDS.story101}`,
    );

    await userEvent.setup().click(storyLink);
    expect(push).toHaveBeenCalledWith(`/acme/collab/stories/${IDS.story101}`);
  });

  it("resolves member and agent names in the list and detail, including followers", async () => {
    workspaceMembers = [
      makeMember(IDS.user1, "Ada Lovelace", "ada@example.test"),
      makeMember(IDS.user2, "Grace Hopper", "grace@example.test"),
    ];
    workspaceAgents = [
      makeAgent(IDS.agent1, "Build Agent"),
      makeAgent(IDS.agent2, "Review Agent"),
    ];
    const server = createCollabMockServer();
    install(server);
    const list = renderPage(<StoryListPage />);

    expect(await screen.findByText("Ada Lovelace")).toBeInTheDocument();
    expect(await screen.findByText("Review Agent")).toBeInTheDocument();
    expect(await screen.findByText("Grace Hopper")).toBeInTheDocument();
    list.unmount();
    cleanup();

    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    expect((await screen.findAllByText("Ada Lovelace")).length).toBeGreaterThan(0);
    expect((await screen.findAllByText("Build Agent")).length).toBeGreaterThan(0);
  });

  it("applies and clears state and owner filters and resets paging", async () => {
    workspaceMembers = [
      makeMember(IDS.user1, "Ada Lovelace", "ada@example.test"),
      makeMember(IDS.user2, "Grace Hopper", "grace@example.test"),
    ];
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryListPage />);
    const user = userEvent.setup();

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();

    const stateInput = screen.getByLabelText("State");
    await user.type(stateInput, "draft");
    await user.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(screen.queryByText("Export tenant audit log as CSV")).not.toBeInTheDocument(),
    );
    expect(screen.getByText("Add story evidence lookup endpoint")).toBeInTheDocument();
    expect(screen.queryByText("Show stale solution reference marker")).not.toBeInTheDocument();
    expect(server.requests.filter((request) => request.method === "GET").length).toBeGreaterThan(1);

    const clearButtons = screen.getAllByRole("button", { name: "Clear" });
    await user.click(clearButtons[clearButtons.length - 1]!);
    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();

    const ownerPicker = screen.getByLabelText("Owner");
    await user.click(ownerPicker);
    await user.type(screen.getByLabelText("Search options"), "grace");
    const ownerList = await screen.findByRole("listbox", { name: "Owner" });
    await waitFor(
      () => {
        expect(
          within(ownerList).getByRole("option", { name: /Grace Hopper/ }),
        ).toBeInTheDocument();
        expect(
          within(ownerList).queryByRole("option", { name: /Ada Lovelace/ }),
        ).not.toBeInTheDocument();
      },
      { timeout: 5000 },
    );
    await user.click(within(ownerList).getByRole("option", { name: /Grace Hopper/ }));
    await user.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() =>
      expect(screen.queryByText("Export tenant audit log as CSV")).not.toBeInTheDocument(),
    );
    expect(screen.getByText("Show stale solution reference marker")).toBeInTheDocument();
    expect(screen.queryByText("Add story evidence lookup endpoint")).not.toBeInTheDocument();
  });

  it("paginates forward with a cursor and back to the first page", async () => {
    const server = createCollabMockServer({
      stories: [
        ...createSeedStories(),
        ...Array.from({ length: 18 }, (_, index) => cloneStory(index + 1)),
      ],
    });
    install(server);
    renderPage(<StoryListPage />);
    const user = userEvent.setup();

    expect(await screen.findByText("Page 1")).toBeInTheDocument();
    expect(screen.queryByText("Paged story 18")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Page 2")).toBeInTheDocument();
    expect(screen.getByText("Paged story 18")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Page 1")).toBeInTheDocument();
    expect(screen.getByText("Export tenant audit log as CSV")).toBeInTheDocument();
  });

  it("shows the empty state when no stories exist", async () => {
    const server = createCollabMockServer({ stories: [] });
    install(server);
    renderPage(<StoryListPage />);

    expect(await screen.findByText("No stories yet")).toBeInTheDocument();
  });

  it("validates and creates a story with scope, epic, wire owner, and Idempotency-Key", async () => {
    workspaceMembers = [makeMember(IDS.user1, "Ada Lovelace", "ada@example.test")];
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryListPage />);
    const user = userEvent.setup();

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    const newButton = screen.getByRole("button", { name: "New story" });
    await waitFor(() => expect(newButton).toBeEnabled());
    await user.click(newButton);

    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Create story" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Title and epic are required.",
    );

    await user.type(within(dialog).getByLabelText("Title"), "New collaboration story");
    await pickInPicker(user, within(dialog).getByLabelText("Epic"), /Epic One/);
    await pickActor(user, within(dialog).getByLabelText("Owner"), /Ada Lovelace/);
    await user.type(within(dialog).getByLabelText("Acceptance criteria"), "First criterion");
    await user.click(within(dialog).getByRole("button", { name: "Create story" }));

    await waitFor(() => expect(push).toHaveBeenCalled());
    const createdPath = push.mock.calls[0]?.[0] as string;
    expect(createdPath).toMatch(/^\/acme\/collab\/stories\/00000000-0000-4000-8000-\d+$/);
    expect(toast.success).toHaveBeenCalledWith("Story created");

    const post = server.requests.find((request) => request.method === "POST");
    expect(post?.idempotencyKey).toBeTruthy();
    expect(post?.body).toMatchObject({
      scope: SCOPE,
      title: "New collaboration story",
      description: "",
      epic: IDS.epic1,
      owner: { type: "user", id: IDS.user1 },
      type: "user_story",
      criteria: ["First criterion"],
      progress: 0,
    });
    expect(post?.body).not.toHaveProperty("epic_id");
  });

  it("keeps creation server-authoritative when the caller lacks story.create", async () => {
    const server = createCollabMockServer();
    server.setAllowedActions(["story.read"]);
    install(server);
    const { push } = renderPage(<StoryListPage />);
    const user = userEvent.setup();

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    const newButton = screen.getByRole("button", { name: "New story" });
    expect(newButton).toBeEnabled();
    await user.click(newButton);
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Title"), "Denied story");
    await pickInPicker(user, within(dialog).getByLabelText("Epic"), /Epic One/);
    await user.click(within(dialog).getByRole("button", { name: "Create story" }));

    expect(await within(dialog).findByText("Request failed")).toBeInTheDocument();
    expect(
      within(dialog).getByText("You do not have permission to perform this action."),
    ).toBeInTheDocument();
    expect(push).not.toHaveBeenCalled();
  });

  it("shows the permission error notice when listing is denied", async () => {
    const server = createCollabMockServer();
    server.setAllowedActions([]);
    install(server);
    renderPage(<StoryListPage />);

    expect(await screen.findByText("Request failed")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to perform this action.")).toBeInTheDocument();
  });
});

describe("StoryDetailPage against the collab contract mock", () => {
  it("renders flat story fields, links, dispatch, runs, trace, and evidence", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    expect(screen.getByText(`ST-CCCCCC01 · ${IDS.story101}`)).toBeInTheDocument();
    expect(screen.getByText("Auditors can download the filtered audit log as CSV.")).toBeInTheDocument();
    expect(screen.getAllByText(IDS.user1).length).toBeGreaterThan(0);
    expect(screen.getAllByText(IDS.agent1).length).toBeGreaterThan(0);
    expect(screen.getByText("Sprint 12")).toBeInTheDocument();
    expect(screen.getAllByText("v1.0").length).toBeGreaterThan(0);
    expect(screen.getByText("65%")).toBeInTheDocument();
    expect(screen.getByText("in_progress → active, done → done")).toBeInTheDocument();
    expect(screen.getByText("Synthetic baseline requirement")).toBeInTheDocument();
    expect(await screen.findByText("BL-001")).toBeInTheDocument();
    expect(await screen.findByText("Epic One")).toBeInTheDocument();

    expect(await screen.findByText("Solution v1")).toBeInTheDocument();
    expect(await screen.findByText("Solution v0")).toBeInTheDocument();
    expect(screen.getByText("CSV includes every filtered row")).toBeInTheDocument();
    expect(screen.getByText("priority")).toBeInTheDocument();
    expect(screen.getByText("high")).toBeInTheDocument();

    const mainIssueLinks = await screen.findAllByRole("link", { name: "COLL-101" });
    expect(mainIssueLinks.length).toBeGreaterThan(0);
    for (const link of mainIssueLinks) {
      expect(link).toHaveAttribute("href", "/acme/issues/COLL-101");
    }
    expect(screen.getByRole("link", { name: "COLL-102" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-102",
    );
    expect(screen.getByRole("link", { name: "COLL-103" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-103",
    );
    expect(screen.getByRole("link", { name: "Open issue" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-101",
    );
    expect(screen.getByRole("link", { name: "Open run" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-101",
    );

    expect(screen.getByText("execution")).toBeInTheDocument();
    expect(screen.getByText("Required evidence recorded")).toBeInTheDocument();
    expect(screen.getAllByText("run completed").length).toBeGreaterThan(0);
    expect(screen.getAllByText(IDS.run101).length).toBeGreaterThan(0);
    const proofLink = screen.getByRole("link", { name: /https:\/\/example\.test\/pr\/12/ });
    expect(proofLink).toHaveAttribute("target", "_blank");
    expect(screen.getByText("go test ./internal/tenant/...")).toBeInTheDocument();
    expect(screen.getByText("Synthetic delivery note for the CSV story")).toBeInTheDocument();
    expect(screen.getByText("Add CSV audit export")).toBeInTheDocument();
  });

  it("renders stale, missing evidence, and empty link states", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story102} />);

    expect(
      await screen.findByRole("heading", { name: "Add story evidence lookup endpoint" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Enabler story")).toBeInTheDocument();
    expect(screen.getByText("Draft")).toBeInTheDocument();
    expect(screen.getAllByText(IDS.agent2).length).toBeGreaterThan(0);
    expect(screen.getAllByText("Stale").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText("Referenced solution version is not active")).toBeInTheDocument();
    expect(screen.getByText("Missing evidence")).toBeInTheDocument();
    expect(screen.getByText("No evidence recorded")).toBeInTheDocument();
    expect(screen.getByText("No linked issue")).toBeInTheDocument();
    expect(screen.getByText("Not dispatched")).toBeInTheDocument();
    expect(screen.getByText("No sub-issues")).toBeInTheDocument();
    expect(screen.getByText("No runs")).toBeInTheDocument();
    expect(screen.getByText("0%")).toBeInTheDocument();
  });

  it("disables mutating actions when allowed_actions omits them", async () => {
    const server = createCollabMockServer();
    server.setAllowedActions(["story.read"]);
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Edit" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Edit links" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Dispatch" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Archive" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Refresh" })).toBeEnabled();
  });

  it("shows the not-found empty state for a missing story", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="00000000-0000-4000-8000-000000000999" />);

    expect(await screen.findByText("Story not found")).toBeInTheDocument();
  });

  it("edits a story with If-Match, keeps epic immutable, and validates progress", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));

    const dialog = await screen.findByRole("dialog");
    const epicInput = within(dialog).getByLabelText("Epic");
    expect(epicInput).toHaveAttribute("aria-disabled", "true");
    expect(await within(epicInput).findByText("Epic One")).toBeInTheDocument();
    expect(within(dialog).getByText("Epic cannot be changed after creation.")).toBeInTheDocument();

    const progressInput = within(dialog).getByLabelText("Progress (%)");
    await user.clear(progressInput);
    await user.type(progressInput, "150");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Progress must be a whole number from 0 to 100.",
    );
    expect(server.requests.some((request) => request.method === "PATCH")).toBe(false);

    await user.clear(progressInput);
    await user.type(progressInput, "70");
    const titleInput = within(dialog).getByLabelText("Title");
    await user.clear(titleInput);
    await user.type(titleInput, "Export audit log as CSV v2");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Export audit log as CSV v2" })).toBeInTheDocument(),
    );
    expect(toast.success).toHaveBeenCalledWith("Story updated");
    expect(screen.getByText("70%")).toBeInTheDocument();

    const patch = server.requests.find((request) => request.method === "PATCH");
    expect(patch?.ifMatch).toBe("3");
    expect(patch?.idempotencyKey).toBeTruthy();
    expect(patch?.body).toMatchObject({
      title: "Export audit log as CSV v2",
      owner: { type: "user", id: IDS.user1 },
      progress: 70,
    });
    expect(patch?.body).not.toHaveProperty("epic");
  });

  it("surfaces REV_CONFLICT in the edit dialog and reloads the story", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog");
    server.bumpRev(IDS.story101);

    const titleInput = within(dialog).getByLabelText("Title");
    await user.clear(titleInput);
    await user.type(titleInput, "Conflicting title");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    expect(await screen.findByText("Revision conflict")).toBeInTheDocument();
    expect(server.requests.some((request) => request.code === "REV_CONFLICT")).toBe(true);

    await user.click(within(dialog).getByRole("button", { name: "Reload" }));
    await waitFor(() => expect(screen.queryByText("Revision conflict")).not.toBeInTheDocument());
  });

  it("updates only the changed link fields and shows the new release", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit links" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit delivery links" });

    const issueInput = within(dialog).getByLabelText("Main issue");
    expect(await within(issueInput).findByText("Issue 101")).toBeInTheDocument();
    expect(await within(within(dialog).getByLabelText("Iteration")).findByText("Sprint 12")).toBeInTheDocument();
    const releaseInput = within(dialog).getByLabelText("Release");
    expect(await within(releaseInput).findByText("Release 1.0.0")).toBeInTheDocument();

    await user.click(within(releaseInput).getByRole("button", { name: "Clear" }));
    await pickInPicker(user, releaseInput, /Release 1.0.1/);
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Links updated"));
    expect(await screen.findByText(IDS.release2)).toBeInTheDocument();
    const link = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/links"),
    );
    expect(link?.ifMatch).toBe("3");
    expect(link?.body).toEqual({ release: IDS.release2 });
  });

  it("clears a link with null and requires a change or main issue for primary", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit links" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit delivery links" });

    const issueInput = within(dialog).getByLabelText("Main issue");
    await user.click(within(issueInput).getByRole("button", { name: "Clear" }));
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Change at least one link, or enter a main issue to set it as primary.",
    );
    expect(server.requests.some((request) => request.method === "POST")).toBe(false);

    await pickInPicker(user, issueInput, /Issue 101/);
    const releaseInput = within(dialog).getByLabelText("Release");
    await user.click(within(releaseInput).getByRole("button", { name: "Clear" }));
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Links updated"));
    const link = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/links"),
    );
    expect(link?.body).toEqual({ release: null });
  });

  it("does not promote a non-primary issue link into the main issue or dispatch default", async () => {
    const base = createSeedStories()[1]!;
    const nonPrimaryStory: Story = {
      ...base,
      links: [
        {
          id: "link-non-primary-issue",
          kind: "issue",
          issue_id: IDS.issue201,
          iteration_id: null,
          release_id: null,
          primary: false,
          rev: 1,
          unavailable: false,
          target_title: "Non-primary issue",
          target_state: "todo",
          issue_number: 201,
          created_by: IDS.user1,
          updated_by: IDS.user1,
          created_at: "2026-12-02T08:00:00Z",
          updated_at: "2026-12-02T08:00:00Z",
        },
      ],
      trace: base.trace ? { ...base.trace, issues: [IDS.issue201] } : base.trace,
    };
    workspaceAgents = [makeAgent(IDS.agent1, "Build Agent")];
    const server = createCollabMockServer({ stories: [nonPrimaryStory] });
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story102} />);
    const user = userEvent.setup();

    expect(
      await screen.findByRole("heading", { name: "Add story evidence lookup endpoint" }),
    ).toBeInTheDocument();
    expect(screen.getByText("No linked issue")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "COLL-201" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-201",
    );
    expect(screen.queryByRole("link", { name: "Open issue" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Dispatch" }));
    const dialog = await screen.findByRole("dialog", { name: "Dispatch story" });
    expect(within(within(dialog).getByLabelText("Main issue")).queryByText("Issue 201")).toBeNull();
    expect(await within(within(dialog).getByLabelText("Sub-issues")).findByText("Issue 201")).toBeInTheDocument();
    await pickActor(user, within(dialog).getByLabelText("Assignee"), /Build Agent/);
    await user.type(within(dialog).getByLabelText("Stage"), "review");
    await user.click(within(dialog).getByRole("button", { name: "Dispatch" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Story dispatched"));
    const dispatch = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/dispatch"),
    );
    expect(dispatch?.body).toEqual({
      assignee: { type: "agent", id: IDS.agent1 },
      stage: "review",
    });
    expect(await screen.findByRole("link", { name: "COLL-201" })).toHaveAttribute(
      "href",
      "/acme/issues/COLL-201",
    );
    expect(screen.queryByRole("link", { name: "Open issue" })).not.toBeInTheDocument();
  });

  it("shows the full UUID for unresolved owners with a copy action", async () => {
    const base = createSeedStories()[1]!;
    const unresolvedOwnerStory: Story = {
      ...base,
      owner_type: "user",
      owner_id: IDS.user2,
      followers: [],
      dispatch: {
        ...base.dispatch,
        assignee_type: null,
        assignee_id: null,
        stage: "",
        dispatched_by: null,
        dispatched_at: null,
      },
    };
    const server = createCollabMockServer({ stories: [unresolvedOwnerStory] });
    install(server);
    renderPage(<StoryDetailPage storyId={unresolvedOwnerStory.id} />);
    const user = userEvent.setup();

    expect(
      await screen.findByRole("heading", { name: "Add story evidence lookup endpoint" }),
    ).toBeInTheDocument();
    const uuidText = await screen.findByText(IDS.user2);
    expect(uuidText).toHaveTextContent(IDS.user2);
    const ownerCell = uuidText.closest("dd");
    expect(ownerCell).not.toBeNull();

    await user.click(within(ownerCell!).getByRole("button", { name: "Copy full ID" }));
    await waitFor(() => expect(copyTextMock).toHaveBeenCalledWith(IDS.user2));
    expect(toast.success).toHaveBeenCalledWith("ID copied");
  });

  it("clears an owner and changes it to an agent through the owner picker", async () => {
    workspaceMembers = [makeMember(IDS.user1, "Ada Lovelace", "ada@example.test")];
    workspaceAgents = [makeAgent(IDS.agent2, "Review Agent")];
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    let dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Ada Lovelace")).toBeInTheDocument();
    await user.click(
      within(within(dialog).getByLabelText("Owner")).getByRole("button", { name: "Clear" }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Story updated"));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    let patches = server.requests.filter((request) => request.method === "PATCH");
    expect(patches).toHaveLength(1);
    expect(patches[0]?.body).toMatchObject({ owner: null });

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    dialog = await screen.findByRole("dialog");
    await pickActor(user, within(dialog).getByLabelText("Owner"), /Review Agent/);
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    patches = server.requests.filter((request) => request.method === "PATCH");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).toMatchObject({ owner: { type: "agent", id: IDS.agent2 } });
    expect((await screen.findAllByText("Review Agent")).length).toBeGreaterThan(0);
  });

  it("dispatches with wire assignee, stage, validation, and If-Match", async () => {
    workspaceAgents = [
      makeAgent(IDS.agent1, "Build Agent"),
      makeAgent(IDS.agent2, "Review Agent"),
    ];
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Dispatch" }));
    const dialog = await screen.findByRole("dialog", { name: "Dispatch story" });

    const assigneePicker = within(dialog).getByLabelText("Assignee");
    expect(await within(assigneePicker).findByText("Build Agent")).toBeInTheDocument();
    expect(await within(within(dialog).getByLabelText("Main issue")).findByText("Issue 101")).toBeInTheDocument();
    await user.click(within(assigneePicker).getByRole("button", { name: "Clear" }));
    await user.click(within(dialog).getByRole("button", { name: "Dispatch" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Assignee and stage are required.",
    );

    await pickActor(user, within(dialog).getByLabelText("Assignee"), /Review Agent/);
    const stageInput = within(dialog).getByLabelText("Stage");
    await user.clear(stageInput);
    await user.type(stageInput, "review");
    await user.click(within(dialog).getByRole("button", { name: "Dispatch" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Story dispatched"));
    expect(await screen.findByText("review")).toBeInTheDocument();
    const dispatch = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/dispatch"),
    );
    expect(dispatch?.ifMatch).toBe("3");
    expect(dispatch?.body).toEqual({
      assignee: { type: "agent", id: IDS.agent2 },
      stage: "review",
    });
  });

  it("archives the story with If-Match and returns to the list", async () => {
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archive" }));
    const dialog = await screen.findByRole("dialog", { name: "Archive story?" });
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(push).toHaveBeenCalledWith("/acme/collab/stories"));
    expect(toast.success).toHaveBeenCalledWith("Story archived");
    const removal = server.requests.find((request) => request.method === "DELETE");
    expect(removal?.ifMatch).toBe("3");
    expect(server.archivedIds.has(IDS.story101)).toBe(true);
  });

  it("shows a permission notice and refreshes allowed actions after a DENIED write", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId={IDS.story101} />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archive" }));
    const dialog = await screen.findByRole("dialog", { name: "Archive story?" });
    server.setAllowedActions(["story.read"]);
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));

    expect(await screen.findByText("Request failed")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to perform this action.")).toBeInTheDocument();
    expect(server.requests.some((request) => request.code === "DENIED")).toBe(true);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Edit" })).toBeDisabled(),
    );
  });
});
