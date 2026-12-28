import { z } from "zod";
import {
  boolWithDefault,
  CollabScopeSchema,
  listOf,
  nullableString,
  numberWithDefault,
  stringList,
  stringWithDefault,
  TemplateGateSchema,
  type CollabScope,
  type TemplateGate,
} from "./schema";

/**
 * Collaboration v1 stage gate (stage check) types and lenient Zod schemas.
 *
 * Endpoint surface, enums, permissions and human-only rules follow T-11a
 * `docs/collab-v1-contract.md` §6.11 (`GET /gates`, `POST /gates`,
 * `GET /gates/{id}`, `POST /gates/{id}/vote`, `POST /gates/{id}/reopen`).
 * Parsing is lenient on reads so an older/newer server degrades gracefully;
 * writes serialize only documented request fields.
 */

export const GATE_VOTE_RESULTS = ["pass", "return", "reject"] as const;
export type GateVoteResult = (typeof GATE_VOTE_RESULTS)[number];
const GateVoteResultSchema = z.enum(GATE_VOTE_RESULTS).catch("pass");

export const GATE_RECORD_RESULTS = [
  "pending",
  "partially_passed",
  "passed",
  "returned",
  "rejected",
  "exempt",
  "paused",
  "superseded",
] as const;
export type GateRecordResult = (typeof GATE_RECORD_RESULTS)[number];
const GateRecordResultSchema = z.enum(GATE_RECORD_RESULTS).catch("pending");

export const GATE_ACTIVE_STATUSES: ReadonlyArray<GateRecordResult> = [
  "pending",
  "partially_passed",
];

export const GATE_SUBJECT_KINDS = ["requirement"] as const;
export type GateSubjectKind = (typeof GATE_SUBJECT_KINDS)[number];
const GateSubjectKindSchema = z.enum(GATE_SUBJECT_KINDS).catch("requirement");

export const GATE_PROOF_TYPES = [
  "file",
  "link",
  "text",
  "commit",
  "pr",
  "test",
  "run",
] as const;
export type GateProofType = (typeof GATE_PROOF_TYPES)[number];
const GateProofTypeSchema = z.enum(GATE_PROOF_TYPES).catch("text");

export const GATE_ACTOR_KINDS = ["user", "agent"] as const;
export type GateActorKind = (typeof GATE_ACTOR_KINDS)[number];
const GateActorKindSchema = z.enum(GATE_ACTOR_KINDS).catch("user");

export const GATE_LIST_VIEWS = ["to_me", "pending", "all", "submitted"] as const;
export type GateListView = (typeof GATE_LIST_VIEWS)[number];

export const GATE_RETURN_TARGET_OPTIONS = ["current", "previous"] as const;
export type GateReturnTargetOption = (typeof GATE_RETURN_TARGET_OPTIONS)[number];

export const GATE_EXEMPT_BASIS = "template_allow_exempt";
export const GATE_SOD_OVERRIDE_BASIS = "stage_gate.separation_of_duties=false";

export const GateProofSchema = z
  .object({
    type: GateProofTypeSchema,
    ref: stringWithDefault(""),
    note: stringWithDefault(""),
  })
  .loose();
export type GateProof = z.infer<typeof GateProofSchema>;

export const GateActorSchema = z
  .object({
    kind: GateActorKindSchema,
    id: stringWithDefault(""),
    name: stringWithDefault(""),
  })
  .loose();
export type GateActor = z.infer<typeof GateActorSchema>;

export const GateSubjectSchema = z
  .object({
    kind: GateSubjectKindSchema,
    id: stringWithDefault(""),
  })
  .loose();
export type GateSubject = z.infer<typeof GateSubjectSchema>;

const GateConfigSnapshotSchema = TemplateGateSchema.extend({
  stage_order: stringList,
});
export type GateConfigSnapshot = z.infer<typeof GateConfigSnapshotSchema>;

