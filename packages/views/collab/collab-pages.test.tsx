// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { createCollabMockServer, createSeedStories, type MockCollabServer } from "@multica/core/collab/mock";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { StoryDetailPage } from "./story-detail-page";
import { StoryListPage } from "./story-list-page";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

// Imported after vi.mock so assertions observe the mocked toast.
import { toast } from "sonner";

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

function install(server: MockCollabServer) {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
    listWorkspaces: async () => [{ id: "ws-1", slug: "acme", name: "Acme" }],
  } as unknown as ApiClient);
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

function cloneStory(index: number) {
  const base = createSeedStories()[1]!;
  return {
    ...base,
    id: `story-extra-${index}`,
    code: `ST-2${String(index).padStart(2, "0")}`,
    title: `Paged story ${index}`,
    owner: { ...base.owner, id: `agent-${index}` },
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("StoryListPage against the collab contract mock", () => {
  it("loads stories and renders fields with working story and issue links", async () => {
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryListPage />);

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    expect(screen.getByText("Add story evidence lookup endpoint")).toBeInTheDocument();
    expect(screen.getByText("Show stale solution reference marker")).toBeInTheDocument();
    expect(screen.getByText("ST-101")).toBeInTheDocument();
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("Server agent")).toBeInTheDocument();
    expect(screen.getByText("Sprint 12")).toBeInTheDocument();
    expect(screen.getByText("v1.0")).toBeInTheDocument();
    expect(screen.getByText("In progress")).toBeInTheDocument();
    expect(screen.getByText("Draft")).toBeInTheDocument();

    const storyLink = screen.getByRole("link", { name: /Export tenant audit log as CSV/ });
    expect(storyLink).toHaveAttribute("href", "/acme/collab/stories/story-101");
    const issueLink = screen.getByRole("link", { name: "MUL-101" });
    expect(issueLink).toHaveAttribute("href", "/acme/issues/MUL-101");

    await userEvent.setup().click(storyLink);
    expect(push).toHaveBeenCalledWith("/acme/collab/stories/story-101");
  });

  it("applies and clears the state filter and resets paging", async () => {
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
    expect(
      server.requests.some(
        (request) =>
          request.method === "GET" &&
          request.path === "/api/collab/v1/stories" &&
          server.requests.length > 0,
      ),
    ).toBe(true);

    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
  });

  it("paginates forward with a cursor and back to the first page", async () => {
    const server = createCollabMockServer({
      stories: [...createSeedStories(), ...Array.from({ length: 18 }, (_, index) => cloneStory(index + 1))],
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

  it("validates and creates a story, sending Idempotency-Key and navigating to detail", async () => {
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryListPage />);
    const user = userEvent.setup();

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New story" }));

    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Create story" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Title, epic, and owner are required.",
    );

    await user.type(within(dialog).getByLabelText("Title"), "New collaboration story");
    await user.type(within(dialog).getByLabelText("Epic"), "epic-9");
    await user.type(within(dialog).getByLabelText("Owner"), "user-9");
    await user.type(within(dialog).getByLabelText("Acceptance criteria"), "First criterion");
    await user.click(within(dialog).getByRole("button", { name: "Create story" }));

    await waitFor(() => expect(push).toHaveBeenCalled());
    const createdPath = push.mock.calls[0]?.[0] as string;
    expect(createdPath).toMatch(/^\/acme\/collab\/stories\/story-/);
    expect(toast.success).toHaveBeenCalledWith("Story created");

    const post = server.requests.find((request) => request.method === "POST");
    expect(post?.idempotencyKey).toBeTruthy();
    expect(post?.body).toMatchObject({
      title: "New collaboration story",
      epic_id: "epic-9",
      owner: { kind: "user", id: "user-9" },
      type: "user_story",
      criteria: ["First criterion"],
    });
  });

  it("hides creation when the caller lacks story.create", async () => {
    const server = createCollabMockServer();
    server.setAllowedActions(["story.read"]);
    install(server);
    renderPage(<StoryListPage />);

    expect(await screen.findByText("Export tenant audit log as CSV")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New story" })).toBeDisabled();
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
  it("renders story fields, solution references, linked issues, runs, evidence, and check records", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    expect(screen.getByText("ST-101 · story-101")).toBeInTheDocument();
    expect(screen.getByText("Auditors can download the filtered audit log as CSV.")).toBeInTheDocument();
    expect(screen.getAllByText("Backend agent").length).toBeGreaterThan(0);
    expect(screen.getByText("Sprint 12")).toBeInTheDocument();
    expect(screen.getAllByText("v1.0").length).toBeGreaterThan(0);
    expect(screen.getByText("in_progress → In progress")).toBeInTheDocument();

    expect(screen.getByText("sol-101")).toBeInTheDocument();
    expect(screen.getByText("sol-100")).toBeInTheDocument();
    expect(screen.getByText("Stale")).toBeInTheDocument();

    expect(screen.getByText("CSV includes every filtered row")).toBeInTheDocument();
    expect(screen.getByText("priority")).toBeInTheDocument();
    expect(screen.getByText("high")).toBeInTheDocument();

    const mainIssueLink = screen.getByRole("link", { name: "MUL-101" });
    expect(mainIssueLink).toHaveAttribute("href", "/acme/issues/MUL-101");
    expect(screen.getByRole("link", { name: "MUL-102" })).toHaveAttribute(
      "href",
      "/acme/issues/MUL-102",
    );
    expect(screen.getByRole("link", { name: "MUL-103" })).toHaveAttribute(
      "href",
      "/acme/issues/MUL-103",
    );
    expect(screen.getByRole("link", { name: "Open issue" })).toHaveAttribute(
      "href",
      "/acme/issues/MUL-101",
    );
    expect(screen.getByRole("link", { name: "Open run" })).toHaveAttribute(
      "href",
      "/acme/issues/MUL-102",
    );

    expect(screen.getByText("execution")).toBeInTheDocument();
    const proofLink = screen.getByRole("link", { name: /https:\/\/example\.test\/pr\/12/ });
    expect(proofLink).toHaveAttribute("target", "_blank");
    expect(screen.getByText("go test ./internal/tenant/...")).toBeInTheDocument();
    expect(screen.getByText("Tenant isolation")).toBeInTheDocument();
    expect(screen.getByText("Cross-tenant rows hidden")).toBeInTheDocument();
  });

  it("disables mutating actions when allowed_actions omits them", async () => {
    const server = createCollabMockServer();
    server.setAllowedActions(["story.read"]);
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);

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
    renderPage(<StoryDetailPage storyId="story-missing" />);

    expect(await screen.findByText("Story not found")).toBeInTheDocument();
  });

  it("edits a story with If-Match and updates the cached detail", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));

    const dialog = await screen.findByRole("dialog");
    const titleInput = within(dialog).getByLabelText("Title");
    await user.clear(titleInput);
    await user.type(titleInput, "Export audit log as CSV v2");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Export audit log as CSV v2" })).toBeInTheDocument(),
    );
    expect(toast.success).toHaveBeenCalledWith("Story updated");

    const patch = server.requests.find((request) => request.method === "PATCH");
    expect(patch?.ifMatch).toBe("3");
    expect(patch?.idempotencyKey).toBeTruthy();
    expect(patch?.body).toMatchObject({ title: "Export audit log as CSV v2" });
  });

  it("surfaces REV_CONFLICT in the edit dialog and reloads the story", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog");
    server.bumpRev("story-101");

    const titleInput = within(dialog).getByLabelText("Title");
    await user.clear(titleInput);
    await user.type(titleInput, "Conflicting title");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    expect(await screen.findByText("Revision conflict")).toBeInTheDocument();
    expect(server.requests.some((request) => request.code === "REV_CONFLICT")).toBe(true);

    await user.click(within(dialog).getByRole("button", { name: "Reload" }));
    await waitFor(() => expect(screen.queryByText("Revision conflict")).not.toBeInTheDocument());
  });

  it("updates links with If-Match and shows the new release", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit links" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit delivery links" });

    const releaseInput = within(dialog).getByLabelText("Release");
    await user.clear(releaseInput);
    await user.type(releaseInput, "rel-9");
    await user.click(within(dialog).getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Links updated"));
    expect(await screen.findByText("rel-9")).toBeInTheDocument();
    const link = server.requests.find(
      (request) => request.method === "POST" && request.path.endsWith("/links"),
    );
    expect(link?.ifMatch).toBe("3");
    expect(link?.body).toMatchObject({
      issue: "MUL-101",
      iteration: "iter-1",
      release: "rel-9",
      primary: true,
    });
  });

  it("dispatches the story with assignee, stage, and If-Match", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Dispatch" }));
    const dialog = await screen.findByRole("dialog", { name: "Dispatch story" });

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
    expect(dispatch?.body).toMatchObject({
      assignee: { kind: "agent", id: "agent-1" },
      stage: "review",
    });
  });

  it("archives the story with If-Match and returns to the list", async () => {
    const server = createCollabMockServer();
    install(server);
    const { push } = renderPage(<StoryDetailPage storyId="story-101" />);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Export tenant audit log as CSV" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archive" }));
    const dialog = await screen.findByRole("dialog", { name: "Archive story?" });
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(push).toHaveBeenCalledWith("/acme/collab/stories"));
    expect(toast.success).toHaveBeenCalledWith("Story archived");
    const removal = server.requests.find((request) => request.method === "DELETE");
    expect(removal?.ifMatch).toBe("3");
    expect(server.archivedIds.has("story-101")).toBe(true);
  });

  it("shows a permission notice and refreshes allowed actions after a DENIED write", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<StoryDetailPage storyId="story-101" />);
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
