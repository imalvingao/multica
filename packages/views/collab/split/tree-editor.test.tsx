// @vitest-environment jsdom

import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_PREFILL,
  createSplitTreeState,
  type SplitEditableNode,
  type SplitNode,
  type SplitNodeFields,
  type SplitSourceKind,
  type SplitTreeEditState,
} from "@multica/core/collab/split";
import type { Agent, MemberWithUser } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { SplitTreeEditor, type SplitTreeEditorProps } from "./tree-editor";

function makeNode(
  localId: string,
  parentLocalId: string | null,
  kind: SplitNode["kind"],
  title: string,
  fields: Partial<SplitNodeFields> = {},
): SplitNode {
  return {
    local_id: localId,
    parent_local_id: parentLocalId,
    kind,
    reason: "",
    fields: {
      ...SPLIT_FIXTURE_PREFILL,
      title,
      description: "",
      criteria: [],
      solution_refs: [],
      followers: [],
      custom: {},
      comment: null,
      type: kind === "story" ? "user_story" : null,
      ...fields,
    },
  };
}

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
    id: SPLIT_FIXTURE_IDS.agentStory,
    workspace_id: SPLIT_FIXTURE_IDS.workspace,
    name: "Story Bot",
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent,
];

function installApi() {
  setApiInstance({
    request: async () => {
      throw new Error("unexpected api request in tree editor test");
    },
    listWorkspaces: async () => [
      {
        id: SPLIT_FIXTURE_IDS.workspace,
        slug: "acme",
        name: "Acme",
        tenant_id: SPLIT_FIXTURE_IDS.tenant,
        issue_prefix: "REQ",
      },
    ],
    listMembers: async () => MEMBERS,
    listAgents: async () => AGENTS,
  } as unknown as ApiClient);
}

interface HarnessHandle {
  latest: { state: SplitTreeEditState; selectedId: string | null; includeChildren: boolean };
  onCascadeDelete: ReturnType<typeof vi.fn<(removedCount: number) => void>>;
  onNotice: ReturnType<typeof vi.fn<(message: string) => void>>;
  onIncludeChildrenChange: ReturnType<typeof vi.fn<(value: boolean) => void>>;
}

function renderEditor(
  initial: SplitNode[],
  options: {
    sourceKind?: SplitSourceKind;
    selectedId?: string | null;
    includeChildren?: boolean;
    issues?: SplitTreeEditorProps["issues"];
    solutionOptions?: SplitTreeEditorProps["solutionOptions"];
    editable?: boolean;
  } = {},
) {
  let latestRef: HarnessHandle["latest"] = {
    state: createSplitTreeState(initial),
    selectedId: options.selectedId ?? initial[0]?.local_id ?? null,
    includeChildren: options.includeChildren ?? true,
  };
  const handle: HarnessHandle = {
    get latest() {
      return latestRef;
    },
    onCascadeDelete: vi.fn<(removedCount: number) => void>(),
    onNotice: vi.fn<(message: string) => void>(),
    onIncludeChildrenChange: vi.fn<(value: boolean) => void>(),
  };

  function Harness() {
    const [state, setState] = React.useState<SplitTreeEditState>(() =>
      createSplitTreeState(initial),
    );
    const [selectedId, setSelectedId] = React.useState<string | null>(
      options.selectedId ?? initial[0]?.local_id ?? null,
    );
    const [includeChildren, setIncludeChildren] = React.useState(
      options.includeChildren ?? true,
    );
    latestRef = { state, selectedId, includeChildren };
    return (
      <SplitTreeEditor
        sourceKind={options.sourceKind ?? "requirement"}
        state={state}
        onStateChange={setState}
        selectedId={selectedId}
        onSelect={setSelectedId}
        includeChildren={includeChildren}
        onIncludeChildrenChange={(value) => {
          handle.onIncludeChildrenChange(value);
          setIncludeChildren(value);
        }}
        editable={options.editable ?? true}
        issues={options.issues}
        solutionOptions={options.solutionOptions}
        onCascadeDelete={handle.onCascadeDelete}
        onNotice={handle.onNotice}
      />
    );
  }

  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">
        <Harness />
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return {
    ...view,
    onCascadeDelete: handle.onCascadeDelete,
    onNotice: handle.onNotice,
    onIncludeChildrenChange: handle.onIncludeChildrenChange,
    get latest() {
      return latestRef;
    },
    qc,
  };
}

