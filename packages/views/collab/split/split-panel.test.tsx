import * as React from "react";
import { describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMockSplitClient, splitKeys, type SplitBatch, type SplitPanelTarget } from "@multica/core/collab/split";
import { SplitPanel } from "./split-panel";
import {
  AGENT_A_ID,
  AGENT_B_ID,
  createSplitQueryClient,
  renderWithSplit,
} from "./test-utils";

const REQUIREMENT_TARGET: SplitPanelTarget = {
  kind: "requirement",
  id: "req-1",
  title: "Requirement one",
  code: "REQ-1",
  projectId: null,
};

const STORY_TARGET: SplitPanelTarget = {
  kind: "story",
  id: "story-1",
  title: "Story one",
  code: "STO-1",
  projectId: null,
};

function PanelHarness({
  target,
  onOpenChange,
  onCommitted,
}: {
  target: SplitPanelTarget;
  onOpenChange?: (open: boolean) => void;
  onCommitted?: (batch: SplitBatch) => void;
}) {
  const [open, setOpen] = React.useState(true);
  return (
    <SplitPanel
      open={open}
      target={target}
      onOpenChange={(next) => {
        setOpen(next);
        onOpenChange?.(next);
      }}
      onCommitted={onCommitted}
    />
  );
}

async function renderPanel(
  target: SplitPanelTarget = REQUIREMENT_TARGET,
  options: {
    client?: ReturnType<typeof createMockSplitClient>;
    queryClient?: ReturnType<typeof createSplitQueryClient>;
    onOpenChange?: (open: boolean) => void;
    onCommitted?: (batch: SplitBatch) => void;
  } = {},
) {
  const client = options.client ?? createMockSplitClient();
  const queryClient = options.queryClient ?? createSplitQueryClient();
  const view = renderWithSplit(
    <PanelHarness
      target={target}
      onOpenChange={options.onOpenChange}
      onCommitted={options.onCommitted}
    />,
    { client, queryClient },
  );
  await screen.findByTestId("split-panel");
  return { ...view, client, queryClient };
}

async function assignAllAgents(user: ReturnType<typeof userEvent.setup>, stepKinds: string[], agentId = AGENT_A_ID) {
  for (const kind of stepKinds) {
    const select = await screen.findByTestId(`split-step-agent-${kind}`);
    await user.selectOptions(select, agentId);
  }
}