const optionalProofSchema = z
  .preprocess(
    (value) =>
      value && typeof value === "object" && !Array.isArray(value) ? value : undefined,
    GateProofSchema.optional(),
  )
  .optional();

export const GateVoteSchema = z
  .object({
    id: stringWithDefault(""),
    gate_id: stringWithDefault(""),
    user_id: stringWithDefault(""),
    actual_checker: stringWithDefault(""),
    role: stringWithDefault(""),
    result: GateVoteResultSchema,
    reason: stringWithDefault(""),
    return_to: stringWithDefault(""),
    proof: optionalProofSchema,
    round: numberWithDefault(1),
    separation_of_duties: boolWithDefault(true),
    separation_of_duties_override: boolWithDefault(false),
    separation_of_duties_override_basis: nullableString.optional(),
    voted_at: stringWithDefault(""),
    // Compatibility aliases filled by normalizeGateVote for the workbench UI.
    actor_id: stringWithDefault(""),
    actor_kind: GateActorKindSchema,
    actor_name: stringWithDefault(""),
  })
  .loose();
export type GateVote = z.infer<typeof GateVoteSchema>;

export const GateRosterRoleSchema = z
  .object({
    role: stringWithDefault(""),
    users: stringList,
    source: stringWithDefault(""),
    mode: stringWithDefault(""),
    policy_rev: numberWithDefault(0),
  })
  .loose();
export type GateRosterRole = z.infer<typeof GateRosterRoleSchema>;

export const GateRoleStateSchema = z
  .object({
    role: stringWithDefault(""),
    users: stringList,
    candidates: stringList,
    source: stringWithDefault(""),
    mode: stringWithDefault(""),
    policy_rev: numberWithDefault(0),
    exempt: boolWithDefault(false),
    blocked_reason: nullableString,
    votes: listOf(GateVoteSchema),
  })
  .loose();
export type GateRoleState = z.infer<typeof GateRoleStateSchema>;

export const GateSubmissionSchema = z
  .object({
    id: stringWithDefault(""),
    round: numberWithDefault(1),
    submitted_by: z
      .preprocess(
        (value) => actorFromUnknown(value),
        GateActorSchema.nullable(),
      )
      .optional(),
    submitted_at: stringWithDefault(""),
    proof: optionalProofSchema,
    proofs: listOf(GateProofSchema),
  })
  .loose();
export type GateSubmission = z.infer<typeof GateSubmissionSchema>;

