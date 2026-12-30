import { z } from "zod";
import {
  ACCEPTANCE_KINDS,
  boolWithDefault,
  CollabScopeSchema,
  listOf,
  nullableString,
  numberWithDefault,
  stringList,
  stringWithDefault,
  type AcceptanceKind,
  type CollabScope,
  type CollabTemplateConfig,
} from "./schema";

/**
 * Collaboration v1 acceptance (acceptance stage / final acceptance / user
 * final confirmation) types and lenient Zod schemas.
 *
 * Shapes follow `docs/collab-v1-contract.md` §6.12 and the T-12a server
 * implementation (`server/internal/collabv1/acceptance_*.go`):
 * `GET /acceptances`, `POST /acceptances`, `GET /acceptances/{id}`,
 * `POST /acceptances/{id}/decide`. Reads stay lenient so older/newer servers
 * degrade gracefully; writes serialize only documented request fields.
 */

export const ACCEPTANCE_RESULTS = [
  "pending",
  "passed",
  "returned",
  "rejected",
  "exempt",
] as const;
export type AcceptanceResult = (typeof ACCEPTANCE_RESULTS)[number];
const AcceptanceResultSchema = z.enum(ACCEPTANCE_RESULTS).catch("pending");

const AcceptanceKindSchema = z.enum(ACCEPTANCE_KINDS).catch("stage_acceptance");

/** Human decision inputs; `pending` and `exempt` are system-generated. */
export const ACCEPTANCE_DECISION_RESULTS = ["passed", "returned", "rejected"] as const;
export type AcceptanceDecisionResult = (typeof ACCEPTANCE_DECISION_RESULTS)[number];

export const ACCEPTANCE_VIEWS = ["to_me", "pending", "submitted", "all"] as const;
export type AcceptanceListView = (typeof ACCEPTANCE_VIEWS)[number];

export const ACCEPTANCE_ACTOR_KINDS = ["user", "agent"] as const;
export type AcceptanceActorKind = (typeof ACCEPTANCE_ACTOR_KINDS)[number];
const AcceptanceActorKindSchema = z.enum(ACCEPTANCE_ACTOR_KINDS).catch("user");

export const ACCEPTANCE_SOURCES = [
  "designated",
  "configured_role",
  "configured_assignee",
  "requirement_owner",
  "project_lead",
  "requirement_creator",
] as const;
export type AcceptanceSource = (typeof ACCEPTANCE_SOURCES)[number];

export const ACCEPTANCE_FALLBACK_SOURCES = [
  "requirement_owner",
  "project_lead",
  "requirement_creator",
] as const;
export type AcceptanceFallbackSource = (typeof ACCEPTANCE_FALLBACK_SOURCES)[number];

export const ACCEPTANCE_DECISION_SOURCES = ["stage", "final", "user_final"] as const;
export type AcceptanceDecisionSource = (typeof ACCEPTANCE_DECISION_SOURCES)[number];

export const ACCEPTANCE_PROOF_TYPES = [
  "file",
  "link",
  "text",
  "commit",
  "pr",
  "test",
  "run",
] as const;
export type AcceptanceProofType = (typeof ACCEPTANCE_PROOF_TYPES)[number];
const AcceptanceProofTypeSchema = z.enum(ACCEPTANCE_PROOF_TYPES).catch("text");

export const ACCEPTANCE_SUBJECT_KINDS = ["requirement"] as const;
export type AcceptanceSubjectKind = (typeof ACCEPTANCE_SUBJECT_KINDS)[number];

export const ACCEPTANCE_PROOF_TYPES_LIST: readonly AcceptanceProofType[] =
  ACCEPTANCE_PROOF_TYPES;

export const AcceptanceProofSchema = z
  .object({
    type: AcceptanceProofTypeSchema,
    ref: stringWithDefault(""),
    note: stringWithDefault(""),
  })
  .loose();
export type AcceptanceProof = z.infer<typeof AcceptanceProofSchema>;

export const AcceptanceSubjectSchema = z
  .object({
    kind: z.enum(ACCEPTANCE_SUBJECT_KINDS).catch("requirement"),
    id: stringWithDefault(""),
  })
  .loose();
