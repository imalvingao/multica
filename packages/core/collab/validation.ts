import {
  ACCEPTANCE_KINDS,
  BUILT_IN_FIELDS,
  FIELD_TYPES,
  GATE_COUNTERSIGN_MODES,
  GATE_RETURN_TARGETS,
  RECEIVER_KINDS,
  type CollabTemplateConfig,
  type FieldType,
} from "./schema";

export const COLLAB_TAB_KEYS = [
  "basics",
  "states",
  "transitions",
  "fields",
  "gates",
  "acceptances",
] as const;
export type CollabTabKey = (typeof COLLAB_TAB_KEYS)[number];

export interface CollabValidationIssue {
  /** Dot-separated config path (e.g. `edges.0.from`, `states.2.code`). */
  path: string;
  /** Stable machine code mapped to localized copy in the `collab` bundle. */
  code: string;
  params?: Record<string, string | number>;
}

export const COLLAB_SLUG_PATTERN = /^[a-z][a-z0-9_-]{0,63}$/;
export const COLLAB_STAGE_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
export const COLLAB_UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

const BUILT_IN_TYPES: Record<string, FieldType> = {
  title: "text",
  goal: "textarea",
  scope: "textarea",
  acceptance_criteria: "textarea",
  constraints: "textarea",
  priority: "text",
  owner: "user",
  expected_at: "date",
};

const BUILT_IN = new Set<string>(BUILT_IN_FIELDS);

function clean(value: string | null | undefined): string {
  return (value ?? "").trim();
}

function hasDuplicates(values: string[]): string | null {
  const seen = new Set<string>();
  for (const value of values) {
    if (seen.has(value)) return value;
    seen.add(value);
  }
  return null;
}

function isValidSlug(value: string): boolean {
  return COLLAB_SLUG_PATTERN.test(value);
}

function isValidDate(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
  const parsed = new Date(`${value}T00:00:00Z`);
  return !Number.isNaN(parsed.getTime()) && parsed.toISOString().slice(0, 10) === value;
}

export type ConfigValueResult = "ok" | "type" | "option";

/** Validate a typed default against a field type and its configured options. */
export function validateConfigValue(
  type: FieldType,
  options: string[],
  value: unknown,
): ConfigValueResult {
  switch (type) {
    case "text":
      return typeof value === "string" && value.length <= 4000 ? "ok" : "type";
    case "textarea":
      return typeof value === "string" && value.length <= 40000 ? "ok" : "type";
    case "number":
      return typeof value === "number" && Number.isFinite(value) ? "ok" : "type";
    case "date":
      return typeof value === "string" && isValidDate(value) ? "ok" : "type";
    case "user":
      return typeof value === "string" && COLLAB_UUID_PATTERN.test(value) ? "ok" : "type";
    case "boolean":
      return typeof value === "boolean" ? "ok" : "type";
    case "select":
      return typeof value === "string"
        ? options.includes(value)
          ? "ok"
          : "option"
        : "type";
    case "multiselect": {
      if (!Array.isArray(value)) return "type";
      for (const item of value) {
        if (typeof item !== "string") return "type";
        if (!options.includes(item)) return "option";
      }
      return "ok";
    }
    default:
      return "type";
  }
}

/**
 * Validate a template configuration against the T-01a server rules
 * (`server/internal/collabv1/template_config.go`). Pure and deterministic:
 * the editor gates submission on `length === 0` and the mock API uses the same
 * rules before accepting a write.
 */