export const GateRecordSchema = z
  .object({
    id: stringWithDefault(""),
    scope: CollabScopeSchema,
    rev: numberWithDefault(0),
    subject: z.preprocess(
      (value) =>
        value && typeof value === "object" && !Array.isArray(value)
          ? value
          : { kind: "requirement", id: "" },
      GateSubjectSchema,
    ),
    stage: stringWithDefault(""),
    name: stringWithDefault(""),
    stage_name: stringWithDefault(""),
    subject_title: stringWithDefault(""),
    requirement_id: nullableString.optional(),
    template_id: stringWithDefault(""),
    template_version: numberWithDefault(0),
    template_rev: numberWithDefault(0),
    status: z.preprocess(
      (value) => selectorString(value, "status") ?? "pending",
      GateRecordResultSchema,
    ),
    config: z.preprocess(
      (value) =>
        value && typeof value === "object" && !Array.isArray(value) ? value : {},
      GateConfigSnapshotSchema,
    ),
    snapshot: z.preprocess(
      (value) =>
        value && typeof value === "object" && !Array.isArray(value) ? value : {},
      GateConfigSnapshotSchema,
    ),
    roster: listOf(GateRosterRoleSchema),
    checkers: stringList,
    votes: listOf(GateVoteSchema),
    proof: optionalProofSchema,
    submitted_by: z
      .preprocess(
        (value) => actorFromUnknown(value),
        GateActorSchema.nullable(),
      )
      .optional(),
    submitted_by_kind: GateActorKindSchema,
    submitted_by_user: nullableString.optional(),
    actual_executor_user_id: nullableString.optional(),
    return_to: stringWithDefault(""),
    returned_stage: stringWithDefault(""),
    next_executable_stage: stringWithDefault(""),
    outcome_reason: stringWithDefault(""),
    previous_gate_id: nullableString.optional(),
    decided_by: nullableString,
    decided_at: nullableString,
    created_by: stringWithDefault(""),
    updated_by: stringWithDefault(""),
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    round: z.preprocess(
      (value) =>
        typeof value === "number" && Number.isFinite(value)
          ? value
          : typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))
            ? Number(value)
            : undefined,
      z.number().default(1),
    ),
    result: z.preprocess(
      (value) => selectorString(value, "result") ?? "pending",
      GateRecordResultSchema,
    ),
    source: stringWithDefault(""),
    basis: stringWithDefault(""),
    allow_basis: stringWithDefault(""),
    exempt: boolWithDefault(false),
    roles: listOf(
      z.preprocess(
        (value) => (typeof value === "string" ? { role: value } : value),
        GateRoleStateSchema,
      ),
    ),
    submissions: z.preprocess(
      (value) => (Array.isArray(value) ? value : []),
      z.array(GateSubmissionSchema).default([]),
    ),
    submitted_at: nullableString,
    reason: stringWithDefault(""),
    opinion: stringWithDefault(""),
    next_stage: stringWithDefault(""),
    separation_of_duties: boolWithDefault(true),
    evidence: z.preprocess(
      (value) => evidenceFromUnknown(value),
      z.array(GateProofSchema).default([]),
    ),
    allowed_actions: stringList,
  })
  .loose();
export type GateRecord = z.infer<typeof GateRecordSchema>;

export const CollabGateEnvelopeSchema = z
  .object({
    data: GateRecordSchema,
    allowed_actions: stringList,
    trace_id: stringWithDefault(""),
  })
  .loose();
export type CollabGateEnvelope = z.infer<typeof CollabGateEnvelopeSchema>;

export const CollabGateListSchema = z
  .object({
    items: listOf(GateRecordSchema),
    next_cursor: stringWithDefault(""),
    trace_id: stringWithDefault(""),
  })
  .loose();
export type CollabGateList = z.infer<typeof CollabGateListSchema>;

export interface CollabGateListParams {
  scope: CollabScope;
  view?: GateListView;
  status?: GateRecordResult | GateRecordResult[];
  stage?: string;
  subjectKind?: GateSubjectKind;
  subjectId?: string;
  limit?: number;
  cursor?: string;
}

export interface CollabGateSubmitInput {
  scope: CollabScope;
  subject: GateSubject;
  stage: string;
  proof?: GateProof | null;
  /** Optional executor UUID for agent submissions; never inferred from the agent. */
  actualExecutorUserId?: string | null;
}

export interface CollabGateVoteInput {
  result: GateVoteResult;
  reason?: string;
  returnTo?: GateReturnTargetOption | null;
  proof?: GateProof | null;
}

export interface CollabGateReopenInput {
  proof?: GateProof | null;
  /** May only repeat the paused round's preserved executor; never replace it. */
  actualExecutorUserId?: string | null;
}

function selectorString(value: unknown, key: string): string | undefined {
  if (typeof value === "string" && value.trim() !== "") return value;
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const record = value as Record<string, unknown>;
    const nested = record[key] ?? record.conclusion ?? record.status;
    if (typeof nested === "string" && nested.trim() !== "") return nested;
  }
  return undefined;
}

