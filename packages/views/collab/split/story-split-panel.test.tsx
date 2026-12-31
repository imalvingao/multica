// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SPLIT_FIXTURE_IDS, type SplitMockOptions } from "@multica/core/collab/split";
import { StorySplitPanel } from "./story-split-panel";
import { renderWithSplit, requestsOf } from "./test-utils";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const STORY_ID = SPLIT_FIXTURE_IDS.existingEpic;
const STORY_CODE = "ST-42";
const STORY_TITLE = "Filter by project";

function renderPanel(
  props: Partial<React.ComponentProps<typeof StorySplitPanel>> = {},
  config?: SplitMockOptions,
) {
  return renderWithSplit(
    <StorySplitPanel
      storyId={STORY_ID}
      storyCode={STORY_CODE}
      storyTitle={STORY_TITLE}
      storyRev={3}
      baselineId={SPLIT_FIXTURE_IDS.baseline}
      {...props}
    />,
    { config },
  );
}

async function openPanel() {
  const user = userEvent.setup();
  await user.click(await screen.findByTestId("split-entry-button"));
  await screen.findByTestId("split-start-manual");
  return user;
}

async function startManual(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByTestId("split-start-manual"));
  await screen.findByTestId("split-tree-empty");
}

async function addRoot(user: ReturnType<typeof userEvent.setup>, title: string) {
  await user.click(screen.getByTestId("split-add-root"));
  await screen.findByTestId("split-node-i1");
  fireEvent.change(screen.getByTestId("split-title-input"), {
    target: { value: title },
  });
}

async function addSubIssue(
  user: ReturnType<typeof userEvent.setup>,
  title: string,
  nodeId: string,
) {
  await user.click(screen.getByTestId("split-add-child"));
  await screen.findByTestId(`split-node-${nodeId}`);
  fireEvent.change(screen.getByTestId("split-title-input"), {
    target: { value: title },
  });
}

async function addSiblingSubIssue(user: ReturnType<typeof userEvent.setup>, title: string) {
  await user.click(screen.getByTestId("split-add-sibling"));
  await screen.findByTestId("split-node-u2");
  fireEvent.change(screen.getByTestId("split-title-input"), {
    target: { value: title },
  });
}

async function confirmAndWait() {
  const confirm = screen.getByTestId("split-confirm") as HTMLButtonElement;
  await waitFor(() => {
    expect(confirm.disabled).toBe(false);
  });
  await userEvent.setup().click(confirm);
  await screen.findByTestId("split-result-list");
  await waitFor(() => {
    expect(screen.getByTestId("split-status").textContent).toBe("Committed");
  });
}

