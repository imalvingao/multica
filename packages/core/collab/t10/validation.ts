import {
  ATTACHMENT_SVG_FORBIDDEN,
  ATTACHMENT_TOO_LARGE,
  COLLAB_MAX_ATTACHMENT_BYTES,
  HANDOVER_STATES,
  type AttachmentValidationError,
  type CollabScope,
  type CreateRequirementInput,
  type Receiver,
  type TransitionInput,
} from "./types";
import {
  allowedTransitionTargets,
  findTransitionEdge,
  normalizeScope,
} from "./schema";
import type {
  CollabRoleAssignment,
  CollabRequirement,
  RequirementTemplate,
  TemplateEdge,
  TemplateField,
} from "./schema";

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

/** Canonical (lowercase hyphenated) UUID check used for id fields. */
export function isUuid(value: unknown): value is string {
  return typeof value === "string" && UUID_RE.test(value);
}

export type ScopeField = "tenant_id" | "workspace_id" | "project_id";
export interface ScopeFieldError {
  field: ScopeField;
  reason: "required" | "invalid";
}

export function validateScope(scope: CollabScope | null | undefined): ScopeFieldError[] {
  if (!scope) {
    return [{ field: "tenant_id", reason: "required" }];
  }
  const normalized = normalizeScope(scope);
  const errors: ScopeFieldError[] = [];
  if (!normalized.tenant_id) {
    errors.push({ field: "tenant_id", reason: "required" });
  } else if (!isUuid(normalized.tenant_id)) {
    errors.push({ field: "tenant_id", reason: "invalid" });
  }
  if (normalized.kind === "workspace" || normalized.kind === "project") {
    if (!normalized.workspace_id) {
      errors.push({ field: "workspace_id", reason: "required" });
    } else if (!isUuid(normalized.workspace_id)) {
      errors.push({ field: "workspace_id", reason: "invalid" });
    }
  }
  if (normalized.kind === "project") {
    if (!normalized.project_id) {
      errors.push({ field: "project_id", reason: "required" });
    } else if (!isUuid(normalized.project_id)) {
      errors.push({ field: "project_id", reason: "invalid" });
    }
  }
  return errors;
}

export function isScopeValid(scope: CollabScope | null | undefined): boolean {
  return validateScope(scope).length === 0;
}

export interface AttachmentLike {
  name: string;
  size: number;
  type?: string | null;
}

export function isSvgFile(file: Pick<AttachmentLike, "name" | "type">): boolean {
  const type = (file.type ?? "").split(";")[0]?.trim().toLowerCase() ?? "";
  if (type === "image/svg+xml") return true;
  const name = (file.name ?? "").trim().toLowerCase();
  return name.endsWith(".svg") || name.endsWith(".svgz");
}

/**
 * Mirrors the contract's client-side attachment gate: files over 50 MB and
 * SVG files are rejected before upload.
 */
export function validateAttachment(
  file: AttachmentLike | null | undefined,
): AttachmentValidationError | null {
  if (!file) return null;
  if (isSvgFile(file)) return ATTACHMENT_SVG_FORBIDDEN;
  if (!Number.isFinite(file.size) || file.size > COLLAB_MAX_ATTACHMENT_BYTES) {
    return ATTACHMENT_TOO_LARGE;
  }
  return null;
}

export type ValidationReason =
  | "required"
  | "invalid"
  | "number"
  | "not_allowed"
  | "locked"
  | "template_missing"
  | "no_permission"
  | "receiver_out_of_scope";

/** Reason code -> key inside the `collab` i18n namespace. */
export const VALIDATION_KEYS: Record<ValidationReason, string> = {
  required: "validation.required",
  invalid: "validation.invalid",
  number: "validation.number",
  not_allowed: "validation.not_allowed",
  locked: "validation.locked",
  template_missing: "validation.template_missing",
  no_permission: "validation.no_permission",
  receiver_out_of_scope: "validation.receiver_out_of_scope",
};

export type ValidationIssueMap = Record<string, ValidationReason>;

function isBlank(value: unknown): boolean {
  if (value === undefined || value === null) return true;
  if (typeof value === "string") return value.trim() === "";
  if (Array.isArray(value)) return value.length === 0;
  return false;
}

