import { fromDatetimeLocal, isIsoDateTime, defaultIterationEnd, toDatetimeLocal } from "./datetime";
import { isUuid, validateScope, type ScopeValidationError } from "./scope";
import {
  BRANCH_NAME_MAX,
  ITERATION_GOAL_MAX,
  ITERATION_NAME_MAX,
  RELEASE_CONTENT_KINDS,
  RELEASE_KINDS,
  RELEASE_NAME_MAX,
  RELEASE_NUMBER_MAX,
  type CollabScope,
  type IterationCreateInput,
  type IterationUpdateInput,
  type ReleaseContentKind,
  type ReleaseContentRef,
  type ReleaseCreateInput,
  type ReleaseKind,
  type ReleaseUpdateInput,
} from "./types";

/**
 * Form validation error codes. Views map these codes to localized strings;
 * keep the codes stable — tests assert on them.
 */
export type ValidationCode =
  | "required"
  | "too_long"
  | "invalid_time"
  | "not_after_start"
  | "invalid_kind"
  | "invalid_uuid"
  | "parent_required"
  | "parent_cannot_clear"
  | "duplicate_content"
  | "duplicate_requirement"
  | "no_changes";

export type FieldErrors = Record<string, ValidationCode>;

/** Counts Unicode code points like the server-side rune limits. */
function charLength(value: string): number {
  return Array.from(value).length;
}

export function validateIterationScope(scope: CollabScope | null): ScopeValidationError | null {
  return validateScope(scope);
}

export function validateRequirementRows(rows: string[]): {
  errors: FieldErrors;
  ids: string[];
} {
  const errors: FieldErrors = {};
  const ids: string[] = [];
  const seen = new Set<string>();
  rows.forEach((row, index) => {
    const id = row.trim();
    if (!id) {
      errors[`requirement_ids.${index}`] = "required";
      return;
    }
    if (!isUuid(id)) {
      errors[`requirement_ids.${index}`] = "invalid_uuid";
      return;
    }
    if (seen.has(id)) {
      errors.requirement_ids = "duplicate_requirement";
      return;
    }
    seen.add(id);
    ids.push(id);
  });
  return { errors, ids };
}

export interface IterationFormValues {
  scope: CollabScope | null;
  name: string;
  goal: string;
  /** Rows of requirement UUIDs in display order. */
  requirementIds: string[];
  /** `<input type="datetime-local">` local value. */
  startAtLocal: string;
  /** Optional; empty means the default 3-week window. */
  endAtLocal: string;
}

export function validateIterationForm(values: IterationFormValues): {
  errors: FieldErrors;
  input: IterationCreateInput | null;
} {
  const errors: FieldErrors = {};
  const scopeError = validateScope(values.scope);
  if (scopeError) errors.scope = scopeError === "unexpected_field" || scopeError === "invalid_kind" ? "invalid_kind" : "required";

  const name = values.name.trim();
  if (!name) errors.name = "required";
  else if (charLength(name) > ITERATION_NAME_MAX) errors.name = "too_long";

  const goal = values.goal;
  if (charLength(goal) > ITERATION_GOAL_MAX) errors.goal = "too_long";

  const requirementResult = validateRequirementRows(values.requirementIds);
  Object.assign(errors, requirementResult.errors);

  const startAt = fromDatetimeLocal(values.startAtLocal);
  if (!values.startAtLocal) errors.start_at = "required";
  else if (!startAt || !isIsoDateTime(startAt)) errors.start_at = "invalid_time";

  let endAt: string | null = null;
  if (values.endAtLocal) {
    endAt = fromDatetimeLocal(values.endAtLocal);
    if (!endAt || !isIsoDateTime(endAt)) errors.end_at = "invalid_time";
    else if (startAt && Date.parse(endAt) <= Date.parse(startAt)) errors.end_at = "not_after_start";
  }

  if (Object.keys(errors).length > 0 || !values.scope || !startAt) {
    return { errors, input: null };
  }
  const input: IterationCreateInput = {
    scope: values.scope,
    name,
    start_at: startAt,
  };
  if (goal !== "") input.goal = goal;
  if (requirementResult.ids.length > 0) input.requirement_ids = requirementResult.ids;
  if (endAt) input.end_at = endAt;
  return { errors, input };
}

export interface IterationEditValues {
  scope: CollabScope | null;
  name: string;
  goal: string;
  requirementIds: string[];
  startAtLocal: string;
  endAtLocal: string;
}