function nodeOf(state: SplitTreeEditState, localId: string): SplitEditableNode {
  const found = state.nodes.find((node) => node.local_id === localId);
  if (!found) throw new Error(`node ${localId} not found`);
  return found as SplitEditableNode;
}

async function pickParentOption(
  user: ReturnType<typeof userEvent.setup>,
  label: RegExp,
) {
  await user.click(screen.getByTestId("split-parent-select"));
  await user.click(await screen.findByRole("option", { name: label }));
}

beforeEach(() => {
  installApi();
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("SplitTreeEditor", () => {
  it("marks descendants review-pending after a parent change and lets a reviewer clear it", async () => {
    const user = userEvent.setup();
    const initial = [
      makeNode("e1", null, "epic", "Epic one"),
      makeNode("e2", null, "epic", "Epic two"),
      makeNode("s1", "e1", "story", "Story one"),
      makeNode("i1", "s1", "issue", "Issue one"),
    ];
    const editor = renderEditor(initial, { selectedId: "s1" });

    await pickParentOption(user, /e2/);

    await waitFor(() => {
      expect(nodeOf(editor.latest.state, "s1").parent_local_id).toBe("e2");
    });
    expect(nodeOf(editor.latest.state, "i1").review_pending).toBe(true);
    expect(nodeOf(editor.latest.state, "s1").review_pending).toBeFalsy();

    const issueNode = screen.getByTestId("split-node-i1");
    expect(within(issueNode).getByText("Needs review")).toBeTruthy();

    await user.click(issueNode);
    const markReviewed = await screen.findByTestId("split-mark-reviewed");
    await user.click(markReviewed);

    await waitFor(() => {
      expect(nodeOf(editor.latest.state, "i1").review_pending).toBe(false);
    });
    expect(within(screen.getByTestId("split-node-i1")).queryByText("Needs review")).toBeNull();
  });

  it("adds child and sibling nodes, cascades deletes, and supports undo/redo", async () => {
    const user = userEvent.setup();
    const initial = [makeNode("e1", null, "epic", "Epic one")];
    const editor = renderEditor(initial, {
      selectedId: "e1",
      includeChildren: true,
    });

    await user.click(screen.getByTestId("split-add-child"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(2));
    expect(nodeOf(editor.latest.state, "s1").parent_local_id).toBe("e1");
    expect(editor.latest.selectedId).toBe("s1");

    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Story child" },
    });
    await waitFor(() => expect(nodeOf(editor.latest.state, "s1").fields.title).toBe("Story child"));

    await user.click(screen.getByTestId("split-add-sibling"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(3));
    expect(editor.latest.selectedId).toBe("s2");
    expect(nodeOf(editor.latest.state, "s2").parent_local_id).toBe("e1");

    await user.click(screen.getByTestId("split-node-s1"));
    await user.click(screen.getByTestId("split-add-child"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(4));
    expect(editor.latest.selectedId).toBe("i1");
    expect(nodeOf(editor.latest.state, "i1").parent_local_id).toBe("s1");

    await user.click(screen.getByTestId("split-node-s1"));
    expect(screen.getByTestId("split-delete").textContent).toContain("2");
    await user.click(screen.getByTestId("split-delete"));

    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(2));
    expect(editor.latest.state.nodes.map((node) => node.local_id)).toEqual(["e1", "s2"]);
    expect(editor.onCascadeDelete).toHaveBeenCalledWith(2);
    expect(editor.onNotice).toHaveBeenCalledWith("Deleted 2 nodes.");

    await user.click(screen.getByTestId("split-undo"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(4));
    expect(nodeOf(editor.latest.state, "i1").parent_local_id).toBe("s1");

    await user.click(screen.getByTestId("split-redo"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(2));

    await user.click(screen.getByTestId("split-undo"));
    await waitFor(() => expect(editor.latest.state.nodes).toHaveLength(4));
  });

  it("edits node fields including criteria, custom JSON, followers, solutions and owner", async () => {
    const user = userEvent.setup();
    const initial = [
      makeNode("e1", null, "epic", "Epic one"),
      makeNode("s1", "e1", "story", "Story one", { followers: [], solution_refs: [] }),
    ];
    const editor = renderEditor(initial, {
      selectedId: "s1",
      solutionOptions: [{ id: SPLIT_FIXTURE_IDS.solution1, name: "Solution One" }],
    });

    const title = screen.getByTestId("split-title-input");
    fireEvent.change(title, { target: { value: "Story renamed" } });
    await waitFor(() => expect(nodeOf(editor.latest.state, "s1").fields.title).toBe("Story renamed"));

    fireEvent.change(screen.getByLabelText("Acceptance criteria"), {
      target: { value: "First line\n\nSecond line" },
    });
    await waitFor(() =>
      expect(nodeOf(editor.latest.state, "s1").fields.criteria).toEqual(["First line", "Second line"]),
    );

    const custom = screen.getByTestId("split-custom-input");
    fireEvent.change(custom, { target: { value: "{not json" } });
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(nodeOf(editor.latest.state, "s1").fields.custom).toEqual({});

    fireEvent.change(custom, { target: { value: '{"risk":"low"}' } });
    await waitFor(() =>
      expect(nodeOf(editor.latest.state, "s1").fields.custom).toEqual({ risk: "low" }),
    );
    expect(screen.queryByRole("alert")).toBeNull();

    const followersFieldset = screen.getByText("Followers").closest("fieldset") as HTMLElement;
    const followerLabel = within(followersFieldset).getByText("Ada Lovelace").closest("label");
    expect(followerLabel).toBeTruthy();
    await user.click(within(followerLabel as HTMLElement).getByRole("checkbox"));
    await waitFor(() =>
      expect(nodeOf(editor.latest.state, "s1").fields.followers).toEqual([SPLIT_FIXTURE_IDS.user]),
    );

    const solutionsFieldset = screen.getByText("Solution versions").closest("fieldset") as HTMLElement;
    const solutionLabel = within(solutionsFieldset).getByText("Solution One").closest("label");
    await user.click(within(solutionLabel as HTMLElement).getByRole("checkbox"));
    await waitFor(() =>
      expect(nodeOf(editor.latest.state, "s1").fields.solution_refs).toEqual([
        SPLIT_FIXTURE_IDS.solution1,
      ]),
    );

    await user.click(screen.getByRole("combobox", { name: "Owner" }));
    await user.click(await screen.findByRole("option", { name: /Story Bot/ }));
    await waitFor(() =>
      expect(nodeOf(editor.latest.state, "s1").fields.owner).toEqual({
        type: "agent",
        id: SPLIT_FIXTURE_IDS.agentStory,
      }),
    );

    await user.click(screen.getByTestId("split-include-children"));
    await waitFor(() => expect(editor.latest.includeChildren).toBe(false));
  });

  it("shows validation issues bound to the selected node and disables editing when read-only", async () => {
    const { rerender } = renderEditor([makeNode("e1", null, "epic", "")], {
      selectedId: "e1",
      issues: [{ local_id: "e1", field: "title", code: "TITLE_REQUIRED" }],
    });
    expect(screen.getByRole("alert").textContent).toContain("TITLE_REQUIRED");
    expect(screen.getByRole("tree")).toBeTruthy();

    cleanup();
    renderEditor([makeNode("e1", null, "epic", "Epic one")], {
      selectedId: "e1",
      editable: false,
    });
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByTestId("split-add-root") as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByTestId("split-add-child") as HTMLButtonElement).disabled).toBe(true);
    expect(rerender).toBeDefined();
  });
});