export type AcceptanceSubject = z.infer<typeof AcceptanceSubjectSchema>;

const optionalProofSchema = z
  .preprocess(
    (value) =>
      value && typeof value === "object" && !Array.isArray(value) ? value : undefined,
    AcceptanceProofSchema.optional(),
  )
  .optional();

function resultSelector(value: unknown, key: string): string | undefined {
  if (typeof value === "string" && value.trim() !== "") return value;
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const record = value as Record<string, unknown>;
    const nested = record[key] ?? record.status ?? record.result ?? record.conclusion;
    if (typeof nested === "string" && nested.trim() !== "") return nested;
  }
  return undefined;
}

function subjectFromUnknown(value: unknown): unknown {
  if (typeof value === "string") return { kind: "requirement", id: value };
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const record = value as Record<string, unknown>;
    return {
      kind: "requirement",
      id:
        typeof record.id === "string"
          ? record.id
          : typeof record.subject_id === "string"
            ? record.subject_id
            : typeof record.requirement_id === "string"
              ? record.requirement_id
              : "",
    };
  }
  return { kind: "requirement", id: "" };
}

export const AcceptanceRecordSchema = z
  .object({
    id: stringWithDefault(""),
    scope: CollabScopeSchema,
    rev: numberWithDefault(0),
    subject: z.preprocess(subjectFromUnknown, AcceptanceSubjectSchema),
    key: stringWithDefault(""),
    name: stringWithDefault(""),
    kind: AcceptanceKindSchema,
    round: z.preprocess(
      (value) =>
        typeof value === "number" && Number.isFinite(value)
          ? value
          : typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))
            ? Number(value)
            : undefined,
      z.number().default(1),
    ),
    template_id: stringWithDefault(""),
    template_version: numberWithDefault(0),
    template_rev: numberWithDefault(0),
    status: z.preprocess(
      (value) => resultSelector(value, "status") ?? "pending",
      AcceptanceResultSchema,
    ),
    result: z.preprocess(
      (value) => resultSelector(value, "result") ?? "pending",
      AcceptanceResultSchema,
    ),
    state: z.preprocess(
      (value) => resultSelector(value, "state") ?? "pending",
      AcceptanceResultSchema,
    ),
    source: stringWithDefault(""),
    fallback_source: stringWithDefault(""),
    decision_source: stringWithDefault(""),
    assignee: stringWithDefault(""),
    assignees: stringList,
    roles: stringList,
    criteria: stringWithDefault(""),
    evidence_required: boolWithDefault(false),
    proof: optionalProofSchema,
    reason: stringWithDefault(""),
    opinion: stringWithDefault(""),
    return_to: stringWithDefault("resubmit"),
    returned_to: stringWithDefault(""),
    decided_by: nullableString.optional(),
    actual_acceptor: nullableString.optional(),
    decided_at: nullableString.optional(),
    baseline_id: nullableString.optional(),
    baseline_no: numberWithDefault(0),
    previous_acceptance_id: nullableString.optional(),
    created_by: stringWithDefault(""),
    updated_by: stringWithDefault(""),
    created_by_kind: AcceptanceActorKindSchema,
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    allowed_actions: stringList,
  })
  .loose();
export type AcceptanceRecord = z.infer<typeof AcceptanceRecordSchema>;

export const AcceptanceEnvelopeSchema = z
  .object({
    data: AcceptanceRecordSchema,
    allowed_actions: stringList,
    trace_id: stringWithDefault(""),
  })
  .loose();
export type AcceptanceEnvelope = z.infer<typeof AcceptanceEnvelopeSchema>;

export const AcceptanceListSchema = z
  .object({
    items: listOf(AcceptanceRecordSchema),
    next_cursor: stringWithDefault(""),
    trace_id: stringWithDefault(""),
  })
  .loose();
export type AcceptanceList = z.infer<typeof AcceptanceListSchema>;

export interface CollabAcceptanceListParams {
  scope: CollabScope;
  view?: AcceptanceListView;
  status?: AcceptanceResult | AcceptanceResult[];
  kind?: AcceptanceKind | AcceptanceKind[];
  subjectKind?: AcceptanceSubjectKind;
  subjectId?: string;
  key?: string;
  limit?: number;
  cursor?: string;
}