function actorFromUnknown(value: unknown): GateActor | null {
  if (typeof value === "string") {
    return value.trim() ? { kind: "user", id: value, name: "" } : null;
  }
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const record = value as Record<string, unknown>;
    const rawKind = record.kind ?? record.type ?? record.actor_kind;
    const kind =
      rawKind === "agent" || rawKind === "user" ? rawKind : undefined;
    const id =
      typeof record.id === "string"
        ? record.id
        : typeof record.actor_id === "string"
          ? record.actor_id
          : typeof record.user_id === "string"
            ? record.user_id
            : "";
    if (!kind && !id) return null;
    return {
      kind: kind ?? "user",
      id,
      name: typeof record.name === "string" ? record.name : "",
    };
  }
  return null;
}

function evidenceFromUnknown(value: unknown): unknown[] {
  if (Array.isArray(value)) return value;
  if (value && typeof value === "object" && !Array.isArray(value)) return [value];
  return [];
}

function rawField(raw: unknown, keys: string[]): unknown {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const record = raw as Record<string, unknown>;
  for (const key of keys) {
    if (record[key] !== undefined && record[key] !== null) return record[key];
  }
  return undefined;
}

/** Parse and normalize one gate record from an API payload. */
export function parseGateRecord(raw: unknown): GateRecord {
  return normalizeGateRecord(parseRawGateRecord(raw));
}

function parseRawGateRecord(raw: unknown): GateRecord {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    const empty = GateRecordSchema.parse({});
    return empty;
  }
  const source = raw as Record<string, unknown>;
  const shaped: Record<string, unknown> = { ...source };
  const configRaw =
    source.config ?? source.gate_config ?? source.snapshot ?? source.gate ?? undefined;
  if (configRaw !== undefined) shaped.config = configRaw;
  if (shaped.snapshot === undefined) shaped.snapshot = configRaw ?? undefined;
  if (shaped.status === undefined) {
    shaped.status = source.status ?? source.result ?? source.conclusion ?? source.outcome;
  }
  if (shaped.result === undefined) {
    shaped.result = source.result ?? source.status ?? source.conclusion ?? source.outcome;
  }
  if (shaped.round === undefined) {
    shaped.round = source.round ?? source.current_round;
  }
  if (shaped.submitted_by === undefined) {
    shaped.submitted_by = source.submitted_by ?? source.submitter ?? null;
  }
  if (shaped.submitted_by_kind === undefined) {
    const fromSource = source.submitted_by_kind;
    const fromActor = rawField(source.submitted_by ?? source.submitter, ["kind", "type"]);
    if (fromSource === "agent" || fromSource === "user") shaped.submitted_by_kind = fromSource;
    else if (fromActor === "agent" || fromActor === "user") shaped.submitted_by_kind = fromActor;
  }
  if (shaped.submitted_at === undefined) {
    shaped.submitted_at = source.submitted_at ?? source.submitter_at ?? source.created_at ?? null;
  }
  if (shaped.decided_by === undefined) {
    shaped.decided_by =
      source.decided_by ?? source.actual_checker ?? source.actual_checker_id ?? null;
  }
  if (shaped.decided_at === undefined) {
    shaped.decided_at = source.decided_at ?? source.checked_at ?? null;
  }
  if (shaped.return_to === undefined) {
    shaped.return_to = source.return_to ?? source.return_target ?? "";
  }
  if (shaped.next_stage === undefined) {
    shaped.next_stage = source.next_stage ?? source.next_executable_stage ?? "";
  }
  if (shaped.allow_basis === undefined) {
    shaped.allow_basis = source.allow_basis ?? source.basis ?? "";
  }
  if (shaped.reason === undefined) {
    shaped.reason = source.reason ?? source.outcome_reason ?? source.opinion ?? "";
  }
  if (shaped.proof === undefined && source.proof) shaped.proof = source.proof;
  if (shaped.evidence === undefined) {
    shaped.evidence = source.evidence ?? source.proofs ?? source.proof ?? [];
  }
  if (shaped.separation_of_duties === undefined && configRaw) {
    const snapshotMode = rawField(configRaw, ["separation_of_duties"]);
    if (typeof snapshotMode === "boolean") shaped.separation_of_duties = snapshotMode;
  }
  return GateRecordSchema.parse(shaped);
}

