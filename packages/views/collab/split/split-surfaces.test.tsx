import { describe, expect, it } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  createMockSplitClient,
  defaultSplitPolicyConfig,
} from "@multica/core/collab/split";
import { SplitEntryButton } from "./split-entry-button";
import { SplitRdStatus } from "./split-rd-status";
import { SplitIssueSourceCard } from "./split-issue-source-card";
import { SplitPolicyEditor } from "./split-policy-editor";
import {
  AGENT_A_ID,
  AGENT_B_ID,
  WORKSPACE_ID,
  renderWithSplit,
} from "./test-utils";

describe("SplitEntryButton", () => {
  it("renders the requirement entry and opens the split panel", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" title="Requirement" code="REQ-1" />,
      { client },
    );

    const button = await screen.findByTestId("split-entry-button");
    expect(button).toHaveTextContent("Create epics with AI");
    expect(button).toBeEnabled();

    await user.click(button);
    expect(await screen.findByTestId("split-panel")).toBeInTheDocument();
    expect(await screen.findByTestId("split-setup")).toBeInTheDocument();
    const calls = client.mock.calls.filter((call) => call.method === "getOptions");
    expect((calls[0]!.args[0] as { sourceKind: string; sourceId: string }).sourceId).toBe("req-1");
  });

  it("uses the epic, story and append labels", async () => {
    renderWithSplit(
      <>
        <SplitEntryButton kind="epic" id="epic-1" title="Epic" code="EPI-1" />
        <SplitEntryButton kind="story" id="story-1" title="Story" code="STO-1" />
        <SplitEntryButton
          kind="story"
          id="story-2"
          title="Story two"
          existingPrimary={{ id: "issue-main", title: "Main" }}
        />
      </>,
    );

    await waitFor(() => {
      expect(screen.getAllByTestId("split-entry-button")).toHaveLength(3);
    });
    const buttons = screen.getAllByTestId("split-entry-button");
    expect(buttons.map((button) => button.textContent)).toEqual([
      "Create stories with AI",
      "Create main issue with AI",
      "Add sub-issues with AI",
    ]);
  });

  it("is disabled with the blocker reason when options reject the source", async () => {
    const client = createMockSplitClient();
    client.mock.setOptions("requirement", "req-1", {
      allowed: false,
      blockers: [{ code: "BASELINE_REQUIRED", field: "baseline" }],
    });
    renderWithSplit(
      <SplitEntryButton kind="requirement" id="req-1" title="Requirement" />,
      { client },
    );

    const button = await screen.findByTestId("split-entry-button");
    expect(button).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "Select a baseline before splitting.",
    );
  });

  it("uses a generic reason when the source is disallowed without blockers", async () => {
    const client = createMockSplitClient();
    client.mock.setOptions("epic", "epic-1", { allowed: false, blockers: [] });
    renderWithSplit(<SplitEntryButton kind="epic" id="epic-1" />, { client });

    expect(await screen.findByTestId("split-entry-reason")).toHaveTextContent(
      "The source does not meet the requirements for splitting.",
    );
  });

  it("stays hidden when the options endpoint fails", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getOptions", { code: "NOT_FOUND", message: "missing", status: 404 });
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" />, { client });

    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getOptions")).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-entry-button")).not.toBeInTheDocument();
    });
  });

  it("stays hidden outside a workspace route", async () => {
    const client = createMockSplitClient();
    renderWithSplit(<SplitEntryButton kind="requirement" id="req-1" />, { client, slug: null });
    expect(screen.queryByTestId("split-entry-button")).not.toBeInTheDocument();
    expect(client.mock.calls).toHaveLength(0);
  });
});

