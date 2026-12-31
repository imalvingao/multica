import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  validateTemplateConfig,
  type CollabTemplateConfig,
} from "@multica/core/collab";
import { renderWithI18n } from "../test/i18n";
import {
  editorFromInherited,
  editorFromOwn,
  editorFromVersion,
  editorNew,
  editorCanActivate,
  editorCanArchive,
  editorCanUpdate,
  isEditorDirty,
  isEditorRecordEditable,
  updateEditorDraft,
  type CollabEditorModel,
} from "./helpers";
import { TemplateEditor } from "./template-editor";
import {
  QA_USER_ID,
  TENANT_SCOPE,
  WORKSPACE_SCOPE,
  makeFeatureConfig,
  makeFeatureRecord,
} from "./test-fixtures";

const pickerFixtures = vi.hoisted(() => ({
  options: [
    {
      kind: "user",
      id: "00000000-0000-4000-8000-000000000001",
      label: "QA User",
      hint: "qa@example.test",
    },
    {
      kind: "user",
      id: "00000000-0000-4000-8000-000000000002",
      label: "Owner User",
      hint: "owner@example.test",
    },
  ] as Array<{ kind: string; id: string; label: string; hint?: string }>,
}));

vi.mock("@multica/core/collab/pickers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/pickers")>();
  const find = (kind: string, id: string) =>
    pickerFixtures.options.find(
      (item) => item.kind === kind && item.id.toLowerCase() === id.toLowerCase(),
    ) ?? null;
  return {
    ...actual,
    loadPickerPage: async (kind: string, input: { q?: string | null }) => {
      const q = (input.q ?? "").trim().toLowerCase();
      const items = pickerFixtures.options.filter(
        (item) =>
          item.kind === kind &&
          (!q ||
            item.label.toLowerCase().includes(q) ||
            item.id.toLowerCase().includes(q) ||
            (item.hint ?? "").toLowerCase().includes(q)),
      );
      return { items, nextCursor: null };
    },
    resolvePickerOption: async (kind: string, id: string) => find(kind, id),
  };
});

function Harness({
  initial,
  readOnly,
  permissionBlocked = false,
  onSave = vi.fn(),
  onActivate = vi.fn(),
  onArchive = vi.fn(),
  onOverride = vi.fn(),
  onNewVersion,
}: {
  initial: CollabEditorModel;
  readOnly?: boolean;
  permissionBlocked?: boolean;
  onSave?: () => void;
  onActivate?: () => void;
  onArchive?: () => void;
  onOverride?: () => void;
  onNewVersion?: () => void;
}) {
  const [editor, setEditor] = React.useState(initial);
  const qc = React.useMemo(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
    [],
  );
  const resolvedReadOnly = readOnly ?? !isEditorRecordEditable(initial);
  const issues = validateTemplateConfig(editor.draft);
  const dirty = isEditorDirty(editor);
  const canUpdate = editorCanUpdate(editor, permissionBlocked);
  const canActivate = editorCanActivate(editor, permissionBlocked);
  const canArchive = editorCanArchive(editor, permissionBlocked);
  const startsNewDraft =
    editor.mode === "new" || editor.mode === "override" || editor.mode === "version";
  const canSubmit = canUpdate && issues.length === 0 && (dirty || startsNewDraft);
  return (
    <QueryClientProvider client={qc}>
      <TemplateEditor
        editor={editor}
        scope={editor.draft.scope}
        readOnly={resolvedReadOnly}
        canUpdate={canUpdate}
        canActivate={canActivate}
        canArchive={canArchive}
        permissionBlocked={permissionBlocked}
        issues={issues}
        pending={false}
        canSubmit={canSubmit}
        onDraftChange={(mutate) =>
          setEditor((current) => updateEditorDraft(current, mutate) ?? current)
        }
        onSave={onSave}
        onActivate={onActivate}
        onArchive={onArchive}
        onOverride={onOverride}
        onNewVersion={onNewVersion}
      />
      <pre data-testid="draft">{JSON.stringify(editor.draft)}</pre>
    </QueryClientProvider>
  );
}

function draft(): CollabTemplateConfig {
  const node = screen.getByTestId("draft");
  return JSON.parse(node.textContent ?? "{}") as CollabTemplateConfig;
}

async function addComboValue(
  user: ReturnType<typeof userEvent.setup>,
  combobox: HTMLElement,
  value: string,
) {
  await user.type(combobox, value);
  await user.keyboard("{Enter}");
  await user.keyboard("{Escape}");
}

async function chooseUser(
  user: ReturnType<typeof userEvent.setup>,
  picker: HTMLElement,
  name: RegExp | string = /QA User/,
) {
  await user.click(picker);
  await user.click(await screen.findByRole("option", { name }));
}