describe("StorySplitPanel story detail entry (AC3)", () => {
  it("defaults to creating exactly one primary issue with no sub-issues", async () => {
    const { server, navigation } = renderPanel();
    expect(
      await screen.findByRole("button", { name: "Create main issue with AI" }),
    ).toBeEnabled();
    expect(screen.queryByTestId("split-open-primary")).toBeNull();

    const user = await openPanel();
    expect(
      screen.getByTestId("split-start-include-children").getAttribute("aria-checked"),
    ).toBe("false");
    await startManual(user);

    await addRoot(user, "Main issue from story");
    expect(screen.queryByTestId("split-add-child")).toBeTruthy();
    await confirmAndWait();

    const created = server.createdObjects();
    expect(created).toHaveLength(1);
    expect(created[0]).toMatchObject({
      kind: "issue",
      title: "Main issue from story",
      parent_id: null,
    });

    const createRequests = requestsOf(server, "POST", "/split/batches").filter(
      (request) => request.path.endsWith("/split/batches"),
    );
    expect(createRequests).toHaveLength(1);
    const body = createRequests[0]!.body as Record<string, unknown>;
    expect(body).toMatchObject({
      source: { kind: "story", id: STORY_ID, rev: 3 },
      include_children: false,
    });
    expect(body.existing_primary_id).toBeUndefined();
    expect(body.steps).toEqual([{ kind: "issue", agent_id: null }]);

    const openButton = within(screen.getByTestId("split-result-list")).getByTestId(
      "split-open-i1",
    );
    await user.click(openButton);
    expect(navigation.pushed).toHaveLength(1);
    expect(navigation.pushed[0]).toMatch(/\/issues\/IS-1$/);
  });

  it("creates one primary and two child sub-issues when children are explicitly enabled", async () => {
    const { server } = renderPanel();
    const user = await openPanel();
    await user.click(screen.getByTestId("split-start-include-children"));
    expect(
      screen.getByTestId("split-start-include-children").getAttribute("aria-checked"),
    ).toBe("true");
    await startManual(user);

    await addRoot(user, "Primary issue with children");
    await addSubIssue(user, "First execution sub-issue", "u1");
    await addSiblingSubIssue(user, "Second execution sub-issue");
    await confirmAndWait();

    const created = server.createdObjects();
    expect(created).toHaveLength(3);
    const primary = created.find((item) => item.kind === "issue");
    const children = created.filter((item) => item.kind === "sub_issue");
    expect(primary).toMatchObject({ title: "Primary issue with children", parent_id: null });
    expect(children).toHaveLength(2);
    for (const child of children) {
      expect(child.parent_id).toBe(primary?.id);
    }
    expect(children.map((child) => child.title)).toEqual([
      "First execution sub-issue",
      "Second execution sub-issue",
    ]);

    const createBody = requestsOf(server, "POST", "/split/batches").find(
      (request) => request.path.endsWith("/split/batches"),
    )!.body as Record<string, unknown>;
    expect(createBody.include_children).toBe(true);
    expect(createBody.steps).toEqual([
      { kind: "issue", agent_id: null },
      { kind: "sub_issue", agent_id: null },
    ]);

    const result = screen.getByTestId("split-result-list");
    expect(result.textContent).toContain(primary?.code ?? "");
    expect(result.textContent).toContain(children[0]?.code ?? "");
    expect(result.textContent).toContain(children[1]?.code ?? "");
  });

  it("opens and appends only sub-issues to a story's existing primary issue", async () => {
    const { server } = renderPanel({
      existingPrimary: {
        id: SPLIT_FIXTURE_IDS.traceIssue,
        title: "Existing primary issue",
        code: SPLIT_FIXTURE_IDS.traceIssueCode,
      },
    });

    const primaryLink = await screen.findByTestId("split-open-primary");
    expect(primaryLink).toHaveAttribute("href", "/acme/issues/MUL-101");
    expect(primaryLink).toHaveTextContent("Open main issue");
    expect(
      await screen.findByRole("button", { name: "Add sub-issues with AI" }),
    ).toBeEnabled();

    const options = requestsOf(server, "GET", "/split/options");
    expect(options[0]?.path).toContain(
      `existing_primary_id=${SPLIT_FIXTURE_IDS.traceIssue}`,
    );

    const user = await openPanel();
    expect(
      screen.getByTestId("split-start-include-children").getAttribute("aria-checked"),
    ).toBe("true");
    await startManual(user);

    await user.click(screen.getByTestId("split-add-root"));
    await screen.findByTestId("split-node-u1");
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Appended sub-issue one" },
    });
    await addSiblingSubIssue(user, "Appended sub-issue two");
    await confirmAndWait();

    const created = server.createdObjects();
    expect(created).toHaveLength(2);
    expect(created.every((item) => item.kind === "sub_issue")).toBe(true);
    for (const item of created) {
      expect(item.parent_id).toBe(SPLIT_FIXTURE_IDS.traceIssue);
    }

    const createBody = requestsOf(server, "POST", "/split/batches").find(
      (request) => request.path.endsWith("/split/batches"),
    )!.body as Record<string, unknown>;
    expect(createBody).toMatchObject({
      source: { kind: "story", id: STORY_ID },
      include_children: true,
      existing_primary_id: SPLIT_FIXTURE_IDS.traceIssue,
    });
    expect(createBody.steps).toEqual([{ kind: "sub_issue", agent_id: null }]);
  });

  it("stays hidden when the story is not eligible and never writes", async () => {
    const { server, container } = renderPanel(
      {},
      { allowed: false, blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }] },
    );
    await waitFor(() => {
      expect(server.requests.length).toBeGreaterThan(0);
    });
    expect(screen.queryByTestId("split-entry")).toBeNull();
    expect(container.textContent).toBe("");
    expect(server.requests.filter((request) => request.method !== "GET")).toHaveLength(0);
  });
});