export interface CollabAcceptanceCreateInput {
  scope: CollabScope;
  subject: AcceptanceSubject;
  key?: string;
  kind?: AcceptanceKind;
  name?: string;
  criteria?: string;
  assignee?: string;
  assignees?: string[];
  roles?: string[];
  proof?: AcceptanceProof | null;
}

export interface CollabAcceptanceDecideInput {
  result: AcceptanceDecisionResult;
  reason?: string;
  opinion?: string;
  proof?: AcceptanceProof | null;
}

export interface AcceptanceDecideActor {
  id: string;
  kind: AcceptanceActorKind;
}

/**
 * Fill derived fields on a parsed record so the workbench can rely on a single
 * normalized shape: `status`/`result`/`state` agree, `fallback_source` and
 * `decision_source` have contract defaults, the primary assignee mirrors the
 * first assignee, and `actual_acceptor` mirrors `decided_by`.
 */
export function normalizeAcceptanceRecord(record: AcceptanceRecord): AcceptanceRecord {
  const status = record.status;
  const kind = record.kind;
  const decisionSource =
    record.decision_source.trim() ||
    (kind === "user_final" ? "user_final" : kind === "final_acceptance" ? "final" : "stage");
  const source = record.source.trim();
  const fallbackSource = record.fallback_source.trim() || source;
  const assignees = [...new Set(record.assignees.map((id) => id.trim()).filter(Boolean))];
  const roles = [...new Set(record.roles.map((role) => role.trim()).filter(Boolean))];
  const assignee = record.assignee.trim() || assignees[0] || "";
  if (!assignees.includes(assignee) && assignee) assignees.unshift(assignee);
  const returnedTo =
    record.returned_to.trim() ||
    (status === "returned" || status === "rejected"
      ? record.return_to.trim() || "resubmit"
      : "");
  const decidedBy = record.decided_by?.trim() || "";
  const actualAcceptor = record.actual_acceptor?.trim() || decidedBy;
  const reason = record.reason.trim() || record.opinion.trim();
  const opinion = record.opinion.trim() || reason;
  const round = record.round > 0 ? record.round : 1;
  const returnTo = record.return_to.trim() || "resubmit";
  const key = record.key.trim();
  const name = record.name.trim() || key || kind;
  const subject = {
    kind: "requirement" as const,
    id: record.subject.id.trim(),
  };
  const proof =
    record.proof && record.proof.ref.trim()
      ? { ...record.proof, ref: record.proof.ref.trim(), note: record.proof.note.trim() }
      : undefined;

  return {
    ...record,
    subject,
    proof,
    key,
    name,
    kind,
    round,
    status,
    result: status,
    state: status,
    source,
    fallback_source: fallbackSource,
    decision_source: decisionSource,
    assignee,
    assignees,
    roles,
    return_to: returnTo,
    returned_to: returnedTo,
    decided_by: decidedBy || null,
    actual_acceptor: actualAcceptor || null,
    decided_at: record.decided_at?.trim() || null,
    previous_acceptance_id: record.previous_acceptance_id?.trim() || null,
    baseline_id: record.baseline_id?.trim() || null,
    reason,
    opinion,
  };
}