function normalizeGateVote(vote: GateVote): GateVote {
  const actorId = (vote.actual_checker || vote.user_id || vote.actor_id).trim();
  return {
    ...vote,
    actor_id: actorId,
    actor_kind: "user",
    actor_name: vote.actor_name.trim(),
    user_id: vote.user_id.trim() || actorId,
    actual_checker: vote.actual_checker.trim() || actorId,
    role: vote.role.trim(),
    reason: vote.reason.trim(),
    separation_of_duties_override_basis:
      vote.separation_of_duties_override_basis ?? null,
  };
}

function voteRoles(vote: GateVote): string[] {
  return vote.role
    .split(",")
    .map((role) => role.trim())
    .filter(Boolean);
}

/**
 * Fill derived fields on a parsed record: config snapshot defaults, role
 * states from the frozen roster and votes, flattened evidence, submitter and
 * executor attribution.
 */
export function normalizeGateRecord(record: GateRecord): GateRecord {
  const configSource =
    record.config.stage ||
    record.config.name ||
    record.config.roles.length > 0 ||
    record.config.stage_order.length > 0
      ? record.config
      : record.snapshot;
  const config: GateConfigSnapshot = { ...configSource };
  const stage = record.stage.trim() || config.stage.trim();
  config.stage = config.stage.trim() || stage;
  config.name =
    config.name.trim() ||
    record.name.trim() ||
    record.stage_name.trim() ||
    config.stage;
  if (config.stage_order.length === 0 && config.stage) {
    config.stage_order = [config.stage];
  }
  config.stage_order = config.stage_order.map((item) => item.trim()).filter(Boolean);

  const status = record.status;
  const isExempt = status === "exempt" || record.source.trim() === "exempt";
  const source = record.source.trim() || (isExempt ? "exempt" : "votes");

  const rawVotes =
    record.votes.length > 0 ? record.votes : record.roles.flatMap((role) => role.votes);
  const votes = rawVotes.map(normalizeGateVote);

  let roles: GateRoleState[];
  if (record.roster.length > 0) {
    roles = record.roster
      .map((rosterRole) => ({
        role: rosterRole.role.trim(),
        users: rosterRole.users,
        candidates: [] as string[],
        source: rosterRole.source.trim(),
        mode: rosterRole.mode.trim() || config.countersign_mode,
        policy_rev: rosterRole.policy_rev,
        exempt: false,
        blocked_reason: null as string | null,
        votes: votes.filter((vote) => voteRoles(vote).includes(rosterRole.role.trim())),
      }))
      .filter((role) => role.role.length > 0);
  } else {
    roles = record.roles
      .map((role) => ({
        ...role,
        role: role.role.trim(),
        mode: role.mode.trim() || config.countersign_mode,
        source: role.source.trim() || source,
        exempt: role.exempt || isExempt,
        blocked_reason: role.blocked_reason ?? null,
        votes:
          role.votes.length > 0
            ? role.votes.map(normalizeGateVote)
            : votes.filter((vote) => voteRoles(vote).includes(role.role.trim())),
      }))
      .filter((role) => role.role.length > 0);
    if (roles.length === 0 && !isExempt && config.roles.length > 0) {
      roles = config.roles
        .map((role) => role.trim())
        .filter(Boolean)
        .map((role) => ({
          role,
          users: [] as string[],
          candidates: [] as string[],
          source: "none",
          mode: config.countersign_mode,
          policy_rev: 0,
          exempt: false,
          blocked_reason: "ROLE_UNMAPPED" as string | null,
          votes: [] as GateVote[],
        }));
    }
  }

  let submittedBy = record.submitted_by ?? null;
  if (submittedBy) {
    const kind =
      record.submitted_by_kind === "agent" || record.submitted_by_kind === "user"
        ? record.submitted_by_kind
        : submittedBy.kind;
    submittedBy = {
      ...submittedBy,
      kind,
      id: submittedBy.id.trim(),
    };
  } else if (record.created_by.trim()) {
    submittedBy = {
      kind: record.submitted_by_kind === "agent" ? "agent" : "user",
      id: record.created_by.trim(),
      name: "",
    };
  }
  const submittedByKind: GateActorKind =
    submittedBy?.kind ?? (record.submitted_by_kind === "agent" ? "agent" : "user");
  const submittedByUser =
    (record.submitted_by_user ?? "").trim() ||
    (submittedByKind === "user" ? (submittedBy?.id ?? "") : "");

  const actualExecutor = (record.actual_executor_user_id ?? "").trim();

  const submissions =
    record.submissions.length > 0
      ? record.submissions.map((submission) => ({
          ...submission,
          round: submission.round > 0 ? submission.round : record.round,
        }))
      : submittedBy
        ? [
            {
              id: `${record.id || "gate"}-r${record.round}`,
              round: record.round,
              submitted_by: submittedBy,
              submitted_at: record.created_at || (record.submitted_at ?? ""),
              proof: record.proof ?? undefined,
              proofs: record.proof && record.proof.ref.trim() ? [record.proof] : [],
            },
          ]
        : [];

  const submissionEvidence = submissions.flatMap((submission) => {
    const proofs = [...submission.proofs];
    if (submission.proof && submission.proof.ref.trim()) proofs.push(submission.proof);
    return proofs;
  });
  const voteEvidence = votes.flatMap((vote) =>
    vote.proof && vote.proof.ref.trim() ? [vote.proof] : [],
  );
  const gateProof = record.proof && record.proof.ref.trim() ? [record.proof] : [];
  const evidence = [...gateProof, ...record.evidence, ...submissionEvidence, ...voteEvidence].filter(
    (proof, index, all) =>
      proof.ref.trim() !== "" &&
      all.findIndex((item) => item.type === proof.type && item.ref === proof.ref) === index,
  );

  const reason = (record.outcome_reason || record.reason || record.opinion).trim();
  const basis = (record.basis || record.allow_basis).trim();
  const nextStage = (record.next_executable_stage || record.next_stage).trim();
  const stageName =
    record.stage_name.trim() ||
    record.name.trim() ||
    config.name ||
    stage;

  return {
    ...record,
    stage,
    name: record.name.trim() || stageName,
    stage_name: stageName,
    status,
    result: status,
    config,
    snapshot: config,
    roster:
      record.roster.length > 0
        ? record.roster
        : isExempt
          ? []
          : roles.map((role) => ({
              role: role.role,
              users: role.users,
              source: role.source,
              mode: role.mode,
              policy_rev: role.policy_rev,
            })),
    checkers:
      record.checkers.length > 0
        ? record.checkers
        : roles.flatMap((role) => gateRoleUsers(role)),
    votes,
    roles,
    submissions,
    submitted_by: submittedBy,
    submitted_by_kind: submittedByKind,
    submitted_by_user: submittedByUser || null,
    actual_executor_user_id: actualExecutor || null,
    decided_by: record.decided_by?.trim() || null,
    decided_at: record.decided_at?.trim() || null,
    previous_gate_id: record.previous_gate_id?.trim() || null,
    outcome_reason: reason,
    reason,
    basis,
    allow_basis: basis,
    next_executable_stage: nextStage,
    next_stage: nextStage,
    source,
    exempt: isExempt,
    separation_of_duties: config.separation_of_duties,
    evidence,
  };
}