describe("SplitRdStatus", () => {
  const progress = {
    value: "in_progress",
    updated_at: "2026-12-30T10:00:00Z",
    sync_status: "pending",
    event_id: "evt-1",
  };

  it("shows progress, sync state and node count from the requirement trace", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", {
      nodes: [
        { kind: "epic", id: "epic-1", code: "EPI-1", title: "Epic", rev: null, status: "in_progress", url: null },
        { kind: "story", id: "story-1", code: "STO-1", title: "Story", rev: null, status: "todo", url: null },
      ],
      edges: [],
      progress,
      next_cursor: null,
    });
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });

    expect(await screen.findByTestId("split-rd-status")).toBeInTheDocument();
    expect(screen.getByTestId("split-rd-value")).toHaveTextContent("in_progress");
    expect(screen.getByTestId("split-rd-sync")).toHaveTextContent("pending");
    expect(screen.getByText("Tracked nodes: 2")).toBeInTheDocument();
    expect(screen.getByTestId("split-rd-retry")).toBeInTheDocument();
  });

  it("retries a pending sync event and refreshes the trace", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", {
      nodes: [],
      edges: [],
      progress,
      next_cursor: null,
    });
    const user = userEvent.setup();
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });

    await screen.findByTestId("split-rd-status");
    const traceCallsBefore = client.mock.calls.filter((call) => call.method === "getTrace").length;
    await user.click(screen.getByTestId("split-rd-retry"));

    expect(await screen.findByTestId("split-rd-retried")).toBeInTheDocument();
    const retryCall = client.mock.calls.find((call) => call.method === "retryEvent");
    expect(retryCall).toBeDefined();
    expect(retryCall!.args[0]).toBe("evt-1");
    expect((retryCall!.args[1] as { idempotencyKey: string }).idempotencyKey).toBeTruthy();
    await waitFor(() => {
      expect(client.mock.calls.filter((call) => call.method === "getTrace").length).toBeGreaterThan(traceCallsBefore);
    });
  });

  it("shows a localized error when the sync retry fails", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", {
      nodes: [],
      edges: [],
      progress,
      next_cursor: null,
    });
    client.mock.failNext("retryEvent", { code: "NETWORK", message: "offline", status: 0 });
    const user = userEvent.setup();
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });

    await screen.findByTestId("split-rd-status");
    await user.click(screen.getByTestId("split-rd-retry"));
    expect(await screen.findByTestId("split-rd-retry-error")).toHaveTextContent(
      "Network request failed. Check your connection and try again.",
    );
  });

  it("hides the retry control once sync is complete", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", {
      nodes: [],
      edges: [],
      progress: { ...progress, sync_status: "synced" },
      next_cursor: null,
    });
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });

    await screen.findByTestId("split-rd-status");
    expect(screen.queryByTestId("split-rd-retry")).not.toBeInTheDocument();
  });

  it("refreshes the trace on demand", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", {
      nodes: [],
      edges: [],
      progress,
      next_cursor: null,
    });
    const user = userEvent.setup();
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });

    await screen.findByTestId("split-rd-status");
    const before = client.mock.calls.filter((call) => call.method === "getTrace").length;
    await user.click(screen.getByTestId("split-rd-refresh"));
    await waitFor(() => {
      expect(client.mock.calls.filter((call) => call.method === "getTrace").length).toBeGreaterThan(before);
    });
  });

  it("stays hidden without progress or when the trace request fails", async () => {
    const client = createMockSplitClient();
    renderWithSplit(<SplitRdStatus requirementId="req-1" />, { client });
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    expect(screen.queryByTestId("split-rd-status")).not.toBeInTheDocument();
  });

  it("stays hidden when the trace request fails", async () => {
    const failing = createMockSplitClient();
    failing.mock.failNext("getTrace", { code: "NETWORK", message: "offline", status: 0 });
    renderWithSplit(<SplitRdStatus requirementId="req-2" />, { client: failing });
    await waitFor(() => {
      expect(failing.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    expect(screen.queryByTestId("split-rd-status")).not.toBeInTheDocument();
  });
});

describe("SplitIssueSourceCard", () => {
  it("renders linked source nodes, primary badge, statuses, links and sync state", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("issue", "issue-1", {
      nodes: [
        { kind: "requirement", id: "req-1", code: "REQ-1", title: "Requirement", rev: 1, status: "in_progress", url: null },
        { kind: "epic", id: "epic-1", code: "EPI-1", title: "Epic", rev: 1, status: "active", url: null },
        { kind: "story", id: "story-1", code: "STO-1", title: "Story", rev: 1, status: "active", url: null },
        { kind: "issue", id: "issue-1", code: "MUL-1", title: "Self", rev: 1, status: "in_progress", url: null },
        { kind: "issue", id: "issue-2", code: "MUL-2", title: "Sibling", rev: 1, status: "todo", url: null },
        { kind: "sub_issue", id: "sub-1", code: "MUL-3", title: "Sub task", rev: 1, status: "todo", url: null },
        { kind: "sink", id: "sink-1", code: null, title: "External sink", rev: null, status: null, url: "https://example.test/sink" },
      ],
      edges: [
        { from: "story:story-1", to: "issue:issue-1", type: "split", primary: true },
      ],
      progress: { value: "in_progress", updated_at: null, sync_status: "synced" },
      next_cursor: "cursor-next",
    });
    renderWithSplit(<SplitIssueSourceCard issueId="issue-1" />, { client });

    const card = await screen.findByTestId("split-issue-source-card");
    expect(within(card).getByTestId("split-source-node-requirement")).toHaveTextContent("REQ-1");
    expect(within(card).getByTestId("split-source-node-story")).toHaveTextContent("Primary");
    expect(within(card).getByTestId("split-source-node-epic")).not.toHaveTextContent("Primary");
    expect(within(card).queryByTestId("split-source-node-sink")).toBeInTheDocument();
    const sinkNode = within(card).getByTestId("split-source-node-sink");
    expect(sinkNode).toHaveTextContent("External sink");
    expect(within(sinkNode).getByRole("link", { name: /External sink/ })).toHaveAttribute(
      "href",
      "https://example.test/sink",
    );

    // The issue itself is excluded from its source list.
    const issueNodes = within(card).getAllByTestId("split-source-node-issue");
    expect(issueNodes).toHaveLength(1);
    expect(issueNodes[0]).toHaveTextContent("MUL-2");

    const requirementLink = within(card).getByRole("link", { name: /REQ-1/ });
    expect(requirementLink).toHaveAttribute("href", "/acme/collab/requirements/req-1");
    const epicLink = within(card).getByRole("link", { name: /EPI-1/ });
    expect(epicLink).toHaveAttribute("href", "/acme/collab/epics/epic-1");
    const storyLink = within(card).getByRole("link", { name: /STO-1/ });
    expect(storyLink).toHaveAttribute("href", "/acme/collab/stories/story-1");
    const siblingLink = within(card).getByRole("link", { name: /MUL-2/ });
    expect(siblingLink).toHaveAttribute("href", "/acme/issues/MUL-2");
    const subLink = within(card).getByRole("link", { name: /MUL-3/ });
    expect(subLink).toHaveAttribute("href", "/acme/issues/MUL-3");

    expect(within(card).getByTestId("split-source-sync")).toHaveTextContent("synced");
    expect(within(card).getByTestId("split-source-partial")).toBeInTheDocument();
  });

  it("hides the card when only the issue itself appears in the trace", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("issue", "issue-1", {
      nodes: [{ kind: "issue", id: "issue-1", code: "MUL-1", title: "Self", rev: 1, status: null, url: null }],
      edges: [],
      progress: null,
      next_cursor: null,
    });
    renderWithSplit(<SplitIssueSourceCard issueId="issue-1" />, { client });
    expect(screen.queryByTestId("split-issue-source-card")).not.toBeInTheDocument();
  });

  it("hides the card when the issue has no split trace", async () => {
    const client = createMockSplitClient();
    renderWithSplit(<SplitIssueSourceCard issueId="issue-9" />, { client });
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    expect(screen.queryByTestId("split-issue-source-card")).not.toBeInTheDocument();
  });
});