export function parseAcceptanceRecord(raw: unknown): AcceptanceRecord {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return normalizeAcceptanceRecord(AcceptanceRecordSchema.parse({}));
  }
  const source = raw as Record<string, unknown>;
  const shaped: Record<string, unknown> = { ...source };
  if (shaped.status === undefined) {
    shaped.status = source.status ?? source.result ?? source.state ?? source.conclusion;
  }
  if (shaped.result === undefined) {
    shaped.result = source.result ?? source.status ?? source.state ?? source.conclusion;
  }
  if (shaped.subject === undefined) {
    shaped.subject = source.subject ?? source.subject_id ?? source.requirement_id;
  }
  if (shaped.decided_by === undefined) {
    shaped.decided_by =
      source.decided_by ?? source.actual_acceptor ?? source.decided_by_user_id ?? null;
  }
  if (shaped.actual_acceptor === undefined) {
    shaped.actual_acceptor = source.actual_acceptor ?? source.decided_by ?? null;
  }
  if (shaped.reason === undefined) {
    shaped.reason = source.reason ?? source.opinion ?? "";
  }
  if (shaped.opinion === undefined) {
    shaped.opinion = source.opinion ?? source.reason ?? "";
  }
  if (shaped.fallback_source === undefined) {
    shaped.fallback_source = source.fallback_source ?? source.source ?? "";
  }
  if (shaped.previous_acceptance_id === undefined) {
    shaped.previous_acceptance_id =
      source.previous_acceptance_id ?? source.previous_acceptance ?? null;
  }
  if (shaped.allowed_actions === undefined) {
    shaped.allowed_actions = Array.isArray(source.allowed_actions)
      ? source.allowed_actions
      : [];
  }
  return normalizeAcceptanceRecord(AcceptanceRecordSchema.parse(shaped));
}

export function acceptanceProofOf(
  type: AcceptanceProofType,
  ref: string,
  note?: string,
): AcceptanceProof {
  return { type, ref: ref.trim(), note: (note ?? "").trim() };
}

export function isBlankAcceptanceProof(proof: AcceptanceProof | null | undefined): boolean {
  return !proof || !proof.ref.trim();
}

export function makeAcceptanceSubject(id: string): AcceptanceSubject {
  return { kind: "requirement", id: id.trim() };
}

export function acceptanceIsPending(record: AcceptanceRecord): boolean {
  return record.status === "pending";
}

export function acceptanceIsPassed(record: AcceptanceRecord): boolean {
  return record.status === "passed";
}

export function acceptanceIsExempt(record: AcceptanceRecord): boolean {
  return record.status === "exempt";
}

export function acceptanceIsSettled(record: AcceptanceRecord): boolean {
  return record.status === "passed" || record.status === "exempt";
}

export function acceptanceIsUserFinal(record: AcceptanceRecord): boolean {
  return record.kind === "user_final";
}

export function acceptanceIsFinal(record: AcceptanceRecord): boolean {
  return record.kind === "final_acceptance";
}

export function acceptanceIsStage(record: AcceptanceRecord): boolean {
  return record.kind === "stage_acceptance";
}

export function acceptanceIsFallbackSource(source: string): boolean {
  return (ACCEPTANCE_FALLBACK_SOURCES as readonly string[]).includes(source);
}

export function acceptanceRequiresReason(result: AcceptanceDecisionResult): boolean {
  return result === "returned" || result === "rejected";
}

export function acceptanceNeedsEvidence(record: AcceptanceRecord): boolean {
  if (!record.evidence_required) return false;
  if (record.proof && record.proof.ref.trim() !== "") return false;
  return true;
}

export type AcceptanceDecideBlockReason =
  | "agent"
  | "not_pending"
  | "not_assignee"
  | "no_permission";

export interface AcceptanceDecideEligibility {
  allowed: boolean;
  reason?: AcceptanceDecideBlockReason;
}

/**
 * Decide eligibility mirrors the server rule: only a human assignee of a
 * pending round with the `decide` action may submit a decision. Agents are
 * never accepted as human acceptors, even when delegated to an eligible user.
 */
export function acceptanceDecideEligibility(
  record: AcceptanceRecord,
  actor: AcceptanceDecideActor,
  options?: { allowedActions?: string[] },
): AcceptanceDecideEligibility {
  if (actor.kind !== "user") return { allowed: false, reason: "agent" };
  if (!acceptanceIsPending(record)) return { allowed: false, reason: "not_pending" };
  const actorId = actor.id.trim();
  if (!actorId) return { allowed: false, reason: "not_assignee" };
  if (options?.allowedActions && options.allowedActions.length > 0) {
    if (!options.allowedActions.includes("decide")) {
      return { allowed: false, reason: "no_permission" };
    }
    return { allowed: true };
  }
  if (record.allowed_actions.length > 0 && !record.allowed_actions.includes("decide")) {
    return { allowed: false, reason: "no_permission" };
  }
  if (!record.assignees.includes(actorId)) {
    return { allowed: false, reason: "not_assignee" };
  }
  return { allowed: true };
}