export function makeGateSubject(
  kind: GateSubjectKind,
  id: string,
): GateSubject {
  return { kind, id: id.trim() };
}

export function gateProofOf(
  type: GateProofType,
  ref: string,
  note?: string,
): GateProof {
  return { type, ref: ref.trim(), note: (note ?? "").trim() };
}

export function isBlankProof(proof: GateProof | null | undefined): boolean {
  return !proof || !proof.ref.trim();
}

export function gateIsExempt(record: GateRecord): boolean {
  return (
    record.status === "exempt" ||
    record.result === "exempt" ||
    record.source === "exempt" ||
    record.exempt
  );
}

export function gateIsAgentSubmitted(record: GateRecord): boolean {
  return (
    record.submitted_by_kind === "agent" || record.submitted_by?.kind === "agent"
  );
}

export function gateIsPending(record: GateRecord): boolean {
  return (
    record.status === "pending" ||
    record.status === "partially_passed" ||
    record.result === "pending" ||
    record.result === "partially_passed"
  );
}

export function gateIsPaused(record: GateRecord): boolean {
  return record.status === "paused" || record.result === "paused";
}

export function gateIsSequential(record: GateRecord): boolean {
  return record.config.countersign_mode === "sequential";
}

export function gateCanReopen(record: GateRecord): boolean {
  return gateIsPaused(record) && record.allowed_actions.includes("reopen");
}