function toFiniteNumber(value: unknown): number | null {
  if (typeof value === "number" && Number.isFinite(value)) return value;
  if (typeof value === "string" && value.trim() !== "") {
    const parsed = Number(value);
    if (Number.isFinite(parsed)) return parsed;
  }
  return null;
}

function validateFieldValue(
  field: TemplateField,
  value: unknown,
): ValidationReason | null {
  if (field.type === "number" && !isBlank(value) && toFiniteNumber(value) === null) {
    return "number";
  }
  if (
    (field.type === "select" ||
      field.type === "enum" ||
      field.type === "radio" ||
      field.type === "single_select") &&
    field.options.length > 0 &&
    !isBlank(value) &&
    typeof value === "string" &&
    !field.options.some((option) => option.value === value)
  ) {
    return "not_allowed";
  }
  return null;
}

export function validateCreateRequirement(
  input: CreateRequirementInput,
  template: RequirementTemplate | null | undefined,
): ValidationIssueMap {
  const issues: ValidationIssueMap = {};

  for (const error of validateScope(input.scope)) {
    issues[`scope.${error.field}`] = error.reason;
  }

  if (!template) {
    issues.template = "required";
  } else {
    if (!input.type.trim()) {
      issues.type = "required";
    } else if (template.type && input.type.trim() !== template.type) {
      issues.type = "not_allowed";
    }
  }
  if (isBlank(input.type)) {
    if (!issues.type) issues.type = "required";
  }

  if (isBlank(input.title)) {
    issues.title = "required";
  }

  if (!isBlank(input.owner) && !isUuid(input.owner.trim())) {
    issues.owner = "invalid";
  }

  if (template) {
    for (const field of template.fields) {
      const value = input.values?.[field.key];
      if (isBlank(value)) {
        if (field.required) issues[`fields.${field.key}`] = "required";
        continue;
      }
      const reason = validateFieldValue(field, value);
      if (reason) issues[`fields.${field.key}`] = reason;
    }

    const assignments = input.roles ?? [];
    for (const role of template.roles) {
      const matches = assignments.filter(
        (assignment) => assignment && assignment.role === role.role,
      );
      const hasAssignee = matches.some((assignment) => {
        const user = (assignment.user ?? "").trim();
        const users = (assignment.users ?? [])
          .map((item) => item.trim())
          .filter(Boolean);
        return user !== "" || users.length > 0;
      });
      if (!hasAssignee) {
        if (role.required) issues[`roles.${role.role}`] = "required";
        continue;
      }
      for (const assignment of matches) {
        const ids = [
          ...((assignment.user ?? "").trim() ? [(assignment.user ?? "").trim()] : []),
          ...(assignment.users ?? []).map((item) => item.trim()).filter(Boolean),
        ];
        if (ids.some((id) => !isUuid(id))) {
          issues[`roles.${role.role}`] = "invalid";
          break;
        }
      }
    }
  }

  return issues;
}

export function hasAction(
  entity: { allowed_actions?: string[] } | string[] | null | undefined,
  action: string,
): boolean {
  if (!entity) return false;
  const actions = Array.isArray(entity) ? entity : entity.allowed_actions;
  return Array.isArray(actions) && actions.includes(action);
}

export function canTransition(
  requirement: Pick<
    CollabRequirement,
    "state" | "allowed_actions" | "handover_locked" | "in_flight"
  > | null | undefined,
  template: RequirementTemplate | null | undefined,
): boolean {
  if (!requirement) return false;
  if (!hasAction(requirement, "transition")) return false;
  if (requirement.handover_locked || requirement.in_flight) return false;
  if (!template) return false;
  return allowedTransitionTargets(template, requirement.state).length > 0;
}

export interface ValidateTransitionContext {
  requirement: Pick<
    CollabRequirement,
    "state" | "allowed_actions" | "handover_locked" | "in_flight"
  > & {
    roles?: CollabRequirement["roles"];
  };
  template: RequirementTemplate | null | undefined;
}

/**
 * Receiver kinds accepted by an edge's `receiver_scope`. An absent or empty
 * kinds list leaves both contract receiver kinds open, matching the server.
 */
export function allowedReceiverKinds(
  edge: TemplateEdge | null | undefined,
): Receiver["kind"][] {
  const rawKinds = edge?.receiver_scope?.kinds ?? [];
  if (rawKinds.length === 0) return ["user", "agent"];
  const kinds: Receiver["kind"][] = [];
  for (const kind of rawKinds) {
    if ((kind === "user" || kind === "agent") && !kinds.includes(kind)) {
      kinds.push(kind);
    }
  }
  return kinds;
}