/** Group records by subject + key so the UI can show every round kept. */
export function acceptanceHistoryFor(
  records: AcceptanceRecord[],
  record: AcceptanceRecord,
): AcceptanceRecord[] {
  return records
    .filter(
      (item) =>
        item.subject.id === record.subject.id &&
        item.subject.kind === record.subject.kind &&
        item.key === record.key &&
        (record.key !== "" || item.id === record.id),
    )
    .slice()
    .sort((a, b) => a.round - b.round || a.id.localeCompare(b.id));
}

export function acceptanceLatestFor(
  records: AcceptanceRecord[],
  subjectId: string,
  key: string,
): AcceptanceRecord | null {
  const matching = records
    .filter(
      (item) => item.subject.id === subjectId && item.key === key,
    )
    .slice()
    .sort(
      (a, b) =>
        b.round - a.round ||
        b.updated_at.localeCompare(a.updated_at) ||
        a.id.localeCompare(b.id),
    );
  return matching[0] ?? null;
}

/**
 * A declarative description of the default S1–S5 flow (contract §6.12):
 * S1 product confirmation, S2 architecture confirmation, S3 development
 * confirmation including unit tests, S4 test confirmation, and S5 final
 * overall acceptance plus the separate user final confirmation. Unit tests are
 * part of S3 evidence and never a standalone stage.
 */
export const DEFAULT_FLOW_GATES = [
  { stage: "S1", name: "产品确认", roles: ["product_manager"] },
  { stage: "S2", name: "架构确认", roles: ["tech_manager"] },
  { stage: "S3", name: "开发确认（含单元测试）", roles: ["developer"] },
  { stage: "S4", name: "测试确认", roles: ["tester"] },
] as const;

export const DEFAULT_FLOW_ACCEPTANCES = [
  {
    key: "final_overall_acceptance",
    name: "最终整体验收",
    kind: "final_acceptance" as const,
    roles: [] as string[],
    assignees: [] as string[],
    criteria: "",
    evidence_required: true,
    return_to: "S3",
  },
  {
    key: "user_final_confirmation",
    name: "用户最终验收",
    kind: "user_final" as const,
    roles: [] as string[],
    assignees: [] as string[],
    criteria: "",
    evidence_required: false,
    return_to: "resubmit",
  },
] as const;

export type FlowStepKind =
  | "gate"
  | "stage_acceptance"
  | "final_acceptance"
  | "user_final";

export type FlowStepState =
  | "not_started"
  | "pending"
  | "passed"
  | "returned"
  | "rejected"
  | "exempt"
  | "blocked";

export interface FlowProgressStep {
  id: string;
  kind: FlowStepKind;
  key: string;
  name: string;
  roles: string[];
  state: FlowStepState;
  round: number;
  recordId?: string;
  reason?: string;
  source?: string;
  fallbackSource?: string;
  actualAcceptor?: string;
  decidedBy?: string;
  decidedAt?: string;
  isFallback?: boolean;
  /** True when a gate/final step is a default-flow representation without records. */
  placeholder?: boolean;
}

export interface FlowProgressInput {
  template?: Pick<CollabTemplateConfig, "gates" | "acceptances"> | null;
  gates?: Array<{
    id: string;
    stage: string;
    stage_name?: string;
    result: string;
    status?: string;
    round?: number;
    updated_at?: string;
    decided_by?: string | null;
    decided_at?: string | null;
    outcome_reason?: string;
    reason?: string;
    source?: string;
    template_id?: string;
    template_version?: number;
    template_rev?: number;
  }>;
  acceptances?: AcceptanceRecord[];
  subjectId?: string;
}

export interface FlowProgress {
  subjectId: string;
  steps: FlowProgressStep[];
  stageSteps: FlowProgressStep[];
  finalAcceptance: FlowProgressStep | null;
  userFinal: FlowProgressStep | null;
  currentStepId: string | null;
  /** True when every internal stage gate is passed/exempt. */
  internalStagesComplete: boolean;
  /** Final acceptance is independent from user final confirmation. */
  finalAcceptancePassed: boolean;
  /** User final confirmation is never inferred; true only for an explicit passed row. */
  userFinalConfirmed: boolean;
  usesDefaultFlow: boolean;
}