export function validateIterationEdit(
  current: {
    name: string;
    goal: string;
    requirement_ids: string[];
    start_at: string;
    end_at: string;
    scope: CollabScope;
  },
  values: IterationEditValues,
): { errors: FieldErrors; patch: IterationUpdateInput | null } {
  const errors: FieldErrors = {};
  const patch: IterationUpdateInput = {};

  const scopeError = validateScope(values.scope);
  if (scopeError) {
    errors.scope = scopeError === "unexpected_field" || scopeError === "invalid_kind" ? "invalid_kind" : "required";
  } else if (values.scope) {
    const same =
      values.scope.kind === current.scope.kind &&
      values.scope.tenant_id === current.scope.tenant_id &&
      (values.scope.workspace_id ?? null) === (current.scope.workspace_id ?? null) &&
      (values.scope.project_id ?? null) === (current.scope.project_id ?? null);
    if (!same) patch.scope = values.scope;
  }

  const name = values.name.trim();
  if (!name) errors.name = "required";
  else if (charLength(name) > ITERATION_NAME_MAX) errors.name = "too_long";
  else if (name !== current.name) patch.name = name;

  const goal = values.goal;
  if (charLength(goal) > ITERATION_GOAL_MAX) errors.goal = "too_long";
  else if (goal !== (current.goal ?? "")) patch.goal = goal;

  // The server treats requirement_ids as a whole-set replacement; [] clears it.
  const requirementResult = validateRequirementRows(values.requirementIds);
  Object.assign(errors, requirementResult.errors);
  if (JSON.stringify(requirementResult.ids) !== JSON.stringify(current.requirement_ids ?? [])) {
    patch.requirement_ids = requirementResult.ids;
  }

  const startAt = fromDatetimeLocal(values.startAtLocal);
  if (!values.startAtLocal) errors.start_at = "required";
  else if (!startAt || !isIsoDateTime(startAt)) errors.start_at = "invalid_time";
  else if (
    values.startAtLocal !== toDatetimeLocal(current.start_at) &&
    Date.parse(startAt) !== Date.parse(current.start_at)
  ) {
    patch.start_at = startAt;
  }

  let endAt: string | null = null;
  if (values.endAtLocal) {
    endAt = fromDatetimeLocal(values.endAtLocal);
    if (!endAt || !isIsoDateTime(endAt)) errors.end_at = "invalid_time";
    else if (startAt && Date.parse(endAt) <= Date.parse(startAt)) errors.end_at = "not_after_start";
    else if (
      values.endAtLocal !== toDatetimeLocal(current.end_at) &&
      Date.parse(endAt) !== Date.parse(current.end_at)
    ) {
      patch.end_at = endAt;
    }
  }

  if (Object.keys(errors).length === 0 && Object.keys(patch).length === 0) {
    errors._form = "no_changes";
  }
  if (Object.keys(errors).length > 0) return { errors, patch: null };
  return { errors, patch };
}

export function defaultMustMerge(kind: ReleaseKind): boolean {
  return kind !== "major";
}

export interface ReleaseContentRow {
  kind: ReleaseContentKind | "";
  id: string;
}

export interface ReleaseFormValues {
  scope: CollabScope | null;
  number: string;
  name: string;
  kind: ReleaseKind;
  parent: string;
  main: string;
  target: string;
  mustMerge: boolean;
  content: ReleaseContentRow[];
}

export function validateContentRows(rows: ReleaseContentRow[]): {
  errors: FieldErrors;
  content: ReleaseContentRef[];
} {
  const errors: FieldErrors = {};
  const content: ReleaseContentRef[] = [];
  const seen = new Set<string>();
  rows.forEach((row, index) => {
    const kind = row.kind;
    const id = row.id.trim();
    if (!kind || !(RELEASE_CONTENT_KINDS as readonly string[]).includes(kind)) {
      errors[`content.${index}.kind`] = "invalid_kind";
    }
    if (!id) errors[`content.${index}.id`] = "required";
    else if (!isUuid(id)) errors[`content.${index}.id`] = "invalid_uuid";
    if (kind && id) {
      const dedupeKey = `${kind}:${id}`;
      if (seen.has(dedupeKey)) errors.content = "duplicate_content";
      seen.add(dedupeKey);
      content.push({ kind: kind as ReleaseContentKind, id });
    }
  });
  return { errors, content };
}