function renderEditor(
  initial: CollabEditorModel,
  options: {
    readOnly?: boolean;
    permissionBlocked?: boolean;
    onSave?: () => void;
    onActivate?: () => void;
    onArchive?: () => void;
    onOverride?: () => void;
    onNewVersion?: () => void;
    locale?: "en" | "zh-Hans";
  } = {},
) {
  return renderWithI18n(<Harness initial={initial} {...options} />, {
    locale: options.locale,
  });
}

function ownDraftEditor(overrides: { typeName?: string } = {}) {
  return editorFromOwn(
    makeFeatureRecord("tpl-1", WORKSPACE_SCOPE, {
      rev: 2,
      state: "draft",
      ...overrides,
    }),
    WORKSPACE_SCOPE,
  );
}

function ownActiveEditor() {
  return editorFromOwn(
    makeFeatureRecord("tpl-1", WORKSPACE_SCOPE, { rev: 3, state: "active", version: 2 }),
    WORKSPACE_SCOPE,
  );
}

afterEach(() => {
  cleanup();
});

describe("TemplateEditor basics, validation, and lifecycle actions", () => {
  it("shows own draft basics and enables saving only after a valid change", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    renderEditor(ownDraftEditor(), { onSave });

    expect(screen.getByText("Configure Feature")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toHaveValue("feature");
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.getByText("Shown in lists and pickers. Required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
    expect(screen.getByText("Draft only — no active version yet")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    const save = screen.getByRole("button", { name: "Save template" });
    expect(save).toBeEnabled();
    await user.click(save);
    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it("blocks invalid type basics for new-version drafts and restores validity", async () => {
    const user = userEvent.setup();
    const source = makeFeatureRecord("tpl-1", WORKSPACE_SCOPE, {
      rev: 4,
      state: "active",
      version: 2,
    });
    renderEditor(editorFromVersion(source, WORKSPACE_SCOPE));

    expect(screen.getByText("New version of Feature")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeEnabled();
    expect(screen.getByLabelText("Type code")).toHaveValue("feature");

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "" } });
    expect(screen.getByText("Type code is required.")).toBeInTheDocument();
    expect(screen.getByText("Fix 1 validation issue(s) before saving.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "Bad Type" } });
    expect(
      screen.getByText(
        "Type code must start with a lowercase letter and use lowercase letters, digits, hyphens, or underscores.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "feature" } });
    await waitFor(() =>
      expect(screen.queryByText(/validation issue\(s\) before saving/)).toBeNull(),
    );
    // Back to the original baseline: clean, but a new version can still be saved.
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();

    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "" } });
    expect(screen.getByText("Display name is required.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v3" } });
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Save template" }));
  });

  it("shows validation pills on tabs and localized validation copy", async () => {
    const user = userEvent.setup();
    const config = makeFeatureConfig(WORKSPACE_SCOPE);
    config.states[0]!.name = "";
    config.fields[0]!.options = [];
    const record = makeFeatureRecord("tpl-invalid", WORKSPACE_SCOPE, {
      state: "draft",
      rev: 1,
    });
    record.states = config.states;
    record.fields = config.fields;
    renderEditor(editorFromOwn(record, WORKSPACE_SCOPE));

    expect(screen.getByText("State draft needs a name.")).toBeInTheDocument();
    expect(screen.getByText("Field impact needs at least one option.")).toBeInTheDocument();
    const statesTab = screen.getByRole("tab", { name: /States/ });
    expect(within(statesTab).getByText("1 issue(s)")).toBeInTheDocument();
    expect(within(screen.getByRole("tab", { name: /Fields/ })).getByText(/issue\(s\)/)).toBeInTheDocument();

    cleanup();
    renderEditor(
      editorFromOwn(
        {
          ...makeFeatureRecord("tpl-invalid-zh", WORKSPACE_SCOPE, { state: "draft" }),
          states: config.states,
          fields: makeFeatureConfig(WORKSPACE_SCOPE).fields,
        },
        WORKSPACE_SCOPE,
      ),
      { locale: "zh-Hans" },
    );
    expect(screen.getByText(/保存前请修复/)).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /状态/ })).toBeInTheDocument();
    expect(screen.getByText("状态 draft 需要名称。")).toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: /状态/ }));
    expect(screen.getAllByLabelText(/状态码/)).toHaveLength(10);
  });

  it("shows inherited templates read-only with an override action", async () => {
    const user = userEvent.setup();
    const onOverride = vi.fn();
    const record = makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3 });
    renderEditor(editorFromInherited(record, WORKSPACE_SCOPE, "tenant"), {
      readOnly: true,
      onOverride,
    });

    expect(screen.getByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getAllByText("Inherited · Tenant default").length).toBeGreaterThan(0);
    expect(
      screen.getByText(
        "This scope inherits the active template from Tenant default. Overrides saved here apply only to this scope.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Tenant default (rev 3)")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Deactivate" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(onOverride).toHaveBeenCalledTimes(1);
  });

  it("hides inherited override and editing controls when permission is blocked", () => {
    const record = makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3 });
    renderEditor(editorFromInherited(record, WORKSPACE_SCOPE, "tenant"), {
      readOnly: true,
      permissionBlocked: true,
    });
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Override in this scope" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();

    cleanup();
    renderEditor(ownDraftEditor(), { permissionBlocked: true });
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Activate" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Archive draft" })).toBeNull();
  });

  it("respects independently granted allowed_actions for draft records", () => {
    const archiveOnly = makeFeatureRecord("tpl-archive", WORKSPACE_SCOPE, {
      state: "draft",
      allowedActions: ["archive"],
    });
    renderEditor(editorFromOwn(archiveOnly, WORKSPACE_SCOPE));
    expect(
      screen.getByText("You do not have permission to edit this template version."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Activate" })).toBeNull();
    expect(screen.getByRole("button", { name: "Archive draft" })).toBeEnabled();
  });

  it("activates, saves, and archives own drafts based on state and allowed actions", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const onArchive = vi.fn();
    const onSave = vi.fn();
    renderEditor(ownDraftEditor(), { onActivate, onArchive, onSave });

    const activate = screen.getByRole("button", { name: "Activate" });
    expect(activate).toBeEnabled();
    await user.click(activate);
    expect(onActivate).toHaveBeenCalledTimes(1);

    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    expect(screen.getByText("Save your changes before activating this version.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Activate" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Archive draft" }));
    expect(onArchive).toHaveBeenCalledTimes(1);
  });

  it("hides activate and archive when allowed_actions omits them", () => {
    const updateOnly = makeFeatureRecord("tpl-update", WORKSPACE_SCOPE, {
      state: "draft",
      allowedActions: ["update"],
    });
    renderEditor(editorFromOwn(updateOnly, WORKSPACE_SCOPE));
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Activate" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Archive draft" })).toBeNull();
  });

  it("shows active versions as immutable with deactivation and new-version actions", async () => {
    const user = userEvent.setup();
    const onNewVersion = vi.fn();
    const onArchive = vi.fn();
    renderEditor(ownActiveEditor(), { onNewVersion, onArchive });

    expect(screen.getByText("Active template Feature")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Active versions are immutable. Deactivate this version or create a new version to make changes.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("This scope · v2 (rev 3)")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "New version" }));
    expect(onNewVersion).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Deactivate" }));
    expect(onArchive).toHaveBeenCalledTimes(1);

    cleanup();
    const noArchive = makeFeatureRecord("tpl-active", WORKSPACE_SCOPE, {
      state: "active",
      allowedActions: [],
    });
    renderEditor(editorFromOwn(noArchive, WORKSPACE_SCOPE), { onNewVersion });
    expect(screen.queryByRole("button", { name: "Deactivate" })).toBeNull();
    expect(screen.getByRole("button", { name: "New version" })).toBeEnabled();
  });

  it("shows archived versions read-only and offers new version only", () => {
    const archived = makeFeatureRecord("tpl-archived", WORKSPACE_SCOPE, {
      state: "archived",
      version: 3,
      allowedActions: [],
    });
    renderEditor(editorFromOwn(archived, WORKSPACE_SCOPE), { onNewVersion: vi.fn() });
    expect(screen.getByText("Archived template Feature")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Archived versions are read-only and never effective. Create a new version and activate it to use this configuration again.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Archived — not effective")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Deactivate" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.getByRole("button", { name: "New version" })).toBeEnabled();
  });

  it("renders new templates from defaults with editable type code", () => {
    renderEditor(editorNew(WORKSPACE_SCOPE));
    expect(screen.getByText("New template")).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeEnabled();
    expect(screen.getByLabelText("Type code")).toHaveValue("");
    expect(screen.getByText("Add at least one transition.")).toBeInTheDocument();
    expect(screen.getByText("No active version")).toBeInTheDocument();
  });
});

