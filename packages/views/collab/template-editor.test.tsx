import * as React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  validateTemplateConfig,
  type CollabTemplateConfig,
} from "@multica/core/collab";
import { renderWithI18n } from "../test/i18n";
import { editorFromInherited, editorFromOwn, updateEditorDraft, type CollabEditorModel } from "./helpers";
import { TemplateEditor } from "./template-editor";
import {
  TENANT_SCOPE,
  WORKSPACE_SCOPE,
  makeFeatureRecord,
} from "./test-fixtures";

function Harness({
  initial,
  readOnly = false,
  permissionBlocked = false,
  onSave = vi.fn(),
  onArchive = vi.fn(),
  onOverride = vi.fn(),
}: {
  initial: CollabEditorModel;
  readOnly?: boolean;
  permissionBlocked?: boolean;
  onSave?: () => void;
  onArchive?: () => void;
  onOverride?: () => void;
}) {
  const [editor, setEditor] = React.useState(initial);
  const issues = validateTemplateConfig(editor.draft);
  const dirty = JSON.stringify(editor.draft) !== editor.baseline;
  const canSubmit =
    !readOnly &&
    !permissionBlocked &&
    issues.length === 0 &&
    (dirty || editor.mode === "new" || editor.mode === "override");
  return (
    <>
      <TemplateEditor
        editor={editor}
        scope={editor.draft.scope}
        readOnly={readOnly}
        permissionBlocked={permissionBlocked}
        issues={issues}
        pending={false}
        canSubmit={canSubmit}
        onDraftChange={(mutate) =>
          setEditor((current) => updateEditorDraft(current, mutate) ?? current)
        }
        onSave={onSave}
        onArchive={onArchive}
        onOverride={onOverride}
      />
      <pre data-testid="draft">{JSON.stringify(editor.draft)}</pre>
    </>
  );
}

function draft(): CollabTemplateConfig {
  const node = screen.getByTestId("draft");
  return JSON.parse(node.textContent ?? "{}") as CollabTemplateConfig;
}

function renderEditor(
  initial: CollabEditorModel,
  options: {
    readOnly?: boolean;
    permissionBlocked?: boolean;
    onSave?: () => void;
    onArchive?: () => void;
    onOverride?: () => void;
  } = {},
) {
  return renderWithI18n(<Harness initial={initial} {...options} />);
}

function ownEditor(overrides: { typeName?: string; typeCode?: string; description?: string } = {}) {
  return editorFromOwn(
    makeFeatureRecord("tpl-1", WORKSPACE_SCOPE, { rev: 2, ...overrides }),
    WORKSPACE_SCOPE,
  );
}

afterEach(() => {
  cleanup();
});

describe("TemplateEditor basics and validation", () => {
  it("blocks saving invalid basics and restores validity when fixed", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    renderEditor(ownEditor(), { onSave });

    expect(screen.getByLabelText("Type code")).toHaveValue("feature");
    expect(screen.getByLabelText("Display name")).toHaveValue("Feature");
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "" } });
    expect(screen.getByText("Type code is required.")).toBeInTheDocument();
    expect(screen.getByText("Fix 1 validation issue(s) before saving.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "Feature" } });
    expect(
      screen.getByText(
        "Type code must start with a lowercase letter and use lowercase letters, digits, or underscores.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Type code"), { target: { value: "feature" } });
    await waitFor(() =>
      expect(screen.queryByText(/validation issue\(s\) before saving/)).toBeNull(),
    );
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Description"), { target: { value: "Updated" } });
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    const save = screen.getByRole("button", { name: "Save template" });
    expect(save).toBeEnabled();
    await user.click(save);
    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it("shows inherited templates read-only with override and hides editing actions when permission is blocked", async () => {
    const user = userEvent.setup();
    const onOverride = vi.fn();
    const record = makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 3 });
    const inherited = editorFromInherited(record, WORKSPACE_SCOPE, "tenant");
    const first = renderEditor(inherited, { readOnly: true, onOverride });

    expect(screen.getByText("Inherited template preview")).toBeInTheDocument();
    expect(screen.getByText("Inherited · Tenant default")).toBeInTheDocument();
    expect(
      screen.getByText(
        "This scope uses the nearest complete template from Tenant default. Saving an override here only affects this scope.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save template" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Archive template" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Override in this scope" }));
    expect(onOverride).toHaveBeenCalledTimes(1);
    first.unmount();

    renderEditor(ownEditor(), { permissionBlocked: true });
    expect(screen.getByLabelText("Type code")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Archive template" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Override in this scope" })).toBeNull();
  });

  it("keeps the inherited fallback effective while an own draft is incomplete", () => {
    const tenantRecord = makeFeatureRecord("tpl-tenant", TENANT_SCOPE, { rev: 4 });
    const invalidOwn = makeFeatureRecord("tpl-ws", WORKSPACE_SCOPE, {
      rev: 1,
      typeName: "",
    });
    renderEditor({
      ...editorFromOwn(invalidOwn, WORKSPACE_SCOPE),
      fallbackRecord: tenantRecord,
      fallbackSource: "tenant",
    });

    expect(screen.getByText("Inherited · Tenant default")).toBeInTheDocument();
    expect(
      screen.getAllByText(
        "This scope has an incomplete draft; the inherited complete version remains effective until the draft is fixed.",
      ).length,
    ).toBeGreaterThan(0);
    expect(screen.getByText("Tenant default (rev 4)")).toBeInTheDocument();
    expect(screen.getByText("Display name is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
  });
});