function gateStepState(result: string): FlowStepState {
  switch (result) {
    case "passed":
      return "passed";
    case "exempt":
      return "exempt";
    case "returned":
      return "returned";
    case "rejected":
      return "rejected";
    case "partially_passed":
    case "paused":
      return "blocked";
    case "pending":
    default:
      return "pending";
  }
}

function acceptanceStepState(status: string): FlowStepState {
  switch (status) {
    case "passed":
      return "passed";
    case "exempt":
      return "exempt";
    case "returned":
      return "returned";
    case "rejected":
      return "rejected";
    case "pending":
    default:
      return "pending";
  }
}

function latestGateFor(
  gates: NonNullable<FlowProgressInput["gates"]>,
  stage: string,
) {
  return (
    gates
      .filter((gate) => gate.stage === stage)
      .slice()
      .sort(
        (a, b) =>
          (b.round ?? 1) - (a.round ?? 1) ||
          (b.updated_at ?? "").localeCompare(a.updated_at ?? "") ||
          b.id.localeCompare(a.id),
      )[0] ?? null
  );
}

type FlowGateDef = { stage: string; name: string; roles: string[] };

type FlowAcceptanceDef = {
  key: string;
  name: string;
  kind: AcceptanceKind;
  roles: string[];
  assignees: string[];
  criteria: string;
  evidence_required: boolean;
  return_to: string;
};

/**
 * Derive a read-only flow progress timeline for one requirement from its
 * template configuration (or the default S1–S5 flow when no template config is
 * available) and its gate/acceptance records. User final confirmation is
 * rendered as its own step and is never inferred from internal completion,
 * stage gates, or a passed final overall acceptance.
 */