describe("SplitPolicyEditor", () => {
  it("loads the default policy, tracks dirty state and saves with revision and idempotency key", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" />, { client });

    expect(await screen.findByText("AI split policy")).toBeInTheDocument();
    expect(screen.getByTestId("split-policy-state")).toHaveTextContent("No changes");
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();
    expect(screen.getByTestId("split-policy-enabled")).toBeChecked();

    const agentSelect = screen.getByTestId("split-policy-agent-epic") as HTMLSelectElement;
    expect(within(agentSelect).getByRole("option", { name: "Analyst agent" })).toBeInTheDocument();
    await user.selectOptions(agentSelect, AGENT_B_ID);
    expect(screen.getByTestId("split-policy-state")).toHaveTextContent("Unsaved changes");
    expect(screen.getByTestId("split-policy-save")).toBeEnabled();

    const mappingInput = screen.getByTestId("split-policy-map-story_to_epic-active");
    await user.clear(mappingInput);
    await user.type(mappingInput, "in_review");

    await user.click(screen.getByTestId("split-policy-save"));
    await waitFor(() => {
      expect(screen.getByTestId("split-policy-state")).toHaveTextContent("Saved");
    });
    const putCall = client.mock.calls.find((call) => call.method === "putPolicy");
    expect(putCall).toBeDefined();
    expect(putCall!.args[0]).toBe("tpl-1");
    const config = putCall!.args[1] as ReturnType<typeof defaultSplitPolicyConfig>;
    expect(config.agents.epic).toBe(AGENT_B_ID);
    expect(config.story_to_epic.active).toBe("in_review");
    const options = putCall!.args[2] as { rev: number; idempotencyKey: string };
    expect(options.rev).toBe(1);
    expect(options.idempotencyKey).toBeTruthy();
    expect(client.mock.policies.get("tpl-1")?.rev).toBe(2);
  });

  it("toggles the enabled switch and treats it as a change", async () => {
    const client = createMockSplitClient();
    const user = userEvent.setup();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" />, { client });

    await screen.findByText("AI split policy");
    const toggle = screen.getByTestId("split-policy-enabled");
    await user.click(toggle);
    expect(screen.getByTestId("split-policy-state")).toHaveTextContent("Unsaved changes");
    await user.click(screen.getByTestId("split-policy-save"));
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(true);
    });
    const config = client.mock.policies.get("tpl-1")?.config;
    expect(config?.enabled).toBe(false);
  });

  it("surfaces a revision conflict and reloads the latest policy", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("putPolicy", { code: "REV_CONFLICT", message: "conflict", status: 409 });
    const user = userEvent.setup();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" />, { client });

    await screen.findByText("AI split policy");
    await user.selectOptions(screen.getByTestId("split-policy-agent-story"), AGENT_A_ID);
    await user.click(screen.getByTestId("split-policy-save"));

    expect(await screen.findByTestId("split-policy-error")).toHaveTextContent(
      "This draft was changed elsewhere. Reload the latest version.",
    );
    const reload = screen.getByTestId("split-policy-reload");
    await user.click(reload);
    await waitFor(() => {
      expect(screen.queryByTestId("split-policy-error")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("split-policy-state")).toHaveTextContent("No changes");
  });

  it("renders a read-only view without save or editable controls", async () => {
    const client = createMockSplitClient();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" readOnly />, { client });

    await screen.findByText("AI split policy");
    expect(screen.getByTestId("split-policy-readonly")).toBeInTheDocument();
    expect(screen.queryByTestId("split-policy-save")).not.toBeInTheDocument();
    expect(screen.getByTestId("split-policy-enabled")).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByTestId("split-policy-agent-epic")).toBeDisabled();
    expect(screen.getByTestId("split-policy-map-story_to_epic-draft")).toBeDisabled();
  });

  it("hides itself when the template has no split policy", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getPolicy", { code: "NOT_FOUND", message: "missing", status: 404 });
    renderWithSplit(<SplitPolicyEditor templateId="tpl-missing" />, { client });

    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getPolicy")).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-policy-editor")).not.toBeInTheDocument();
    });
  });

  it("shows a load error and recovers with retry", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getPolicy", { code: "NETWORK", message: "offline", status: 0 });
    const user = userEvent.setup();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" />, { client });

    expect(await screen.findByTestId("split-policy-retry")).toBeInTheDocument();
    await user.click(screen.getByTestId("split-policy-retry"));
    await waitFor(() => {
      expect(screen.getByTestId("split-policy-state")).toHaveTextContent("No changes");
    });
  });

  it("does not render inside a non-workspace context", async () => {
    const client = createMockSplitClient();
    renderWithSplit(<SplitPolicyEditor templateId="tpl-1" />, { client, slug: null });
    expect(screen.queryByTestId("split-policy-editor")).not.toBeInTheDocument();
    expect(client.mock.calls).toHaveLength(0);
    expect(WORKSPACE_ID).toBeTruthy();
  });
});