export function gateActualExecutor(record: GateRecord): string {
  return (record.actual_executor_user_id ?? "").trim();
}

export function gateRoleUsers(role: GateRoleState): string[] {
  const users = role.users.length > 0 ? role.users : role.candidates;
  return [...new Set(users.map((user) => user.trim()).filter(Boolean))];
}

export function gateRoleBlockedReason(
  record: GateRecord,
  role: GateRoleState,
): string | null {
  if (gateRoleIsExempt(record, role)) return null;
  const reported = role.blocked_reason?.trim();
  if (reported) return reported;
  if (gateRoleUsers(role).length === 0) return "ROLE_UNMAPPED";
  return null;
}

export function gateRoleIsExempt(record: GateRecord, role: GateRoleState): boolean {
  return role.exempt || gateIsExempt(record);
}

function currentRoundVotes(record: GateRecord, role: GateRoleState): GateVote[] {
  return role.votes.filter((vote) => vote.round === record.round);
}

function gateAllVotes(record: GateRecord): GateVote[] {
  if (record.votes.length > 0) return record.votes;
  return record.roles.flatMap((role) => role.votes);
}

function currentRoundAllVotes(record: GateRecord): GateVote[] {
  return gateAllVotes(record).filter((vote) => vote.round === record.round);
}

export function gateRolePassed(record: GateRecord, role: GateRoleState): boolean {
  if (gateRoleIsExempt(record, role)) return true;
  if (record.status === "passed" || record.status === "exempt") return true;
  const mode = role.mode || record.config.countersign_mode;
  const users = gateRoleUsers(role);
  const passVotes = currentRoundVotes(record, role).filter((vote) => vote.result === "pass");
  if (mode === "any") {
    if (users.length === 0) return passVotes.length > 0;
    return passVotes.some((vote) => users.includes(vote.actor_id));
  }
  if (users.length === 0) return false;
  if (mode === "sequential") {
    for (const user of users) {
      if (!passVotes.some((vote) => vote.actor_id === user)) return false;
    }
    return true;
  }
  return users.every((user) => passVotes.some((vote) => vote.actor_id === user));
}

export type GateRoleStatus = "exempt" | "blocked" | "passed" | "pending";

export function gateRoleStatus(record: GateRecord, role: GateRoleState): GateRoleStatus {
  if (gateRoleIsExempt(record, role)) return "exempt";
  if (gateRoleBlockedReason(record, role)) return "blocked";
  if (gateRolePassed(record, role)) return "passed";
  return "pending";
}

export function gatePassedCount(record: GateRecord): { passed: number; total: number } {
  const passed = record.roles.filter((role) => {
    const status = gateRoleStatus(record, role);
    return status === "passed" || status === "exempt";
  }).length;
  return { passed, total: record.roles.length };
}

export function gateBlockedRoles(
  record: GateRecord,
): Array<{ role: string; reason: string }> {
  return record.roles.flatMap((role) => {
    const reason = gateRoleBlockedReason(record, role);
    return reason ? [{ role: role.role, reason }] : [];
  });
}