export function buildFlowProgress(input: FlowProgressInput): FlowProgress {
  const gates = input.gates ?? [];
  const acceptances = input.acceptances ?? [];
  const subjectId = (input.subjectId ?? "").trim();
  const template = input.template ?? null;
  const usesDefaultFlow = !template;
  const templateGates =
    template?.gates
      .filter((gate) => gate.enabled !== false)
      .map((gate) => ({
        stage: gate.stage.trim(),
        name: gate.name.trim() || gate.stage.trim(),
        roles: gate.roles,
      }))
      .filter((gate) => gate.stage !== "") ?? [];
  const defaultGateDefs: FlowGateDef[] = DEFAULT_FLOW_GATES.map((gate) => ({
    stage: gate.stage,
    name: gate.name,
    roles: [...gate.roles],
  }));
  const gateDefs =
    templateGates.length > 0
      ? templateGates
      : template
        ? []
        : (() => {
            const merged: FlowGateDef[] = [...defaultGateDefs];
            const seen = new Set(merged.map((gate) => gate.stage));
            for (const extra of dedupeGateDefs(gates)) {
              if (seen.has(extra.stage)) continue;
              seen.add(extra.stage);
              merged.push(extra);
            }
            return merged;
          })();
  const templateAcceptances =
    template?.acceptances.map((acceptance) => ({
      key: acceptance.key.trim(),
      name: acceptance.name.trim() || acceptance.key.trim(),
      kind: acceptance.kind,
      roles: acceptance.roles,
      assignees: acceptance.assignees,
      criteria: acceptance.criteria,
      evidence_required: acceptance.evidence_required,
      return_to: acceptance.return_to,
    })) ?? [];
  const configuredAcceptanceDefs = templateAcceptances.filter(
    (acceptance) => acceptance.key !== "",
  );
  const acceptanceDefs =
    template && configuredAcceptanceDefs.length > 0
      ? configuredAcceptanceDefs
      : template
        ? dedupeAcceptanceDefs(acceptances)
        : (() => {
            const defaults: FlowAcceptanceDef[] = DEFAULT_FLOW_ACCEPTANCES.map(
              (acceptance) => ({
                key: acceptance.key,
                name: acceptance.name,
                kind: acceptance.kind,
                roles: [...acceptance.roles],
                assignees: [...acceptance.assignees],
                criteria: acceptance.criteria,
                evidence_required: acceptance.evidence_required,
                return_to: acceptance.return_to,
              }),
            );
            const seen = new Set(defaults.map((def) => `${def.key}:${def.kind}`));
            const merged: FlowAcceptanceDef[] = [...defaults];
            for (const extra of dedupeAcceptanceDefs(acceptances)) {
              const id = `${extra.key}:${extra.kind}`;
              if (seen.has(id)) continue;
              if (extra.kind === "final_acceptance" || extra.kind === "user_final") continue;
              seen.add(id);
              merged.push(extra);
            }
            return merged;
          })();

  const stageSteps: FlowProgressStep[] = [];
  for (const gateDef of gateDefs) {
    const record = latestGateFor(gates, gateDef.stage);
    const result = record?.result ?? record?.status ?? "";
    const state: FlowStepState = record ? gateStepState(result) : "not_started";
    stageSteps.push({
      id: `gate:${gateDef.stage}`,
      kind: "gate",
      key: gateDef.stage,
      name: gateDef.name || record?.stage_name || gateDef.stage,
      roles: gateDef.roles,
      state,
      round: record?.round ?? 0,
      recordId: record?.id,
      reason: record?.outcome_reason || record?.reason || "",
      decidedBy: record?.decided_by?.trim() || "",
      decidedAt: record?.decided_at?.trim() || "",
      placeholder: !record,
    });
  }

  let finalAcceptance: FlowProgressStep | null = null;
  let userFinal: FlowProgressStep | null = null;
  const otherAcceptanceDefs = acceptanceDefs.filter(
    (def) => def.kind === "stage_acceptance",
  );
  for (const def of otherAcceptanceDefs) {
    const record = latestAcceptance(acceptances, subjectId, def.key, def.kind);
    stageSteps.push(
      acceptanceStep(def.key, def.name, def.kind, def.roles, record, def.key),
    );
  }

  const finalDef = acceptanceDefs.find((def) => def.kind === "final_acceptance");
  const finalRecord =
    (finalDef ? latestAcceptance(acceptances, subjectId, finalDef.key, "final_acceptance") : null) ??
    latestAcceptance(acceptances, subjectId, undefined, "final_acceptance");
  if (finalDef || finalRecord) {
    finalAcceptance = acceptanceStep(
      finalDef?.key || finalRecord?.key || "final_acceptance",
      finalDef?.name || finalRecord?.name || "最终整体验收",
      "final_acceptance",
      finalDef?.roles ?? [],
      finalRecord,
      finalDef?.key,
    );
  }

  const userFinalDef = acceptanceDefs.find((def) => def.kind === "user_final");
  const userFinalRecord =
    (userFinalDef ? latestAcceptance(acceptances, subjectId, userFinalDef.key, "user_final") : null) ??
    latestAcceptance(acceptances, subjectId, undefined, "user_final");
  if (userFinalDef || userFinalRecord) {
    userFinal = acceptanceStep(
      userFinalDef?.key || userFinalRecord?.key || "user_final",
      userFinalDef?.name || userFinalRecord?.name || "用户最终验收",
      "user_final",
      userFinalDef?.roles ?? [],
      userFinalRecord,
      userFinalDef?.key,
    );
  }

  const steps = [
    ...stageSteps,
    ...(finalAcceptance ? [finalAcceptance] : []),
    ...(userFinal ? [userFinal] : []),
  ];

  const internalStageSteps = steps.filter(
    (step) => step.kind === "gate" || step.kind === "stage_acceptance",
  );
  const internalStagesComplete =
    internalStageSteps.length > 0 &&
    internalStageSteps.every(
      (step) => step.state === "passed" || step.state === "exempt",
    );

  const orderedForCurrent = steps.filter((step) => step.kind !== "user_final");
  const currentStep =
    orderedForCurrent.find(
      (step) => step.state !== "passed" && step.state !== "exempt",
    ) ?? null;
  const noInternalSteps = orderedForCurrent.length === 0;
  const currentStepId =
    currentStep?.id ??
    (noInternalSteps ? null : userFinal && userFinal.state !== "passed" ? userFinal.id : null);

  return {
    subjectId,
    steps,
    stageSteps,
    finalAcceptance,
    userFinal,
    currentStepId:
      currentStepId ??
      (orderedForCurrent.length > 0 && userFinal && userFinal.state !== "passed"
        ? userFinal.id
        : null),
    internalStagesComplete,
    finalAcceptancePassed: finalAcceptance?.state === "passed",
    userFinalConfirmed: userFinal?.state === "passed",
    usesDefaultFlow,
  };
}