describe("SplitPanel setup", () => {
  it("renders the requirement layer steps and disables AI until an agent is selected", async () => {
    const user = userEvent.setup();
    await renderPanel();

    expect(screen.getByText("Create epics")).toBeInTheDocument();
    expect(await screen.findByTestId("split-step-agent-epic")).toBeInTheDocument();
    expect(screen.getByTestId("split-step-agent-story")).toBeInTheDocument();
    expect(screen.getByTestId("split-step-agent-issue")).toBeInTheDocument();
    expect(screen.getByTestId("split-start-ai")).toBeDisabled();
    expect(screen.getByTestId("split-start-manual")).toBeEnabled();

    await assignAllAgents(user, ["epic"]);
    expect(screen.getByTestId("split-start-ai")).toBeEnabled();

    await user.selectOptions(screen.getByTestId("split-step-agent-epic"), "");
    expect(screen.getByTestId("split-start-ai")).toBeDisabled();
  });

  it("shows blockers returned by the options endpoint and disables both starts", async () => {
    const client = createMockSplitClient();
    client.mock.setOptions("requirement", "req-1", {
      allowed: false,
      blockers: [{ code: "BASELINE_REQUIRED", field: "baseline" }],
    });
    await renderPanel(REQUIREMENT_TARGET, { client });

    expect(await screen.findByTestId("split-blockers")).toBeInTheDocument();
    expect(screen.getByTestId("split-start-ai")).toBeDisabled();
    expect(screen.getByTestId("split-start-manual")).toBeDisabled();
  });

  it("disables the manual start when a layer forbids manual editing", async () => {
    const client = createMockSplitClient();
    client.mock.setOptions("requirement", "req-1", {
      steps: [
        { kind: "epic", default_agent_id: AGENT_A_ID, manual_allowed: false },
        { kind: "story", default_agent_id: AGENT_A_ID, manual_allowed: true },
        { kind: "issue", default_agent_id: null, manual_allowed: true },
      ],
    });
    await renderPanel(REQUIREMENT_TARGET, { client });

    const epicSelect = (await screen.findByTestId("split-step-agent-epic")) as HTMLSelectElement;
    expect(epicSelect.value).toBe(AGENT_A_ID);
    expect(screen.getByTestId("split-start-manual")).toBeDisabled();
    await waitFor(() => {
      expect(screen.getByTestId("split-start-ai")).toBeEnabled();
    });
  });

  it("recovers from an options failure with the retry button", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getOptions", { code: "NETWORK", message: "offline", status: 0 });
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    const retry = await screen.findByTestId("split-options-retry");
    await user.click(retry);
    await waitFor(() => {
      expect(screen.queryByTestId("split-options-retry")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("split-step-agent-epic")).toBeInTheDocument();
  });
});

describe("SplitPanel AI generation", () => {
  it("generates every assigned layer in order with execution sub-issues", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.seeds.epic = ["Customer portal epic"];
    client.mock.seeds.story = ["Sign in story"];
    client.mock.seeds.issue = ["Build sign in"];
    client.mock.seeds.sub_issue = ["Write tests"];
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await assignAllAgents(user, ["epic", "story", "issue"]);
    await user.click(screen.getByTestId("split-include-children"));
    await assignAllAgents(user, ["sub_issue"]);
    await user.click(screen.getByTestId("split-start-ai"));

    await screen.findByTestId("split-tree");
    await waitFor(() => {
      const generated = client.mock.calls.filter((call) => call.method === "generate");
      expect(generated.map((call) => (call.args[1] as { step: string }).step)).toEqual([
        "epic",
        "story",
        "issue",
        "sub_issue",
      ]);
    });

    const createCall = client.mock.calls.find((call) => call.method === "createBatch");
    expect(createCall).toBeDefined();
    const input = createCall!.args[0] as {
      steps: Array<{ kind: string; agent_id: string | null }>;
      include_children: boolean;
      existing_primary_id?: string;
    };
    expect(input.include_children).toBe(true);
    expect(input.existing_primary_id).toBeUndefined();
    expect(input.steps).toEqual([
      { kind: "epic", agent_id: AGENT_A_ID },
      { kind: "story", agent_id: AGENT_A_ID },
      { kind: "issue", agent_id: AGENT_A_ID },
      { kind: "sub_issue", agent_id: AGENT_A_ID },
    ]);

    expect(await screen.findByTestId("split-node-e1")).toBeInTheDocument();
    expect(screen.getByTestId("split-node-s1")).toBeInTheDocument();
    expect(screen.getByTestId("split-node-i1")).toBeInTheDocument();
    expect(screen.getByTestId("split-node-sub1")).toBeInTheDocument();
  });

  it("stops generating at the first layer without an assigned agent", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.seeds.epic = ["Manual epic"];
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await assignAllAgents(user, ["epic"]);
    await user.click(screen.getByTestId("split-start-ai"));

    expect(await screen.findByTestId("split-node-e1")).toBeInTheDocument();
    expect(client.mock.calls.filter((call) => call.method === "generate")).toHaveLength(1);
    expect(screen.getByTestId("split-tree")).toBeInTheDocument();
  });

  it("polls a pending layer and shows progress while waiting", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 1;
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await assignAllAgents(user, ["epic"]);
    await user.click(screen.getByTestId("split-start-ai"));

    expect(await screen.findByTestId("split-generating")).toBeInTheDocument();
    expect(await screen.findByTestId("split-progress-epic")).toBeInTheDocument();
    expect(screen.getByTestId("split-step-running")).toBeInTheDocument();

    await screen.findByTestId("split-tree", {}, { timeout: 20000 });
    expect(client.mock.calls.filter((call) => call.method === "getBatch").length).toBeGreaterThanOrEqual(1);
  }, 30000);

  it("shows generation failure, retries the failed step, then opens the editor", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.generation.failGenerations = 1;
    client.mock.seeds.epic = ["Retried epic"];
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await assignAllAgents(user, ["epic"]);
    await user.click(screen.getByTestId("split-start-ai"));

    const failed = await screen.findByTestId("split-generation-failed");
    expect(within(failed).getByText(/Epic/)).toBeInTheDocument();
    expect(screen.getByTestId("split-step-failed")).toBeInTheDocument();

    await user.click(screen.getByTestId("split-retry"));
    await screen.findByTestId("split-node-e1");
    const generated = client.mock.calls.filter((call) => call.method === "generate");
    expect(generated).toHaveLength(2);
    expect((generated[1]!.args[1] as { step: string; retry_of?: number }).retry_of).toBe(1);
  });

  it("switches a failed batch to manual editing and cancels through the API", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.generation.failGenerations = -1;
    const onOpenChange = vi.fn();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client, onOpenChange });

    await assignAllAgents(user, ["epic"]);
    await user.click(screen.getByTestId("split-start-ai"));
    await screen.findByTestId("split-generation-failed");

    await user.click(screen.getByTestId("split-switch-manual"));
    expect(await screen.findByTestId("split-tree")).toBeInTheDocument();
    expect(screen.getByTestId("split-node-e1")).toBeInTheDocument();

    await user.click(screen.getByTestId("split-cancel-batch"));
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "cancel")).toBe(true);
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("cancels an in-flight generation through the API", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 5;
    const onOpenChange = vi.fn();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client, onOpenChange });

    await assignAllAgents(user, ["epic"]);
    await user.click(screen.getByTestId("split-start-ai"));
    await screen.findByTestId("split-generating");

    await user.click(screen.getByTestId("split-cancel-batch"));
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "cancel")).toBe(true);
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});