export function gateMissingEvidence(record: GateRecord): boolean {
  if (!record.config.evidence_required) return false;
  if (record.proof && record.proof.ref.trim() !== "") return false;
  return !record.evidence.some((proof) => proof.ref.trim() !== "");
}

export function gateSamePersonRestriction(record: GateRecord): boolean {
  const executor = gateActualExecutor(record);
  if (!executor) return false;
  if (!record.config.separation_of_duties) return false;
  return record.roles.some((role) => gateRoleUsers(role).includes(executor));
}

export function gateSelfCheckAllowed(record: GateRecord): boolean {
  const executor = gateActualExecutor(record);
  if (!executor) return false;
  if (record.config.separation_of_duties) return false;
  return record.roles.some((role) => gateRoleUsers(role).includes(executor));
}

export function gateVoteIsSodOverride(
  record: GateRecord,
  actorId: string | null | undefined,
): boolean {
  const actor = (actorId ?? "").trim();
  const executor = gateActualExecutor(record);
  return (
    !!actor &&
    !!executor &&
    actor === executor &&
    !record.config.separation_of_duties
  );
}

export type GateVoteBlockReason =
  | "finalized"
  | "exempt"
  | "paused"
  | "agent"
  | "not_resolver"
  | "role_blocked"
  | "already_voted"
  | "sequential"
  | "sod";

export interface GateVoteEligibility {
  allowed: boolean;
  reason?: GateVoteBlockReason;
  role?: string;
}

export interface GateVoteActor {
  id: string;
  kind: GateActorKind;
}

export function gateVoteEligibility(
  recordInput: GateRecord,
  actor: GateVoteActor,
): GateVoteEligibility {
  if (gateIsExempt(recordInput)) return { allowed: false, reason: "exempt" };
  if (gateIsPaused(recordInput)) return { allowed: false, reason: "paused" };
  if (!gateIsPending(recordInput)) return { allowed: false, reason: "finalized" };
  if (actor.kind !== "user") return { allowed: false, reason: "agent" };
  if (
    recordInput.allowed_actions.length > 0 &&
    !recordInput.allowed_actions.includes("vote")
  ) {
    return { allowed: false, reason: "not_resolver" };
  }
  const blocked = gateBlockedRoles(recordInput);
  if (blocked.length > 0) {
    return { allowed: false, reason: "role_blocked", role: blocked[0]!.role };
  }
  const actorId = actor.id.trim();
  const rosterRoles = recordInput.roles.filter((item) =>
    gateRoleUsers(item).includes(actorId),
  );
  if (rosterRoles.length === 0) return { allowed: false, reason: "not_resolver" };
  const roleLabel = rosterRoles.map((item) => item.role).join(",");
  const currentVotes = currentRoundAllVotes(recordInput);
  const voted = currentVotes.some((vote) => vote.actor_id === actorId);
  if (voted) return { allowed: false, reason: "already_voted", role: roleLabel };
  if (recordInput.config.countersign_mode === "sequential") {
    for (const role of rosterRoles) {
      const users = gateRoleUsers(role);
      const next = users.find(
        (user) => !currentVotes.some((vote) => vote.actor_id === user),
      );
      if (next !== actorId) {
        return { allowed: false, reason: "sequential", role: roleLabel };
      }
    }
  }
  if (gateSamePersonRestriction(recordInput) && gateActualExecutor(recordInput) === actorId) {
    return { allowed: false, reason: "sod", role: roleLabel };
  }
  return { allowed: true, role: roleLabel };
}

export function gateSnapshotOf(record: GateRecord): TemplateGate {
  return record.config;
}

export function parseCollabGateList(raw: unknown): CollabGateList {
  const parsed = CollabGateListSchema.parse(raw);
  return {
    ...parsed,
    items: parsed.items.map(normalizeGateRecord),
  };
}