describe("TemplateEditor states and transition matrix tabs", () => {
  it("edits states, enforces single initial/baseline flags, and field visibility rules", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: /States/ }));
    expect(await screen.findByText("State set")).toBeInTheDocument();
    expect(screen.getAllByLabelText(/^State code /)).toHaveLength(10);

    const initialSwitches = screen.getAllByRole("switch", { name: "Initial" });
    await user.click(initialSwitches[1]!);
    expect(draft().states[0]!.initial).toBe(false);
    expect(draft().states[1]!.initial).toBe(true);
    expect(
      screen.getByText("State draft is not reachable from the initial state."),
    ).toBeInTheDocument();
    await user.click(screen.getAllByRole("switch", { name: "Initial" })[0]!);
    expect(draft().states[0]!.initial).toBe(true);
    expect(draft().states[1]!.initial).toBe(false);
    await waitFor(() =>
      expect(screen.queryByText(/is not reachable from the initial state/)).toBeNull(),
    );

    const baselineSwitches = screen.getAllByRole("switch", { name: "Baseline confirmed" });
    await user.click(baselineSwitches[0]!);
    expect(draft().states[4]!.baseline_confirmed).toBe(false);
    expect(draft().states[0]!.baseline_confirmed).toBe(true);
    expect(
      screen.getByText("The initial state cannot also be baseline-confirmed."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    await user.click(screen.getAllByRole("switch", { name: "Baseline confirmed" })[4]!);
    expect(draft().states[4]!.baseline_confirmed).toBe(true);
    await waitFor(() =>
      expect(screen.queryByText("The initial state cannot also be baseline-confirmed.")).toBeNull(),
    );

    // State-level editable/visible field rules and empty-set semantics.
    const editableGroups = screen.getAllByRole("group", { name: "Editable fields in this state" });
    const visibleGroups = screen.getAllByRole("group", { name: "Visible fields in this state" });
    expect(
      within(editableGroups[0]!).getByText(
        "Empty means no field is editable in this state.",
      ),
    ).toBeInTheDocument();
    expect(
      within(visibleGroups[0]!).getByText(
        "Empty means all fields are visible in this state.",
      ),
    ).toBeInTheDocument();
    await user.click(within(editableGroups[0]!).getByRole("checkbox", { name: "Impact (impact)" }));
    expect(draft().states[0]!.editable_fields).toEqual(["impact"]);
    await user.click(within(visibleGroups[0]!).getByRole("checkbox", { name: "title" }));
    expect(draft().states[0]!.visible_fields).toEqual(["title"]);
    expect(
      screen.getByText("State draft has editable field impact that is not listed as visible."),
    ).toBeInTheDocument();
    await user.click(within(visibleGroups[0]!).getByRole("checkbox", { name: "Impact (impact)" }));
    await waitFor(() =>
      expect(
        screen.queryByText("State draft has editable field impact that is not listed as visible."),
      ).toBeNull(),
    );

    // Adding an incomplete state fails validation; removing it restores validity.
    await user.click(screen.getByRole("button", { name: "Add state" }));
    expect(screen.getAllByLabelText(/^State code /)).toHaveLength(11);
    expect(screen.getByText("State code is required.")).toBeInTheDocument();
    expect(screen.getByText("State 11 needs a name.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    const codes = screen.getAllByLabelText(/^State code /);
    fireEvent.change(codes[10]!, { target: { value: "Bad Code" } });
    expect(
      screen.getByText(
        "State code Bad Code must start with a lowercase letter and use lowercase letters, digits, hyphens, or underscores.",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Remove state Bad Code" }));
    expect(screen.getAllByLabelText(/^State code /)).toHaveLength(10);
    await waitFor(() =>
      expect(screen.queryByText(/State code is required/)).toBeNull(),
    );
  }, 20000);

  it("edits transitions: states, label, comments, handover receiver scope, fields, and typed defaults", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: /Transitions/ }));
    expect(await screen.findByText("Transition matrix")).toBeInTheDocument();

    expect(screen.getAllByRole("combobox", { name: "From state" })[0]).toHaveTextContent("Draft");
    expect(screen.getAllByRole("combobox", { name: "To state" })[0]).toHaveTextContent("Clarifying");
    expect(screen.getAllByRole("switch", { name: "Comment required" })[0]).toBeChecked();
    expect(screen.getAllByRole("switch", { name: "Handover required" })[0]).toBeChecked();
    expect(screen.getAllByLabelText("Receiver roles")[0]).toHaveValue("");
    expect(screen.getByRole("button", { name: "Remove pm" })).toBeInTheDocument();
    const receiverKinds = screen.getByRole("group", { name: "Receiver kinds" });
    expect(within(receiverKinds).getByRole("checkbox", { name: "User" })).toBeChecked();
    expect(within(receiverKinds).getByRole("checkbox", { name: "Agent" })).not.toBeChecked();

    fireEvent.change(screen.getAllByLabelText("Transition label")[0]!, {
      target: { value: "Clarify request" },
    });
    await user.click(screen.getByRole("button", { name: "Remove pm" }));
    const receiverRoles = screen.getAllByLabelText("Receiver roles")[0]!;
    await addComboValue(user, receiverRoles, "qa");
    await addComboValue(user, receiverRoles, "tech_lead");
    await chooseUser(
      user,
      screen.getByRole("combobox", { name: "Receiver user IDs" }),
    );
    await user.click(within(receiverKinds).getByRole("checkbox", { name: "Agent" }));
    await user.click(within(receiverKinds).getByRole("checkbox", { name: "User" }));
    expect(draft().edges[0]).toMatchObject({
      label: "Clarify request",
      required_fields: ["title", "impact"],
      editable_fields: ["title", "impact"],
      receiver_scope: { kinds: ["agent"], roles: ["qa", "tech_lead"], user_ids: [QA_USER_ID] },
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    // Required fields must be editable.
    const requiredGroups = screen.getAllByRole("group", { name: "Required fields" });
    const editableGroups = screen.getAllByRole("group", { name: "Editable fields" });
    expect(
      within(editableGroups[0]!).getByText(
        "Empty means no field is editable on this transition.",
      ),
    ).toBeInTheDocument();
    await user.click(within(requiredGroups[0]!).getByRole("checkbox", { name: "title" }));
    expect(draft().edges[0]!.required_fields).toEqual(["impact"]);
    await user.click(within(editableGroups[0]!).getByRole("checkbox", { name: "title" }));
    await user.click(within(requiredGroups[0]!).getByRole("checkbox", { name: "title" }));
    expect(
      screen.getByText(
        "Required field title on draft → clarifying must also be editable.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    await user.click(within(editableGroups[0]!).getByRole("checkbox", { name: "title" }));
    await waitFor(() =>
      expect(screen.queryByText(/must also be editable/)).toBeNull(),
    );

    // Typed defaults: edit existing text and select defaults, add and remove one.
    fireEvent.change(screen.getByLabelText("Value priority"), { target: { value: "urgent" } });
    await user.click(screen.getByRole("combobox", { name: "Value impact" }));
    await user.click(await screen.findByRole("option", { name: "low" }));
    expect(draft().edges[0]!.defaults).toEqual({ priority: "urgent", impact: "low" });
    await user.click(screen.getAllByRole("button", { name: "Add default" })[0]!);
    fireEvent.change(screen.getByLabelText("Value title"), { target: { value: "Release" } });
    expect(draft().edges[0]!.defaults).toEqual({
      priority: "urgent",
      impact: "low",
      title: "Release",
    });
    await user.click(screen.getByRole("button", { name: "Remove default title" }));
    expect(draft().edges[0]!.defaults).toEqual({ priority: "urgent", impact: "low" });

    // Changing to-state to itself triggers self-loop validation, then restores.
    await user.click(screen.getAllByRole("combobox", { name: "To state" })[0]!);
    await user.click(await screen.findByRole("option", { name: "Draft (draft)" }));
    expect(draft().edges[0]!.to).toBe("draft");
    expect(screen.getByText("Transition draft → draft cannot loop to the same state.")).toBeInTheDocument();
    await user.click(screen.getAllByRole("combobox", { name: "To state" })[0]!);
    await user.click(await screen.findByRole("option", { name: "Clarifying (clarifying)" }));
    await waitFor(() => expect(screen.queryByText(/cannot loop/)).toBeNull());

    // Turn handover off: receiver scope clears and panel disappears.
    await user.click(screen.getAllByRole("switch", { name: "Handover required" })[0]!);
    expect(draft().edges[0]!.handover_required).toBe(false);
    expect(draft().edges[0]!.receiver_scope).toBeUndefined();
    expect(screen.queryByRole("group", { name: "Receiver kinds" })).toBeNull();
    await user.click(screen.getAllByRole("switch", { name: "Comment required" })[0]!);
    expect(draft().edges[0]!.comment_required).toBe(false);
  }, 20000);

  it("adds transitions with validation errors and validates receiver scope values", async () => {
    const user = userEvent.setup();
    const initial = ownDraftEditor();
    initial.draft.edges[0]!.receiver_scope!.user_ids = ["u-1"];
    renderEditor(initial);
    await user.click(screen.getByRole("tab", { name: /Transitions/ }));
    await screen.findByText("Transition matrix");
    expect(screen.getByText(/must be a canonical UUID/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add transition" }));
    expect(screen.getByText("Choose a from state.")).toBeInTheDocument();
    expect(screen.getByText("Choose a to state.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Remove transition 10 → 10" }));
    await waitFor(() => expect(screen.queryByText("Choose a from state.")).toBeNull());

    // Clear receiver scope kinds on the handover edge and set an invalid role,
    // then replace a legacy invalid user id through the scoped user picker.
    const receiverKinds = screen.getByRole("group", { name: "Receiver kinds" });
    await user.click(within(receiverKinds).getByRole("checkbox", { name: "User" }));
    expect(screen.getByText(/needs at least one receiver kind/)).toBeInTheDocument();
    await addComboValue(
      user,
      screen.getAllByLabelText("Receiver roles")[0]!,
      "Bad Role",
    );
    expect(screen.getByText(/is invalid\./)).toBeInTheDocument();
    await user.click(
      await screen.findByRole("button", { name: "Remove Unavailable" }),
    );
    await chooseUser(
      user,
      screen.getByRole("combobox", { name: "Receiver user IDs" }),
    );
    expect(draft().edges[0]!.receiver_scope?.user_ids).toEqual([QA_USER_ID]);
    await waitFor(() =>
      expect(screen.queryByText(/must be a canonical UUID/)).toBeNull(),
    );
  }, 20000);
});

describe("TemplateEditor fields, gates, and acceptances tabs", () => {
  it("adds and configures custom fields with options and typed defaults", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: "Fields & required" }));
    expect(await screen.findByRole("heading", { name: "Fields & required" })).toBeInTheDocument();
    expect(screen.getByDisplayValue("impact")).toBeInTheDocument();
    expect(screen.getAllByRole("switch", { name: "Required" })[0]).toBeChecked();

    await user.click(screen.getByRole("button", { name: "Add field" }));
    expect(screen.getByText("Field key is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    const keys = screen.getAllByLabelText("Field key");
    const labels = screen.getAllByLabelText("Label");
    fireEvent.change(keys[1]!, { target: { value: "customer" } });
    fireEvent.change(labels[1]!, { target: { value: "Customer" } });
    await user.click(screen.getAllByRole("combobox", { name: "Type" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Single select" }));
    expect(screen.getByText("Field customer needs at least one option.")).toBeInTheDocument();

    const options = screen.getAllByLabelText("Options")[1]!;
    await addComboValue(user, options, "gold");
    await addComboValue(user, options, "silver");
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[1]!);
    expect(draft().fields[1]!.default).toBe("gold");
    await user.click(screen.getAllByRole("combobox", { name: "Default value" })[1]!);
    await user.click(await screen.findByRole("option", { name: "silver" }));
    expect(draft().fields[1]!.default).toBe("silver");

    await user.click(screen.getByRole("button", { name: "Remove silver" }));
    expect(draft().fields[1]!.options).toEqual(["gold"]);
    expect(
      screen.getByText("Default value for customer must be one of its configured options."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    await addComboValue(user, options, "silver");
    await user.click(screen.getAllByRole("switch", { name: "Required" })[1]!);
    expect(draft().fields[1]).toMatchObject({
      key: "customer",
      label: "Customer",
      type: "select",
      required: true,
      options: ["gold", "silver"],
      default: "silver",
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    // Switching to a non-option type clears options and the typed default.
    await user.click(screen.getAllByRole("combobox", { name: "Type" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Number" }));
    expect(draft().fields[1]).toMatchObject({ type: "number", options: [] });
    expect(draft().fields[1]!.default).toBeUndefined();
    expect(screen.getAllByLabelText("Options")).toHaveLength(1);

    await user.click(screen.getAllByRole("button", { name: "Remove field customer" })[0]!);
    expect(draft().fields).toHaveLength(1);
  });

  it("supports typed defaults for number, boolean, date, user, and multiselect fields", async () => {
    const user = userEvent.setup();
    const config = makeFeatureConfig(WORKSPACE_SCOPE);
    config.fields = [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: true,
        default: "high",
        options: ["high", "low"],
      },
      { key: "tags", label: "Tags", type: "multiselect", required: false, options: ["a", "b"] },
      { key: "flag", label: "Flag", type: "boolean", required: false, options: [] },
      { key: "estimate", label: "Estimate", type: "number", required: false, options: [] },
      { key: "due", label: "Due", type: "date", required: false, options: [] },
      { key: "reviewer", label: "Reviewer", type: "user", required: false, options: [] },
    ];
    const record = makeFeatureRecord("tpl-types", WORKSPACE_SCOPE, { state: "draft" });
    record.fields = config.fields;
    renderEditor(editorFromOwn(record, WORKSPACE_SCOPE));
    await user.click(screen.getByRole("tab", { name: "Fields & required" }));
    await screen.findByRole("heading", { name: "Fields & required" });

    // multiselect
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[1]!);
    expect(draft().fields[1]!.default).toEqual([]);
    const tagsGroup = screen.getByRole("group", { name: "Default value" });
    await user.click(within(tagsGroup).getByRole("checkbox", { name: "b" }));
    expect(draft().fields[1]!.default).toEqual(["b"]);
    // boolean
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[2]!);
    expect(draft().fields[2]!.default).toBe(false);
    // number (index 4: the enabled boolean field adds its own "Default value" switch)
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[4]!);
    expect(draft().fields[3]!.default).toBe(0);
    fireEvent.change(screen.getByRole("spinbutton", { name: "Default value" }), {
      target: { value: "3.5" },
    });
    expect(draft().fields[3]!.default).toBe(3.5);
    // date
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[5]!);
    fireEvent.change(screen.getByRole("textbox", { name: "Default value" }), {
      target: { value: "2026-02-30" },
    });
    expect(
      screen.getByText("Default value for due must be a valid date value."),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Default value" }), {
      target: { value: "2026-02-28" },
    });
    expect(draft().fields[4]!.default).toBe("2026-02-28");
    // user
    await user.click(screen.getAllByRole("switch", { name: "Default value" })[6]!);
    const defaultComboboxes = screen.getAllByRole("combobox", { name: "Default value" });
    const reviewerPicker = defaultComboboxes[defaultComboboxes.length - 1]!;
    await chooseUser(user, reviewerPicker, /QA User/);
    await waitFor(() =>
      expect(within(reviewerPicker).getByText("QA User")).toBeInTheDocument(),
    );
    expect(draft().fields[5]!.default).toBe(QA_USER_ID);
    expect(validateTemplateConfig(draft())).toEqual([]);
  });

  it("flags a stored invalid user default and lets the picker replace it", async () => {
    const user = userEvent.setup();
    const config = makeFeatureConfig(WORKSPACE_SCOPE);
    config.fields = [
      {
        key: "reviewer",
        label: "Reviewer",
        type: "user",
        required: false,
        options: [],
        default: "nope",
      },
    ];
    const record = makeFeatureRecord("tpl-invalid-user", WORKSPACE_SCOPE, {
      state: "draft",
    });
    record.fields = config.fields;
    renderEditor(editorFromOwn(record, WORKSPACE_SCOPE));
    await user.click(screen.getByRole("tab", { name: /Fields & required/ }));
    await screen.findByRole("heading", { name: "Fields & required" });
    expect(
      screen.getByText("Default value for reviewer must be a valid user value."),
    ).toBeInTheDocument();

    const picker = screen.getByRole("combobox", { name: "Default value" });
    await chooseUser(user, picker, /QA User/);
    expect(draft().fields[0]!.default).toBe(QA_USER_ID);
    await waitFor(() =>
      expect(
        screen.queryByText("Default value for reviewer must be a valid user value."),
      ).toBeNull(),
    );
  });

  it("configures stage gates independently from states", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: "Stage gates" }));
    expect(await screen.findByRole("heading", { name: "Stage gates" })).toBeInTheDocument();
    expect(screen.getAllByLabelText("Stage identifier")[0]).toHaveValue("to_baseline_confirm");
    expect(screen.getAllByLabelText("Gate name")[0]).toHaveValue("Baseline check");
    expect(screen.getAllByLabelText("Check roles")[0]).toHaveValue("");
    expect(screen.getByRole("button", { name: "Remove pm" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove architect" })).toBeInTheDocument();
    expect(screen.getAllByRole("switch", { name: "Enabled" })[0]).toBeChecked();

    await user.click(screen.getByRole("button", { name: "Add stage gate" }));
    expect(screen.getByText("Stage identifier is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getAllByLabelText("Stage identifier")[1]!, {
      target: { value: "Bad Stage" },
    });
    expect(
      screen.getByText(
        "Stage identifier Bad Stage must start with a letter or digit and use letters, digits, hyphens, or underscores.",
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getAllByLabelText("Stage identifier")[1]!, {
      target: { value: "design_gate" },
    });
    expect(screen.getAllByText(/needs at least one check role/).length).toBeGreaterThan(0);

    fireEvent.change(screen.getAllByLabelText("Gate name")[1]!, {
      target: { value: "Design gate" },
    });
    const gateRoles = screen.getAllByLabelText("Check roles")[1]!;
    await addComboValue(user, gateRoles, "tech_lead");
    await addComboValue(user, gateRoles, "qa");
    await user.click(screen.getAllByRole("combobox", { name: "Countersign mode" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Any one approves" }));
    await user.click(screen.getAllByRole("combobox", { name: "Return target" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Previous stage" }));
    await user.click(screen.getAllByRole("switch", { name: "Evidence required" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Handover required" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Exemption allowed" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Separation of duties" })[1]!);

    expect(draft().gates[1]).toEqual({
      stage: "design_gate",
      name: "Design gate",
      enabled: true,
      roles: ["tech_lead", "qa"],
      countersign_mode: "any",
      evidence_required: true,
      allow_exempt: true,
      separation_of_duties: false,
      handover_required: true,
      return_to: "previous",
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    // A stage identifier may equal a state code; duplicate stages are rejected.
    fireEvent.change(screen.getAllByLabelText("Stage identifier")[1]!, {
      target: { value: "to_baseline_confirm" },
    });
    expect(screen.getByText("Stage identifier to_baseline_confirm is used more than once.")).toBeInTheDocument();
    await user.click(screen.getAllByRole("button", { name: /^Remove stage gate / })[1]!);
    expect(draft().gates).toHaveLength(1);
  });

  it("configures acceptances, gate return targets, and cross-tab return validation", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: "Acceptances" }));
    expect(await screen.findByText("Acceptance stages")).toBeInTheDocument();
    expect(screen.getAllByLabelText("Acceptance key")[0]).toHaveValue("qa");
    const existingVerifiers = screen.getAllByLabelText("Named verifiers")[0]!;
    await waitFor(() =>
      expect(within(existingVerifiers).getByText("QA User")).toBeInTheDocument(),
    );
    expect(existingVerifiers).not.toHaveTextContent(QA_USER_ID);
    expect(screen.getAllByRole("combobox", { name: "Return target" })[0]).toHaveTextContent(
      "to_baseline_confirm",
    );

    await user.click(screen.getByRole("button", { name: "Add acceptance" }));
    expect(screen.getByText("Acceptance key is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getAllByLabelText("Acceptance key")[1]!, {
      target: { value: "user_accept" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance name")[1]!, {
      target: { value: "User acceptance" },
    });
    await user.click(screen.getAllByRole("combobox", { name: "Acceptance kind" })[1]!);
    await user.click(await screen.findByRole("option", { name: "User final acceptance" }));
    expect(screen.queryByText(/needs at least one verification role or named verifier/)).toBeNull();
    expect(
      screen.getByText(/User final confirmation is a separate record that can be created or confirmed only after/),
    ).toBeInTheDocument();
    await addComboValue(
      user,
      screen.getAllByLabelText("Verification roles")[1]!,
      "user",
    );
    await chooseUser(
      user,
      screen.getAllByRole("combobox", { name: "Named verifiers" })[1]!,
      /QA User/,
    );
    expect(screen.getAllByText(/needs acceptance criteria/).length).toBeGreaterThan(0);
    fireEvent.change(screen.getAllByLabelText("Acceptance criteria")[1]!, {
      target: { value: "Owner confirms delivery" },
    });
    await user.click(screen.getAllByRole("combobox", { name: "Return target" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Resubmit" }));
    await user.click(screen.getAllByRole("switch", { name: "Evidence required" })[1]!);

    expect(draft().acceptances[1]).toEqual({
      key: "user_accept",
      name: "User acceptance",
      kind: "user_final",
      roles: ["user"],
      assignees: [QA_USER_ID],
      criteria: "Owner confirms delivery",
      evidence_required: true,
      return_to: "resubmit",
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    await user.click(screen.getAllByRole("button", { name: /^Remove acceptance / })[1]!);
    expect(draft().acceptances).toHaveLength(1);

    // First acceptance returns to the gate stage; removing that gate makes it invalid.
    await user.click(screen.getByRole("tab", { name: "Stage gates" }));
    await screen.findByRole("heading", { name: "Stage gates" });
    await user.click(screen.getAllByRole("button", { name: /^Remove stage gate / })[0]!);
    expect(
      screen.getByText(
        "Return target to_baseline_confirm for acceptance QA acceptance must be resubmit or a configured gate stage.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
  });

  it("shows acceptance kind hints and requires verifiers only for stage acceptance", async () => {
    const user = userEvent.setup();
    renderEditor(ownDraftEditor());
    await user.click(screen.getByRole("tab", { name: "Acceptances" }));
    expect(
      (await screen.findAllByText(/Stage acceptance requires at least one role or named acceptor\./))
        .length,
    ).toBeGreaterThan(0);
    expect(validateTemplateConfig(draft())).toEqual([]);

    // Final overall acceptance may leave roles and named verifiers empty so the
    // server can resolve the fallback chain owner -> project lead -> creator.
    await user.click(screen.getByRole("button", { name: "Add acceptance" }));
    fireEvent.change(screen.getAllByLabelText("Acceptance key")[1]!, {
      target: { value: "final_overall" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance name")[1]!, {
      target: { value: "Final overall" },
    });
    await user.click(screen.getAllByRole("combobox", { name: "Acceptance kind" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Final acceptance" }));
    expect(
      await screen.findByText(
        /Final overall acceptance requires every enabled stage gate to have passed or been exempt first/,
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getAllByLabelText("Acceptance criteria")[1]!, {
      target: { value: "All stage checks passed" },
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    // User final confirmation is separate and also allows empty verifiers.
    await user.click(screen.getByRole("button", { name: "Add acceptance" }));
    fireEvent.change(screen.getAllByLabelText("Acceptance key")[2]!, {
      target: { value: "user_final_ok" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance name")[2]!, {
      target: { value: "User final" },
    });
    await user.click(screen.getAllByRole("combobox", { name: "Acceptance kind" })[2]!);
    await user.click(await screen.findByRole("option", { name: "User final acceptance" }));
    expect(
      await screen.findByText(
        /User final confirmation is a separate record that can be created or confirmed only after/,
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getAllByLabelText("Acceptance criteria")[2]!, {
      target: { value: "Owner confirms delivery" },
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    // Stage acceptance still requires at least one role or named verifier.
    await user.click(screen.getByRole("button", { name: "Add acceptance" }));
    fireEvent.change(screen.getAllByLabelText("Acceptance key")[3]!, {
      target: { value: "empty_stage" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance name")[3]!, {
      target: { value: "Empty stage" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance criteria")[3]!, {
      target: { value: "Must be verified" },
    });
    expect(
      screen.getByText(
        "Acceptance Empty stage needs at least one verification role or named verifier.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Save template" }),
    ).toBeDisabled();
  });
});