describe("SplitPanel manual editing and confirm", () => {
  it("edits the tree, validates, confirms, invalidates caches and shows result links", async () => {
    const client = createMockSplitClient();
    const queryClient = createSplitQueryClient();
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
    const onCommitted = vi.fn();
    const onOpenChange = vi.fn();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client, queryClient, onCommitted, onOpenChange });

    await user.click(screen.getByTestId("split-start-manual"));
    expect(await screen.findByTestId("split-tree")).toBeInTheDocument();
    const rootId = "e1";
    expect(screen.getByTestId(`split-node-${rootId}`)).toBeInTheDocument();

    const rootRow = screen.getByTestId(`split-node-${rootId}`);
    // Select the node row (the first main button inside the row).
    const mainButton = within(rootRow).getAllByRole("button")[0]!;
    await user.click(mainButton);
    const titleInput = await screen.findByLabelText("Title");
    await user.clear(titleInput);
    await user.type(titleInput, "Manual epic");
    expect(screen.getByTestId("split-node-e1")).toHaveTextContent("Manual epic");

    // Add a child story and verify the hierarchy.
    await user.click(within(screen.getByTestId("split-node-e1")).getByRole("button", { name: "Add child" }));
    expect(screen.getByTestId("split-node-s1")).toBeInTheDocument();
    expect(screen.getByLabelText("Parent")).toHaveValue("e1");

    // Delete and undo the child.
    await user.click(within(screen.getByTestId("split-node-s1")).getByRole("button", { name: "Delete" }));
    expect(screen.queryByTestId("split-node-s1")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("split-undo-delete"));
    expect(screen.getByTestId("split-node-s1")).toBeInTheDocument();

    // A blank title blocks moving to review.
    await user.click(within(screen.getByTestId("split-node-s1")).getAllByRole("button")[0]!);
    const childTitle = await screen.findByLabelText("Title");
    await user.clear(childTitle);
    await user.click(screen.getByTestId("split-next"));
    expect(await screen.findByTestId("split-edit-blocked")).toBeInTheDocument();
    expect(screen.getAllByText(/Each node needs a title/).length).toBeGreaterThan(0);

    // Restore and move to review.
    await user.type(childTitle, "Child story");
    await user.click(screen.getByTestId("split-next"));
    const preview = await screen.findByTestId("split-confirm-preview");
    expect(preview).toHaveTextContent("Total nodes: 2");
    expect(preview).toHaveTextContent("Stories: 1");
    expect(preview).toHaveTextContent("Added: 1");
    expect(preview).not.toHaveTextContent("{{count}}");
    expect(screen.getByTestId("split-diff-list")).toHaveTextContent("Manual epic");

    // Back to edit and forward again.
    await user.click(screen.getByRole("button", { name: "Back to edit" }));
    await screen.findByTestId("split-tree");
    await user.click(screen.getByTestId("split-next"));
    await screen.findByTestId("split-confirm-preview");

    await user.click(screen.getByTestId("split-confirm"));
    const result = await screen.findByTestId("split-result");
    expect(within(result).getByTestId("split-result-item-e1")).toBeInTheDocument();
    const epicLink = within(screen.getByTestId("split-result-item-e1")).getByRole("link", { name: "Open" });
    expect(epicLink).toHaveAttribute("href", "/acme/collab/epics/created-epic-1");
    const storyLink = within(screen.getByTestId("split-result-item-s1")).getByRole("link", { name: "Open" });
    expect(storyLink).toHaveAttribute("href", "/acme/collab/stories/created-story-2");

    await waitFor(() => {
      expect(onCommitted).toHaveBeenCalledTimes(1);
    });
    expect(invalidateSpy).toHaveBeenCalled();
    const confirmCall = client.mock.calls.find((call) => call.method === "confirm");
    expect(confirmCall).toBeDefined();
    const confirmOptions = confirmCall!.args[2] as { rev: number; idempotencyKey: string };
    expect(confirmOptions.rev).toBeGreaterThan(0);
    expect(confirmOptions.idempotencyKey).toBeTruthy();

    // Closing clears cached split data.
    queryClient.setQueryData(splitKeys.batch({ userId: null, tenantId: "", workspaceId: "ws", projectId: null, version: 1 }, "batch-1"), { stale: true });
    await user.click(screen.getByTestId("split-close"));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(queryClient.getQueryCache().findAll({ queryKey: splitKeys.all })).toHaveLength(0);
  });

  it("saves a draft and surfaces revision conflicts with a reload action", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await user.click(screen.getByTestId("split-start-manual"));
    await screen.findByTestId("split-tree");
    await user.click(within(screen.getByTestId("split-node-e1")).getAllByRole("button")[0]!);
    const titleInput = await screen.findByLabelText("Title");
    await user.type(titleInput, " updated");
    expect(screen.getByTestId("split-save-draft")).toBeEnabled();

    client.mock.failNext("updateTree", { code: "REV_CONFLICT", message: "rev conflict", status: 409 });
    await user.click(screen.getByTestId("split-save-draft"));
    expect(await screen.findByTestId("split-error")).toBeInTheDocument();

    // Subsequent save succeeds.
    await user.click(screen.getByTestId("split-save-draft"));
    await waitFor(() => {
      expect(screen.queryByTestId("split-error")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("split-save-draft")).toBeDisabled();
  });

  it("offers option refresh when confirmation fails with a baseline change", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await user.click(screen.getByTestId("split-start-manual"));
    await screen.findByTestId("split-tree");
    await user.click(screen.getByTestId("split-next"));
    await screen.findByTestId("split-confirm-preview");

    client.mock.failNext("confirm", { code: "BASELINE_CHANGED", message: "baseline changed", status: 409 });
    await user.click(screen.getByTestId("split-confirm"));
    expect(await screen.findByTestId("split-confirm-error")).toBeInTheDocument();

    await user.click(screen.getByTestId("split-refresh-options"));
    expect(await screen.findByTestId("split-step-agent-epic")).toBeInTheDocument();
    expect(client.mock.calls.filter((call) => call.method === "getOptions").length).toBeGreaterThanOrEqual(2);
  });

  it("reloads the latest batch when confirmation fails with a revision conflict", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await user.click(screen.getByTestId("split-start-manual"));
    await screen.findByTestId("split-tree");
    await user.click(screen.getByTestId("split-next"));
    await screen.findByTestId("split-confirm-preview");

    client.mock.failNext("confirm", { code: "REV_CONFLICT", message: "tree conflict", status: 409 });
    await user.click(screen.getByTestId("split-confirm"));
    await screen.findByTestId("split-confirm-error");

    await user.click(screen.getByTestId("split-reload-batch"));
    expect(await screen.findByTestId("split-tree")).toBeInTheDocument();
  });

  it("links to the existing item when confirmation reports ALREADY_LINKED", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    await renderPanel(REQUIREMENT_TARGET, { client });

    await user.click(screen.getByTestId("split-start-manual"));
    await screen.findByTestId("split-tree");
    await user.click(screen.getByTestId("split-next"));
    await screen.findByTestId("split-confirm-preview");

    client.mock.failNext("confirm", {
      code: "ALREADY_LINKED",
      message: "already linked",
      status: 409,
      existingId: "issue-existing",
    });
    await user.click(screen.getByTestId("split-confirm"));
    const link = await screen.findByTestId("split-open-existing");
    expect(link).toHaveAttribute("href", "/acme/issues/issue-existing");
  });

  it("appends sub-issues to a story that already has a main issue", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.seeds.sub_issue = ["Append task"];
    const target: SplitPanelTarget = {
      ...STORY_TARGET,
      existingPrimary: { id: "issue-main", code: "MUL-10", title: "Existing main" },
    };
    const user = userEvent.setup();
    await renderPanel(target, { client });

    expect(await screen.findByTestId("split-append-notice")).toBeInTheDocument();
    expect(screen.getByTestId("split-step-agent-sub_issue")).toBeInTheDocument();
    expect(screen.queryByTestId("split-step-agent-epic")).not.toBeInTheDocument();
    expect(screen.queryByTestId("split-include-children")).not.toBeInTheDocument();
    expect(screen.getByTestId("split-start-manual")).toBeEnabled();

    await assignAllAgents(user, ["sub_issue"], AGENT_B_ID);
    await user.click(screen.getByTestId("split-start-ai"));
    await screen.findByTestId("split-node-sub1");

    const createCall = client.mock.calls.find((call) => call.method === "createBatch");
    expect((createCall!.args[0] as { existing_primary_id?: string }).existing_primary_id).toBe("issue-main");
    const generateCall = client.mock.calls.find((call) => call.method === "generate");
    expect((generateCall!.args[1] as { step: string }).step).toBe("sub_issue");
  });

  it("keeps manual creation available in append mode even when the layer forbids manual", async () => {
    const client = createMockSplitClient();
    client.mock.setOptions("story", "story-1", {
      steps: [{ kind: "sub_issue", default_agent_id: AGENT_A_ID, manual_allowed: false }],
    });
    const target: SplitPanelTarget = {
      ...STORY_TARGET,
      existingPrimary: { id: "issue-main" },
    };
    await renderPanel(target, { client });

    expect(await screen.findByTestId("split-start-manual")).toBeEnabled();
  });
});