describe("TemplateEditor transition matrix", () => {
  it("edits required fields, defaults, comment requirement, receiver scope, handover, and editable/visible fields", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());

    await user.click(screen.getByRole("tab", { name: /Transitions/ }));
    expect(await screen.findByText("Transition matrix")).toBeInTheDocument();

    expect(screen.getByRole("combobox", { name: "From state" })).toHaveTextContent("Draft");
    expect(screen.getByRole("combobox", { name: "To state" })).toHaveTextContent("Clarifying");
    expect(screen.getByRole("switch", { name: "Comment required" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Handover required" })).toBeChecked();
    expect(screen.getByRole("combobox", { name: "Receiver scope" })).toHaveTextContent("Roles");
    expect(screen.getByLabelText("Receiver roles")).toHaveValue("pm");

    const descriptionChecks = screen.getAllByRole("checkbox", { name: "description" });
    expect(descriptionChecks).toHaveLength(3);
    expect(descriptionChecks[0]).toHaveAttribute("aria-checked", "false");
    expect(descriptionChecks[1]).toHaveAttribute("aria-checked", "false");
    expect(descriptionChecks[2]).toHaveAttribute("aria-checked", "true");

    await user.click(screen.getByRole("switch", { name: "Comment required" }));
    await user.click(screen.getByRole("switch", { name: "Handover required" }));
    await user.click(descriptionChecks[0]!);
    await user.click(descriptionChecks[1]!);
    await user.click(descriptionChecks[2]!);
    fireEvent.change(screen.getByLabelText("Receiver roles"), {
      target: { value: "qa, tech_lead" },
    });

    await user.click(screen.getByRole("combobox", { name: "Receiver scope" }));
    await user.click(await screen.findByRole("option", { name: "All members" }));
    await user.click(screen.getByRole("combobox", { name: "To state" }));
    await user.click(await screen.findByRole("option", { name: "Reviewing (reviewing)" }));

    await user.click(screen.getByRole("button", { name: "Add default" }));
    const valueInputs = screen.getAllByLabelText("Value");
    expect(valueInputs).toHaveLength(2);
    expect(valueInputs[0]).toHaveValue("high");
    fireEvent.change(valueInputs[1]!, { target: { value: "Release" } });

    const edge = draft().edges[0]!;
    expect(edge.to).toBe("reviewing");
    expect(edge.comment_required).toBe(false);
    expect(edge.handover_required).toBe(false);
    expect(edge.required_fields).toEqual(["title", "impact", "description"]);
    expect(edge.editable_fields).toEqual(["title", "impact", "description"]);
    expect(edge.visible_fields).toEqual(["priority", "impact"]);
    expect(edge.receiver_scope).toBe("members");
    expect(edge.receiver_roles).toEqual(["qa", "tech_lead"]);
    expect(edge.default_values).toEqual({ priority: "high", title: "Release" });
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();

    const removeDefaults = screen.getAllByRole("button", { name: "Remove default" });
    await user.click(removeDefaults[1]!);
    expect(draft().edges[0]!.default_values).toEqual({ priority: "high" });
  });

  it("validates added transitions and restores validity when removed", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());
    await user.click(screen.getByRole("tab", { name: /Transitions/ }));
    await screen.findByText("Transition matrix");

    await user.click(screen.getByRole("button", { name: "Add transition" }));
    expect(screen.getByText("Choose a from state.")).toBeInTheDocument();
    expect(screen.getByText("Choose a to state.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    const removeButtons = screen.getAllByRole("button", { name: "Remove transition" });
    await user.click(removeButtons[1]!);
    await waitFor(() =>
      expect(screen.queryByText("Choose a from state.")).toBeNull(),
    );
    await user.click(screen.getByRole("tab", { name: "Basics" }));
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Feature v2" } });
    expect(screen.getByRole("button", { name: "Save template" })).toBeEnabled();
  });
});

describe("TemplateEditor states, fields, gates, and acceptances", () => {
  it("edits workflow states and validates start/terminal rules", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());
    await user.click(screen.getByRole("tab", { name: /States/ }));
    expect(await screen.findByText("State set")).toBeInTheDocument();
    expect(screen.getAllByLabelText("State code")).toHaveLength(10);

    const startSwitches = screen.getAllByRole("switch", { name: "Start" });
    await user.click(startSwitches[1]!);
    expect(screen.getByText("Only one state can be the starting state.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();
    await user.click(screen.getAllByRole("switch", { name: "Start" })[1]!);
    await waitFor(() => expect(screen.queryByText("Only one state can be the starting state.")).toBeNull());

    await user.click(screen.getByRole("button", { name: "Add state" }));
    const codes = screen.getAllByLabelText("State code");
    const names = screen.getAllByLabelText("State name");
    expect(codes).toHaveLength(11);
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(codes[10]!, { target: { value: "blocked" } });
    fireEvent.change(names[10]!, { target: { value: "Blocked" } });
    const categories = screen.getAllByRole("combobox", { name: "Category" });
    await user.click(categories[10]!);
    await user.click(await screen.findByRole("option", { name: "Closed" }));
    const terminalSwitches = screen.getAllByRole("switch", { name: "Terminal" });
    await user.click(terminalSwitches[10]!);

    expect(draft().states[10]).toMatchObject({
      code: "blocked",
      name: "Blocked",
      category: "closed",
      is_terminal: true,
    });
    await waitFor(() => expect(screen.queryByText(/validation issue\(s\)/)).toBeNull());

    await user.click(screen.getAllByRole("button", { name: "Remove state" })[10]!);
    expect(draft().states).toHaveLength(10);
  });

  it("adds, configures, and removes custom fields with option validation", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());
    await user.click(screen.getByRole("tab", { name: "Fields & required" }));
    expect(await screen.findByRole("heading", { name: "Fields & required" })).toBeInTheDocument();
    expect(screen.getByDisplayValue("impact")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Required" })).toBeChecked();

    await user.click(screen.getByRole("button", { name: "Add field" }));
    expect(screen.getByText("Field key is required.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    const keys = screen.getAllByLabelText("Field key");
    const labels = screen.getAllByLabelText("Label");
    fireEvent.change(keys[1]!, { target: { value: "customer" } });
    fireEvent.change(labels[1]!, { target: { value: "Customer" } });
    const types = screen.getAllByRole("combobox", { name: "Type" });
    await user.click(types[1]!);
    await user.click(await screen.findByRole("option", { name: "Single select" }));

    expect(screen.getByText("Field customer needs at least one option.")).toBeInTheDocument();
    const options = screen.getAllByLabelText("Options")[1]!;
    fireEvent.change(options, { target: { value: "gold\nsilver" } });
    const defaultValues = screen.getAllByLabelText("Default value");
    fireEvent.change(defaultValues[1]!, { target: { value: "bronze" } });
    expect(
      screen.getByText("Default value for customer must match one of its options."),
    ).toBeInTheDocument();
    fireEvent.change(defaultValues[1]!, { target: { value: "gold" } });
    const requiredSwitches = screen.getAllByRole("switch", { name: "Required" });
    await user.click(requiredSwitches[1]!);

    expect(draft().fields[1]).toMatchObject({
      key: "customer",
      label: "Customer",
      type: "select",
      required: true,
      options: ["gold", "silver"],
      default_value: "gold",
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    await user.click(screen.getAllByRole("button", { name: "Remove field" })[1]!);
    expect(draft().fields).toHaveLength(1);
  });

  it("configures stage gates including sign mode, roles, evidence, exemption, duties, and timeout", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());
    await user.click(screen.getByRole("tab", { name: "Stage gates" }));
    expect(await screen.findByRole("heading", { name: "Stage gates" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add stage gate" }));
    expect(screen.getAllByText("Gate key is required.").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    fireEvent.change(screen.getAllByLabelText("Gate key")[1]!, { target: { value: "design_gate" } });
    fireEvent.change(screen.getAllByLabelText("Gate name")[1]!, { target: { value: "Design gate" } });
    await user.click(screen.getAllByRole("combobox", { name: "Stage (state)" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Baselined (baselined)" }));
    await user.click(screen.getAllByRole("combobox", { name: "Sign-off mode" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Any one approves" }));
    fireEvent.change(screen.getAllByLabelText("Check roles")[1]!, {
      target: { value: "tech_lead, qa" },
    });
    fireEvent.change(screen.getAllByLabelText("Pass condition")[1]!, {
      target: { value: "Design approved" },
    });
    fireEvent.change(screen.getAllByLabelText("Return condition")[1]!, {
      target: { value: "Revise design" },
    });
    await user.click(screen.getAllByRole("switch", { name: "Handover on pass" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Exemption allowed" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Separation of duties" })[1]!);
    fireEvent.change(screen.getAllByLabelText("Timeout reminder (hours, optional)")[1]!, {
      target: { value: "48" },
    });

    expect(draft().gates[1]).toMatchObject({
      key: "design_gate",
      name: "Design gate",
      stage: "baselined",
      sign_mode: "any",
      check_roles: ["tech_lead", "qa"],
      pass_condition: "Design approved",
      return_condition: "Revise design",
      handover_required: true,
      allow_exempt: true,
      separation_of_duties: true,
      timeout_hours: 48,
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    fireEvent.change(screen.getAllByLabelText("Timeout reminder (hours, optional)")[1]!, {
      target: { value: "0" },
    });
    expect(
      screen.getByText("Timeout for Design gate must be a positive number of hours."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save template" })).toBeDisabled();

    await user.click(screen.getAllByRole("button", { name: "Remove stage gate" })[1]!);
    expect(draft().gates).toHaveLength(1);
  });

  it("configures acceptance stages including kind, verifiers, criteria, evidence, comments, and return path", async () => {
    const user = userEvent.setup();
    renderEditor(ownEditor());
    await user.click(screen.getByRole("tab", { name: "Acceptances" }));
    expect(await screen.findByText("Acceptance stages")).toBeInTheDocument();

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
    fireEvent.change(screen.getAllByLabelText("Verification roles")[1]!, {
      target: { value: "user" },
    });
    fireEvent.change(screen.getAllByLabelText("Named verifiers")[1]!, {
      target: { value: "u-owner" },
    });
    fireEvent.change(screen.getAllByLabelText("Acceptance criteria")[1]!, {
      target: { value: "Owner confirms delivery" },
    });
    expect(
      screen.getByText("Acceptance User acceptance needs a return path."),
    ).toBeInTheDocument();
    await user.click(screen.getAllByRole("combobox", { name: "Return path (state)" })[1]!);
    await user.click(await screen.findByRole("option", { name: "Handing over (handing_over)" }));
    await user.click(screen.getAllByRole("switch", { name: "Evidence required" })[1]!);
    await user.click(screen.getAllByRole("switch", { name: "Comment required" })[1]!);

    expect(draft().acceptances[1]).toMatchObject({
      key: "user_accept",
      name: "User acceptance",
      kind: "user_final",
      roles: ["user"],
      assignees: ["u-owner"],
      criteria: "Owner confirms delivery",
      evidence_required: false,
      comment_required: false,
      return_path: "handing_over",
    });
    expect(validateTemplateConfig(draft())).toEqual([]);

    await user.click(screen.getAllByRole("button", { name: "Remove acceptance" })[1]!);
    expect(draft().acceptances).toHaveLength(1);
  });
});