export function validateTemplateConfig(config: CollabTemplateConfig): CollabValidationIssue[] {
  const issues: CollabValidationIssue[] = [];
  const push = (path: string, code: string, params?: Record<string, string | number>) => {
    issues.push(params ? { path, code, params } : { path, code });
  };

  // ---- Type basics -------------------------------------------------------
  const typeCode = clean(config.type);
  if (!typeCode) push("type", "type_code_required");
  else if (!isValidSlug(typeCode)) push("type", "type_code_invalid");
  const typeName = clean(config.name);
  if (!typeName) push("name", "type_name_required");
  else if (typeName.length > 200) push("name", "type_name_too_long");

  // ---- Custom fields -----------------------------------------------------
  const fieldTypes = new Map<string, { type: FieldType; options: string[] }>();
  for (const [key, type] of Object.entries(BUILT_IN_TYPES)) {
    fieldTypes.set(key, { type, options: [] });
  }
  const fieldKeySet = new Set<string>();
  config.fields.forEach((field, index) => {
    const key = clean(field.key);
    const path = `fields.${index}`;
    if (!key) {
      push(`${path}.key`, "field_key_required");
    } else if (!isValidSlug(key)) {
      push(`${path}.key`, "field_key_invalid", { field: key });
    } else if (BUILT_IN.has(key)) {
      push(`${path}.key`, "field_key_builtin", { field: key });
    } else if (fieldKeySet.has(key)) {
      push(`${path}.key`, "field_key_duplicate", { field: key });
    } else {
      fieldKeySet.add(key);
    }

    const label = clean(field.label);
    if (label.length > 200) {
      push(`${path}.label`, "field_label_too_long", { field: key || String(index + 1) });
    }

    const typeValid = (FIELD_TYPES as readonly string[]).includes(field.type);
    const type = typeValid ? field.type : "text";
    if (!typeValid) {
      push(`${path}.type`, "field_type_invalid", { field: key || String(index + 1) });
    }

    const needsOptions = field.type === "select" || field.type === "multiselect";
    const options = field.options.map(clean);
    let validOptions = true;
    if (needsOptions) {
      if (options.length === 0) {
        push(`${path}.options`, "field_options_required", { field: key || String(index + 1) });
        validOptions = false;
      }
      options.forEach((option, optionIndex) => {
        if (!option || option.length > 200) {
          push(
            `${path}.options`,
            "field_option_invalid",
            { field: key || String(index + 1), option: option || String(optionIndex + 1) },
          );
          validOptions = false;
        }
      });
      const duplicate = hasDuplicates(options.filter(Boolean));
      if (duplicate) {
        push(
          `${path}.options`,
          "field_options_duplicate",
          { field: key || String(index + 1), option: duplicate },
        );
        validOptions = false;
      }
    } else {
      if (field.options.length > 0) {
        // Non-select fields must not carry options, even when they are blank.
        push(`${path}.options`, "field_options_not_allowed", { field: key || String(index + 1) });
      }
      options.length = 0;
    }

    if (key && isValidSlug(key) && !BUILT_IN.has(key) && typeValid) {
      fieldTypes.set(key, { type, options });
    }

    if (field.default !== undefined && field.default !== null) {
      if (!typeValid) {
        push(`${path}.default`, "field_default_invalid", {
          field: key || String(index + 1),
          type: field.type,
        });
      } else {
        const result = validateConfigValue(
          field.type,
          validOptions ? options : [],
          field.default,
        );
        if (result === "option") {
          push(`${path}.default`, "field_default_option", {
            field: key || String(index + 1),
          });
        } else if (result === "type") {
          push(`${path}.default`, "field_default_invalid", {
            field: key || String(index + 1),
            type: field.type,
          });
        }
      }
    }
  });

  // ---- States ------------------------------------------------------------
  if (config.states.length < 2) {
    push("states", "states_min");
  }
  const stateByCode = new Map<string, { terminal: boolean }>();
  const duplicateStateCodes = new Set<string>();
  let initialCode = "";
  let initialCount = 0;
  let baselineCode = "";
  let baselineCount = 0;
  config.states.forEach((state, index) => {
    const code = clean(state.code);
    const name = clean(state.name);
    const path = `states.${index}`;
    if (!code) {
      push(`${path}.code`, "state_code_required");
    } else if (!isValidSlug(code)) {
      push(`${path}.code`, "state_code_invalid", { code });
    } else if (stateByCode.has(code)) {
      duplicateStateCodes.add(code);
      push(`${path}.code`, "state_code_duplicate", { code });
    } else {
      stateByCode.set(code, { terminal: state.terminal });
    }
    if (!name) {
      push(`${path}.name`, "state_name_required", { code: code || String(index + 1) });
    } else if (name.length > 200) {
      push(`${path}.name`, "state_name_too_long", { code: code || String(index + 1) });
    }
    if (state.initial) {
      initialCount += 1;
      initialCode = code;
    }
    if (state.baseline_confirmed) {
      baselineCount += 1;
      baselineCode = code;
    }
    if (state.initial && state.terminal) {
      push(`${path}.terminal`, "state_initial_terminal", { code: code || String(index + 1) });
    }
    if (state.baseline_confirmed && state.terminal) {
      push(`${path}.baseline_confirmed`, "state_baseline_terminal", { code: code || String(index + 1) });
    }
    for (const field of state.editable_fields) {
      if (!fieldTypes.has(field)) {
        push(`${path}.editable_fields`, "state_editable_field_unknown", {
          code: code || String(index + 1),
          field,
        });
      }
    }
    for (const field of state.visible_fields) {
      if (!fieldTypes.has(field)) {
        push(`${path}.visible_fields`, "state_visible_field_unknown", {
          code: code || String(index + 1),
          field,
        });
      }
    }
    if (state.visible_fields.length > 0) {
      const visible = new Set(state.visible_fields);
      for (const field of state.editable_fields) {
        if (!visible.has(field)) {
          push(`${path}.editable_fields`, "state_editable_not_visible", {
            code: code || String(index + 1),
            field,
          });
        }
      }
    }
  });
  if (initialCount === 0) push("states", "state_initial_missing");
  if (initialCount > 1) push("states", "state_initial_multiple");
  if (baselineCount === 0) push("states", "state_baseline_missing");
  if (baselineCount > 1) push("states", "state_baseline_multiple");
  if (initialCode && baselineCode && initialCode === baselineCode) {
    push("states", "state_initial_baseline_same");
  }

  // ---- Transitions -------------------------------------------------------
  if (config.edges.length === 0) {
    push("edges", "edges_required");
  }
  const edgePairs = new Set<string>();
  const outgoing = new Map<string, string[]>();
  config.edges.forEach((edge, index) => {
    const from = clean(edge.from);
    const to = clean(edge.to);
    const path = `edges.${index}`;
    const params = { from: from || "?", to: to || "?", field: "" };
    if (!from) push(`${path}.from`, "edge_from_required");
    else if (!stateByCode.has(from)) push(`${path}.from`, "edge_state_unknown", { ...params, from });
    if (!to) push(`${path}.to`, "edge_to_required");
    else if (!stateByCode.has(to)) push(`${path}.to`, "edge_state_unknown", { ...params, to });
    if (from && to) {
      if (from === to) push(`${path}.to`, "edge_self_loop", { from, to });
      const pair = `${from}\u0000${to}`;
      if (edgePairs.has(pair)) push(`${path}.to`, "edge_duplicate", { from, to });
      edgePairs.add(pair);
      const fromState = stateByCode.get(from);
      if (fromState?.terminal) push(`${path}.from`, "edge_from_terminal", { from, to });
      const next = outgoing.get(from) ?? [];
      next.push(to);
      outgoing.set(from, next);
    }
    if (clean(edge.label).length > 200) {
      push(`${path}.label`, "edge_label_too_long", { from, to });
    }

    for (const field of edge.required_fields) {
      if (!fieldTypes.has(field)) {
        push(`${path}.required_fields`, "edge_required_field_unknown", { ...params, field });
      }
    }
    for (const field of edge.editable_fields) {
      if (!fieldTypes.has(field)) {
        push(`${path}.editable_fields`, "edge_editable_field_unknown", { ...params, field });
      }
    }
    const editable = new Set(edge.editable_fields);
    for (const field of edge.required_fields) {
      if (fieldTypes.has(field) && !editable.has(field)) {
        push(`${path}.required_fields`, "edge_required_not_editable", { ...params, field });
      }
    }
    for (const [field, value] of Object.entries(edge.defaults)) {
      const def = fieldTypes.get(field);
      if (!def) {
        push(`${path}.defaults`, "edge_default_field_unknown", { ...params, field });
        continue;
      }
      const result = validateConfigValue(def.type, def.options, value);
      if (result === "option") {
        push(`${path}.defaults`, "edge_default_option", { ...params, field });
      } else if (result === "type") {
        push(`${path}.defaults`, "edge_default_invalid", {
          ...params,
          field,
          type: def.type,
        });
      }
    }

    const scope = edge.receiver_scope;
    if (edge.handover_required) {
      if (!scope || scope.kinds.length === 0) {
        push(`${path}.receiver_scope`, "edge_receiver_kinds_required", { from, to });
      }
    } else if (
      scope &&
      (scope.kinds.length > 0 || scope.roles.length > 0 || scope.user_ids.length > 0)
    ) {
      push(`${path}.receiver_scope`, "edge_receiver_scope_unexpected", { from, to });
    }
    if (scope) {
      for (const kind of scope.kinds) {
        if (!(RECEIVER_KINDS as readonly string[]).includes(kind)) {
          push(`${path}.receiver_scope`, "edge_receiver_kind_invalid", { from, to, kind });
        }
      }
      for (const role of scope.roles) {
        if (!isValidSlug(clean(role))) {
          push(`${path}.receiver_scope`, "edge_receiver_role_invalid", { from, to, role });
        }
      }
      for (const userId of scope.user_ids) {
        if (!COLLAB_UUID_PATTERN.test(clean(userId))) {
          push(`${path}.receiver_scope`, "edge_receiver_user_invalid", { from, to, userId });
        }
      }
    }
  });

  // Reachability: every state reachable from initial and every non-terminal
  // state has an outgoing edge.
  if (initialCode && stateByCode.has(initialCode)) {
    const reachable = new Set<string>([initialCode]);
    const queue = [initialCode];
    while (queue.length > 0) {
      const current = queue.shift()!;
      for (const next of outgoing.get(current) ?? []) {
        if (!reachable.has(next) && stateByCode.has(next)) {
          reachable.add(next);
          queue.push(next);
        }
      }
    }
    const reported = new Set<string>();
    config.states.forEach((state, index) => {
      const code = clean(state.code);
      if (!code || !stateByCode.has(code) || duplicateStateCodes.has(code) || reported.has(code)) {
        return;
      }
      reported.add(code);
      if (!reachable.has(code)) {
        push(`states.${index}.code`, "state_unreachable", { state: code });
      }
      if (!state.terminal && (outgoing.get(code) ?? []).length === 0) {
        push(`states.${index}.code`, "state_no_outgoing", { state: code });
      }
    });
  }

  // ---- Stage gates -------------------------------------------------------
  const gateStages = new Set<string>();
  config.gates.forEach((gate, index) => {
    const stage = clean(gate.stage);
    const name = clean(gate.name) || stage || String(index + 1);
    const path = `gates.${index}`;
    if (!stage) {
      push(`${path}.stage`, "gate_stage_required");
    } else if (!COLLAB_STAGE_PATTERN.test(stage)) {
      push(`${path}.stage`, "gate_stage_invalid", { stage });
    } else if (gateStages.has(stage)) {
      push(`${path}.stage`, "gate_stage_duplicate", { stage });
    } else {
      gateStages.add(stage);
    }
    if (clean(gate.name).length > 200) {
      push(`${path}.name`, "gate_name_too_long", { name });
    }
    if (!(GATE_COUNTERSIGN_MODES as readonly string[]).includes(gate.countersign_mode)) {
      push(`${path}.countersign_mode`, "gate_countersign_invalid", { name });
    }
    if (!(GATE_RETURN_TARGETS as readonly string[]).includes(gate.return_to)) {
      push(`${path}.return_to`, "gate_return_to_invalid", { name });
    }
    const roles = gate.roles.map(clean).filter(Boolean);
    for (const role of gate.roles) {
      if (!isValidSlug(clean(role))) {
        push(`${path}.roles`, "gate_role_invalid", { name, role });
      }
    }
    if (gate.enabled && roles.length === 0) {
      push(`${path}.roles`, "gate_roles_required", { name });
    }
  });

  // ---- Acceptances -------------------------------------------------------
  const acceptanceKeys = new Set<string>();
  config.acceptances.forEach((acceptance, index) => {
    const key = clean(acceptance.key);
    const name = clean(acceptance.name) || key || String(index + 1);
    const path = `acceptances.${index}`;
    if (!key) {
      push(`${path}.key`, "acceptance_key_required");
    } else if (!isValidSlug(key)) {
      push(`${path}.key`, "acceptance_key_invalid", { key });
    } else if (acceptanceKeys.has(key)) {
      push(`${path}.key`, "acceptance_key_duplicate", { key });
    } else {
      acceptanceKeys.add(key);
    }
    if (clean(acceptance.name).length > 200) {
      push(`${path}.name`, "acceptance_name_too_long", { name });
    }
    if (!(ACCEPTANCE_KINDS as readonly string[]).includes(acceptance.kind)) {
      push(`${path}.kind`, "acceptance_kind_invalid", { name });
    }
    for (const role of acceptance.roles) {
      if (!isValidSlug(clean(role))) {
        push(`${path}.roles`, "acceptance_role_invalid", { name, role });
      }
    }
    for (const assignee of acceptance.assignees) {
      if (!COLLAB_UUID_PATTERN.test(clean(assignee))) {
        push(`${path}.assignees`, "acceptance_assignee_invalid", { name, assignee });
      }
    }
    // Stage acceptance requires a configured role or named verifier. Final
    // overall acceptance and user final confirmation may leave both empty so
    // the server resolves the fallback chain (owner → project lead → creator)
    // or the original requirement creator (contract §6.12).
    if (
      acceptance.kind === "stage_acceptance" &&
      acceptance.roles.length === 0 &&
      acceptance.assignees.length === 0
    ) {
      push(`${path}.roles`, "acceptance_verifier_required", { name });
    }
    const criteria = clean(acceptance.criteria);
    if (!criteria) {
      push(`${path}.criteria`, "acceptance_criteria_required", { name });
    } else if (criteria.length > 4000) {
      push(`${path}.criteria`, "acceptance_criteria_too_long", { name });
    }
    const returnTo = clean(acceptance.return_to) || "resubmit";
    if (returnTo !== "resubmit" && !gateStages.has(returnTo)) {
      push(`${path}.return_to`, "acceptance_return_to_unknown", { name, stage: returnTo });
    }
  });

  return issues;
}

export function tabOfIssuePath(path: string): CollabTabKey {
  if (path.startsWith("type") || path === "name") return "basics";
  if (path.startsWith("states")) return "states";
  if (path.startsWith("edges")) return "transitions";
  if (path.startsWith("fields")) return "fields";
  if (path.startsWith("gates")) return "gates";
  if (path.startsWith("acceptances")) return "acceptances";
  return "basics";
}

export function issuesForTab(
  issues: CollabValidationIssue[],
  tab: CollabTabKey,
): CollabValidationIssue[] {
  return issues.filter((issue) => tabOfIssuePath(issue.path) === tab);
}

export function issuesAtPath(issues: CollabValidationIssue[], path: string): CollabValidationIssue[] {
  return issues.filter((issue) => issue.path === path || issue.path.startsWith(`${path}.`));
}