function validateReleaseCommon(
  values: ReleaseFormValues,
  options: { requireParent: boolean },
): {
  errors: FieldErrors;
  content: ReleaseContentRef[];
  parent: string | undefined;
  name: string;
} {
  const errors: FieldErrors = {};
  const scopeError = validateScope(values.scope);
  if (scopeError) errors.scope = scopeError === "unexpected_field" || scopeError === "invalid_kind" ? "invalid_kind" : "required";

  const number = values.number.trim();
  if (!number) errors.number = "required";
  else if (charLength(number) > RELEASE_NUMBER_MAX) errors.number = "too_long";

  const name = values.name;
  if (charLength(name) > RELEASE_NAME_MAX) errors.name = "too_long";

  if (!(RELEASE_KINDS as readonly string[]).includes(values.kind)) errors.kind = "invalid_kind";

  const parent = values.parent.trim();
  if (!parent) {
    // On edit an empty field can mean an unchanged parent filtered out of the
    // response; the PATCH simply omits parent. Create still requires one for
    // patch/temp releases.
    if (options.requireParent && (values.kind === "patch" || values.kind === "temp")) {
      errors.parent = "parent_required";
    }
  } else if (!isUuid(parent)) {
    errors.parent = "invalid_uuid";
  }

  const main = values.main.trim();
  if (!main) errors.main = "required";
  else if (charLength(main) > BRANCH_NAME_MAX) errors.main = "too_long";
  const target = values.target.trim();
  if (!target) errors.target = "required";
  else if (charLength(target) > BRANCH_NAME_MAX) errors.target = "too_long";

  const contentResult = validateContentRows(values.content);
  Object.assign(errors, contentResult.errors);

  return { errors, content: contentResult.content, parent: parent || undefined, name };
}

export function validateReleaseForm(values: ReleaseFormValues): {
  errors: FieldErrors;
  input: ReleaseCreateInput | null;
} {
  const { errors, content, parent, name } = validateReleaseCommon(values, { requireParent: true });
  if (Object.keys(errors).length > 0 || !values.scope) {
    return { errors, input: null };
  }
  const input: ReleaseCreateInput = {
    scope: values.scope,
    number: values.number.trim(),
    kind: values.kind,
    main: values.main.trim(),
    target: values.target.trim(),
    must_merge: values.mustMerge,
    content,
  };
  if (name !== "") input.name = name;
  if (parent) input.parent = parent;
  return { errors, input };
}

export function validateReleaseEdit(
  current: {
    number: string;
    name: string;
    kind: ReleaseKind;
    parent: string | null;
    main: string;
    target: string;
    must_merge: boolean;
    content: ReleaseContentRef[];
    scope: CollabScope;
  },
  values: ReleaseFormValues,
): { errors: FieldErrors; patch: ReleaseUpdateInput | null } {
  const { errors, content, parent, name } = validateReleaseCommon(values, { requireParent: false });
  const patch: ReleaseUpdateInput = {};
  if (!parent && current.parent !== null) {
    // Contract v0.1.1: PATCH parent null/"" is INVALID_FIELD for every kind;
    // there is no detach operation, so the UI never emits an empty parent.
    errors.parent = "parent_cannot_clear";
  }
  if (Object.keys(errors).length === 0) {
    const number = values.number.trim();
    if (number !== current.number) patch.number = number;
    if (name !== current.name) patch.name = name;
    if (parent && parent !== current.parent) {
      patch.parent = parent;
    }
    const main = values.main.trim();
    if (main !== current.main) patch.main = main;
    const target = values.target.trim();
    if (target !== current.target) patch.target = target;
    if (values.mustMerge !== current.must_merge) patch.must_merge = values.mustMerge;
    const currentContent = JSON.stringify(current.content);
    if (JSON.stringify(content) !== currentContent) patch.content = content;
    if (values.scope) {
      const same =
        values.scope.kind === current.scope.kind &&
        values.scope.tenant_id === current.scope.tenant_id &&
        (values.scope.workspace_id ?? null) === (current.scope.workspace_id ?? null) &&
        (values.scope.project_id ?? null) === (current.scope.project_id ?? null);
      if (!same) patch.scope = values.scope;
    }
    if (Object.keys(patch).length === 0) errors._form = "no_changes";
  }
  if (Object.keys(errors).length > 0) return { errors, patch: null };
  return { errors, patch };
}

/** Preview of the end time the server will default to when `end_at` is omitted. */
export function previewIterationEnd(startAtLocal: string): string | null {
  const startAt = fromDatetimeLocal(startAtLocal);
  if (!startAt) return null;
  return defaultIterationEnd(startAt);
}

export function toReleaseFormValues(release: {
  scope: CollabScope;
  number: string;
  name: string;
  kind: ReleaseKind;
  parent: string | null;
  main: string;
  target: string;
  must_merge: boolean;
  content: ReleaseContentRef[];
}): ReleaseFormValues {
  return {
    scope: release.scope,
    number: release.number,
    name: release.name,
    kind: release.kind,
    parent: release.parent ?? "",
    main: release.main,
    target: release.target,
    mustMerge: release.must_merge,
    content: release.content.map((item) => ({ kind: item.kind, id: item.id })),
  };
}