/**
 * Mirrors the server's `receiver_scope` rules for client feedback: kinds,
 * allowed role assignees from the requirement, and explicit user IDs. The
 * server remains the final authority.
 */
export function receiverScopeIssue(
  edge: TemplateEdge | null | undefined,
  requirement: { roles?: CollabRoleAssignment[] },
  receiver: Receiver,
): ValidationReason | null {
  const scope = edge?.receiver_scope;
  if (!scope) return null;
  const id = (receiver.id ?? "").trim();
  if (scope.kinds.length > 0 && !scope.kinds.includes(receiver.kind)) {
    return "receiver_out_of_scope";
  }
  if (scope.roles.length > 0) {
    const allowedRoles = new Set(scope.roles);
    const eligibleUsers = new Set<string>();
    for (const assignment of requirement.roles ?? []) {
      if (!allowedRoles.has(assignment.role)) continue;
      for (const assignee of roleAssigneeIds(assignment)) {
        eligibleUsers.add(assignee);
      }
    }
    if (!eligibleUsers.has(id)) return "receiver_out_of_scope";
  }
  if (scope.user_ids.length > 0 && !scope.user_ids.includes(id)) {
    return "receiver_out_of_scope";
  }
  return null;
}

function edgeRequiresComment(edge: TemplateEdge | null): boolean {
  return edge?.requires_comment === true;
}

function edgeRequiresReceivers(edge: TemplateEdge | null, target: string): boolean {
  if (!edge) return false;
  if (typeof edge.requires_receivers === "boolean") return edge.requires_receivers;
  if (typeof edge.handover_required === "boolean") return edge.handover_required;
  return HANDOVER_STATES.includes(target);
}

export function validateTransition(
  input: TransitionInput,
  context: ValidateTransitionContext,
): ValidationIssueMap {
  const { requirement, template } = context;
  const issues: ValidationIssueMap = {};

  if (!hasAction(requirement, "transition")) {
    issues.general = "no_permission";
  }
  if (requirement.handover_locked || requirement.in_flight) {
    issues.general = "locked";
  }
  if (!template) {
    if (!issues.general) issues.general = "template_missing";
    return issues;
  }

  const target = input.to.trim();
  if (!target) {
    issues.to = "required";
  } else if (!allowedTransitionTargets(template, requirement.state).includes(target)) {
    issues.to = "not_allowed";
  }

  const edge = target ? findTransitionEdge(template, requirement.state, target) : null;

  if (edge && edgeRequiresComment(edge) && isBlank(input.comment)) {
    issues.comment = "required";
  }

  const receivers = input.receivers ?? [];
  if (edgeRequiresReceivers(edge, target) && receivers.length === 0) {
    issues.receivers = "required";
  } else if (
    receivers.some(
      (receiver) =>
        !receiver ||
        (receiver.kind !== "user" && receiver.kind !== "agent") ||
        !isUuid((receiver.id ?? "").trim()),
    )
  ) {
    issues.receivers = "invalid";
  } else if (
    receivers.some(
      (receiver) => receiverScopeIssue(edge, requirement, receiver) !== null,
    )
  ) {
    issues.receivers = "receiver_out_of_scope";
  }

  const requiredFieldKeys = new Set<string>(edge?.required_fields ?? []);
  for (const field of template.fields) {
    if (field.required_on_transition) requiredFieldKeys.add(field.key);
  }
  for (const key of requiredFieldKeys) {
    const field = template.fields.find((item) => item.key === key);
    const value = input.values?.[key];
    if (isBlank(value)) {
      issues[`fields.${key}`] = "required";
      continue;
    }
    if (field) {
      const reason = validateFieldValue(field, value);
      if (reason) issues[`fields.${key}`] = reason;
    }
  }

  return issues;
}

/** Convenience for role lists rendered outside forms (detail page). */
export function roleAssigneeIds(role: CollabRoleAssignment): string[] {
  const ids: string[] = [];
  if (role.user && role.user.trim()) ids.push(role.user.trim());
  for (const id of role.users ?? []) {
    if (id.trim()) ids.push(id.trim());
  }
  return ids;
}