function acceptanceStep(
  key: string,
  name: string,
  kind: AcceptanceKind,
  roles: string[],
  record: AcceptanceRecord | null,
  defKey?: string,
): FlowProgressStep {
  const source = record?.source ?? "";
  const fallbackSource = record?.fallback_source ?? "";
  const isFallback =
    acceptanceIsFallbackSource(source) ||
    (fallbackSource !== "" && acceptanceIsFallbackSource(fallbackSource));
  return {
    id: `${kind === "stage_acceptance" ? "acceptance" : kind}:${defKey ?? key}`,
    kind,
    key,
    name: record?.name || name || key,
    roles: record?.roles.length ? record.roles : roles,
    state: record ? acceptanceStepState(record.status) : "not_started",
    round: record?.round ?? 0,
    recordId: record?.id,
    reason: record?.reason ?? "",
    source,
    fallbackSource,
    actualAcceptor: record?.actual_acceptor ?? record?.decided_by ?? "",
    decidedBy: record?.decided_by ?? "",
    decidedAt: record?.decided_at ?? "",
    isFallback,
    placeholder: !record,
  };
}

function latestAcceptance(
  acceptances: AcceptanceRecord[],
  subjectId: string,
  key: string | undefined,
  kind: AcceptanceKind,
): AcceptanceRecord | null {
  const matching = acceptances
    .filter(
      (record) =>
        (subjectId === "" || record.subject.id === subjectId) &&
        (key ? record.key === key : record.kind === kind),
    )
    .slice()
    .sort(
      (a, b) =>
        b.round - a.round ||
        b.updated_at.localeCompare(a.updated_at) ||
        a.id.localeCompare(b.id),
    );
  return matching[0] ?? null;
}

function dedupeGateDefs(
  gates: NonNullable<FlowProgressInput["gates"]>,
): Array<{ stage: string; name: string; roles: string[] }> {
  const seen = new Set<string>();
  const out: Array<{ stage: string; name: string; roles: string[] }> = [];
  for (const gate of gates) {
    const stage = gate.stage.trim();
    if (!stage || seen.has(stage)) continue;
    seen.add(stage);
    out.push({ stage, name: gate.stage_name?.trim() || stage, roles: [] });
  }
  return out;
}

function dedupeAcceptanceDefs(acceptances: AcceptanceRecord[]): Array<{
  key: string;
  name: string;
  kind: AcceptanceKind;
  roles: string[];
  assignees: string[];
  criteria: string;
  evidence_required: boolean;
  return_to: string;
}> {
  const seen = new Set<string>();
  const out: Array<{
    key: string;
    name: string;
    kind: AcceptanceKind;
    roles: string[];
    assignees: string[];
    criteria: string;
    evidence_required: boolean;
    return_to: string;
  }> = [];
  for (const record of acceptances) {
    const id = `${record.key}:${record.kind}`;
    if (seen.has(id)) continue;
    seen.add(id);
    out.push({
      key: record.key,
      name: record.name,
      kind: record.kind,
      roles: record.roles,
      assignees: record.assignees,
      criteria: record.criteria,
      evidence_required: record.evidence_required,
      return_to: record.return_to,
    });
  }
  return out;
}

export function parseAcceptanceList(raw: unknown): AcceptanceList {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return { items: [], next_cursor: "", trace_id: "" };
  }
  const parsed = AcceptanceListSchema.safeParse(raw);
  if (!parsed.success) {
    return { items: [], next_cursor: "", trace_id: "" };
  }
  return {
    ...parsed.data,
    items: parsed.data.items.map(normalizeAcceptanceRecord),
  };
}
