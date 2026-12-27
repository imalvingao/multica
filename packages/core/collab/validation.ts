import { BUILT_IN_FIELDS, type CollabTemplateConfig } from "./schema";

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

const CODE_PATTERN = /^[a-z][a-z0-9_]*$/;
const BUILT_IN = new Set<string>(BUILT_IN_FIELDS);

function clean(value: string | null | undefined): string {
  return (value ?? "").trim();
}

function isValidCode(value: string): boolean {
  return CODE_PATTERN.test(value);
}

function hasDuplicates(values: string[]): string | null {
  const seen = new Set<string>();
  for (const value of values) {
    if (seen.has(value)) return value;
    seen.add(value);
  }
  return null;
}

/**
 * Validate a template configuration against REQ-MUL-002 §6.2/§7.2/§7.3 and
 * the v1 contract's template boundary. Pure and deterministic: both the editor
 * and tests call the same rules, and the save button is gated on `length === 0`.
 */
export function validateTemplateConfig(config: CollabTemplateConfig): CollabValidationIssue[] {
  const issues: CollabValidationIssue[] = [];
  const push = (path: string, code: string, params?: Record<string, string | number>) => {
    issues.push(params ? { path, code, params } : { path, code });
  };

  // ---- Type basics -------------------------------------------------------
  const typeCode = clean(config.type.code);
  if (!typeCode) push("type.code", "type_code_required");
  else if (!isValidCode(typeCode)) push("type.code", "type_code_invalid");
  if (!clean(config.type.name)) push("type.name", "type_name_required");

  // ---- States ------------------------------------------------------------
  const stateCodes: string[] = [];
  const stateCodeSet = new Set<string>();
  config.states.forEach((state, index) => {
    const code = clean(state.code);
    stateCodes.push(code);
    if (!code) {
      push(`states.${index}.code`, "state_code_required");
    } else if (!isValidCode(code)) {
      push(`states.${index}.code`, "state_code_invalid", { code });
    } else if (stateCodeSet.has(code)) {
      push(`states.${index}.code`, "state_code_duplicate", { code });
    } else {
      stateCodeSet.add(code);
    }
    if (!clean(state.name)) push(`states.${index}.name`, "state_name_required", { code: code || String(index + 1) });
  });
  if (config.states.length === 0) {
    push("states", "states_empty");
  } else {
    const starts = config.states.filter((state) => state.is_start).length;
    if (starts === 0) push("states", "state_start_missing");
    if (starts > 1) push("states", "state_start_multiple");
    if (!config.states.some((state) => state.is_terminal)) {
      push("states", "state_terminal_missing");
    }
    if (!config.states.some((state) => state.category === "baseline")) {
      push("states", "state_baseline_missing");
    }
  }

  // ---- Custom fields -----------------------------------------------------
  const fieldKeys: string[] = [];
  const fieldKeySet = new Set<string>();
  config.fields.forEach((field, index) => {
    const key = clean(field.key);
    fieldKeys.push(key);
    if (!key) {
      push(`fields.${index}.key`, "field_key_required");
    } else if (!isValidCode(key)) {
      push(`fields.${index}.key`, "field_key_invalid", { field: key });
    } else if (BUILT_IN.has(key)) {
      push(`fields.${index}.key`, "field_key_builtin", { field: key });
    } else if (fieldKeySet.has(key)) {
      push(`fields.${index}.key`, "field_key_duplicate", { field: key });
    } else {
      fieldKeySet.add(key);
    }
    if (!clean(field.label)) push(`fields.${index}.label`, "field_label_required", { field: key || String(index + 1) });
    if (field.type === "select" || field.type === "multi_select") {
      const options = field.options.map(clean).filter(Boolean);
      if (options.length === 0) {
        push(`fields.${index}.options`, "field_options_required", { field: key || String(index + 1) });
      }
      const dup = hasDuplicates(options);
      if (dup) push(`fields.${index}.options`, "field_options_duplicate", { field: key || String(index + 1), option: dup });
      if (field.type === "select" && clean(field.default_value) && !options.includes(clean(field.default_value))) {
        push(`fields.${index}.default_value`, "field_default_invalid", { field: key || String(index + 1) });
      }
    }
  });
  const knownFields = new Set<string>([...BUILT_IN_FIELDS, ...fieldKeySet]);

  // ---- Transitions -------------------------------------------------------
  const edgeKeys = new Set<string>();
  config.edges.forEach((edge, index) => {
    const from = clean(edge.from);
    const to = clean(edge.to);
    const params = { from: from || "?", to: to || "?", field: "" };
    if (!from) push(`edges.${index}.from`, "edge_from_required");
    if (!to) push(`edges.${index}.to`, "edge_to_required");
    if (from && !stateCodeSet.has(from)) {
      push(`edges.${index}.from`, "edge_state_unknown", { ...params, from });
    }
    if (to && !stateCodeSet.has(to)) {
      push(`edges.${index}.to`, "edge_state_unknown", { ...params, to });
    }
    if (from && to) {
      if (from === to) push(`edges.${index}.to`, "edge_self_loop", { from, to });
      const key = `${from}->${to}`;
      if (edgeKeys.has(key)) push(`edges.${index}.to`, "edge_duplicate", { from, to });
      edgeKeys.add(key);
    }
    for (const field of edge.required_fields) {
      if (!knownFields.has(field)) {
        push(`edges.${index}.required_fields`, "edge_required_field_unknown", { ...params, field });
      }
    }
    for (const field of Object.keys(edge.default_values)) {
      if (!knownFields.has(field)) {
        push(`edges.${index}.default_values`, "edge_default_field_unknown", { ...params, field });
      }
    }
    for (const field of edge.editable_fields) {
      if (!knownFields.has(field)) {
        push(`edges.${index}.editable_fields`, "edge_editable_field_unknown", { ...params, field });
      }
    }
    for (const field of edge.visible_fields) {
      if (!knownFields.has(field)) {
        push(`edges.${index}.visible_fields`, "edge_visible_field_unknown", { ...params, field });
      }
    }
    if (edge.receiver_scope === "role" && edge.receiver_roles.map(clean).filter(Boolean).length === 0) {
      push(`edges.${index}.receiver_roles`, "edge_receiver_roles_required", { from, to });
    }
    if (edge.handover_required && edge.receiver_scope === "none") {
      push(`edges.${index}.receiver_scope`, "edge_handover_receiver_required", { from, to });
    }
  });
  void edgeKeys; // used above; kept for readability of the grouping

  // ---- Stage gates -------------------------------------------------------
  const gateKeys: string[] = [];
  config.gates.forEach((gate, index) => {
    const key = clean(gate.key);
    gateKeys.push(key);
    if (!key) push(`gates.${index}.key`, "gate_key_required");
    else if (!isValidCode(key)) push(`gates.${index}.key`, "gate_key_invalid", { key });
    if (!clean(gate.name)) push(`gates.${index}.name`, "gate_name_required", { key: key || String(index + 1) });
    if (gate.enabled) {
      if (!clean(gate.stage)) {
        push(`gates.${index}.stage`, "gate_stage_required", { name: clean(gate.name) || key || String(index + 1) });
      } else if (!stateCodeSet.has(clean(gate.stage))) {
        push(`gates.${index}.stage`, "gate_stage_unknown", { name: clean(gate.name) || key || String(index + 1), stage: clean(gate.stage) });
      }
      if (gate.check_roles.map(clean).filter(Boolean).length === 0) {
        push(`gates.${index}.check_roles`, "gate_roles_required", { name: clean(gate.name) || key || String(index + 1) });
      }
      if (!clean(gate.pass_condition)) {
        push(`gates.${index}.pass_condition`, "gate_pass_condition_required", { name: clean(gate.name) || key || String(index + 1) });
      }
      if (!clean(gate.return_condition)) {
        push(`gates.${index}.return_condition`, "gate_return_condition_required", { name: clean(gate.name) || key || String(index + 1) });
      }
      if (gate.timeout_hours !== null && !(gate.timeout_hours > 0)) {
        push(`gates.${index}.timeout_hours`, "gate_timeout_invalid", { name: clean(gate.name) || key || String(index + 1) });
      }
    }
  });
  const dupGate = hasDuplicates(gateKeys.filter(Boolean));
  if (dupGate) {
    config.gates.forEach((gate, index) => {
      if (clean(gate.key) === dupGate && config.gates.findIndex((g) => clean(g.key) === dupGate) !== index) {
        push(`gates.${index}.key`, "gate_key_duplicate", { key: dupGate });
      }
    });
  }

  // ---- Acceptances -------------------------------------------------------
  const acceptanceKeys: string[] = [];
  config.acceptances.forEach((acceptance, index) => {
    const key = clean(acceptance.key);
    const name = clean(acceptance.name) || key || String(index + 1);
    acceptanceKeys.push(key);
    if (!key) push(`acceptances.${index}.key`, "acceptance_key_required");
    else if (!isValidCode(key)) push(`acceptances.${index}.key`, "acceptance_key_invalid", { key });
    if (!clean(acceptance.name)) push(`acceptances.${index}.name`, "acceptance_name_required", { key: key || String(index + 1) });
    if (acceptance.enabled) {
      const roles = acceptance.roles.map(clean).filter(Boolean);
      const assignees = acceptance.assignees.map(clean).filter(Boolean);
      if (roles.length === 0 && assignees.length === 0) {
        push(`acceptances.${index}.roles`, "acceptance_verifier_required", { name });
      }
      if (!clean(acceptance.criteria)) {
        push(`acceptances.${index}.criteria`, "acceptance_criteria_required", { name });
      }
      if (!clean(acceptance.return_path)) {
        push(`acceptances.${index}.return_path`, "acceptance_return_path_required", { name });
      } else if (!stateCodeSet.has(clean(acceptance.return_path))) {
        push(`acceptances.${index}.return_path`, "acceptance_return_path_unknown", { name, state: clean(acceptance.return_path) });
      }
    }
  });
  const dupAcceptance = hasDuplicates(acceptanceKeys.filter(Boolean));
  if (dupAcceptance) {
    config.acceptances.forEach((acceptance, index) => {
      if (
        clean(acceptance.key) === dupAcceptance &&
        config.acceptances.findIndex((a) => clean(a.key) === dupAcceptance) !== index
      ) {
        push(`acceptances.${index}.key`, "acceptance_key_duplicate", { key: dupAcceptance });
      }
    });
  }

  return issues;
}

export function tabOfIssuePath(path: string): CollabTabKey {
  if (path.startsWith("type")) return "basics";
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
