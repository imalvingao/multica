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
 * Endpoint surface, enums, permissions and human-only rules follow T-00b
 * `docs/collab-v1-contract.md` (§5, §6.1, §8, §9): `GET /gates`,
 * `POST /gates`, `GET /gates/{id}`, `POST /gates/{id}/vote`. Record field
 * inventory follows REQ-MUL-002 §6.2 (Stage Check record) and §7.2. Parsing is
 * lenient on reads so an older/newer server degrades gracefully; writes
 * serialize only documented request fields.
 */

export const GATE_VOTE_RESULTS = ["pass", "return", "reject"] as const;
export type GateVoteResult = (typeof GATE_VOTE_RESULTS)[number];
const GateVoteResultSchema = z.enum(GATE_VOTE_RESULTS).catch("pass");

export const GATE_RECORD_RESULTS = [
  "pending",
  "passed",
  "returned",
  "rejected",
  "exempt",
] as const;
export type GateRecordResult = (typeof GATE_RECORD_RESULTS)[number];
const GateRecordResultSchema = z.enum(GATE_RECORD_RESULTS).catch("pending");

export const GATE_SUBJECT_KINDS = ["requirement", "epic", "story"] as const;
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

export const GATE_LIST_VIEWS = ["pending", "all"] as const;
export type GateListView = (typeof GATE_LIST_VIEWS)[number];

export const GATE_RETURN_TARGET_OPTIONS = ["current", "previous"] as const;
export type GateReturnTargetOption = (typeof GATE_RETURN_TARGET_OPTIONS)[number];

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

export const GateVoteSchema = z
  .object({
    actor_id: stringWithDefault(""),
    actor_kind: GateActorKindSchema,
    actor_name: stringWithDefault(""),
    role: stringWithDefault(""),
    result: GateVoteResultSchema,
    reason: stringWithDefault(""),
    return_to: stringWithDefault(""),
    proof: z
      .preprocess(
        (value) =>
          value && typeof value === "object" && !Array.isArray(value) ? value : null,
        GateProofSchema.nullable(),
      )
      .optional(),
    round: numberWithDefault(1),
    voted_at: stringWithDefault(""),
  })
  .loose();
export type GateVote = z.infer<typeof GateVoteSchema>;

export const GateRoleStateSchema = z
  .object({
    role: stringWithDefault(""),
    users: stringList,
    candidates: stringList,
    source: stringWithDefault(""),
    mode: stringWithDefault(""),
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
    proof: z
      .preprocess(
        (value) =>
          value && typeof value === "object" && !Array.isArray(value) ? value : null,
        GateProofSchema.nullable(),
      )
      .optional(),
    proofs: listOf(GateProofSchema),
  })
  .loose();
export type GateSubmission = z.infer<typeof GateSubmissionSchema>;

export const GateRecordSchema = z
  .object({
    id: stringWithDefault(""),
    scope: CollabScopeSchema,
    subject: z.preprocess(
      (value) =>
        value && typeof value === "object" && !Array.isArray(value)
          ? value
          : { kind: "requirement", id: "" },
      GateSubjectSchema,
    ),
    subject_title: stringWithDefault(""),
    stage: stringWithDefault(""),
    stage_name: stringWithDefault(""),
    requirement_id: nullableString.optional(),
    template_id: stringWithDefault(""),
    template_version: numberWithDefault(0),
    template_rev: numberWithDefault(0),
    snapshot: z.preprocess(
      (value) =>
        value && typeof value === "object" && !Array.isArray(value) ? value : {},
      TemplateGateSchema,
    ),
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
    allow_basis: stringWithDefault(""),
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
    submitted_by: z
      .preprocess(
        (value) => actorFromUnknown(value),
        GateActorSchema.nullable(),
      )
      .optional(),
    submitted_at: nullableString,
    decided_by: nullableString,
    decided_at: nullableString,
    reason: stringWithDefault(""),
    opinion: stringWithDefault(""),
    return_to: stringWithDefault(""),
    next_stage: stringWithDefault(""),
    separation_of_duties: boolWithDefault(true),
    evidence: z.preprocess(
      (value) => evidenceFromUnknown(value),
      z.array(GateProofSchema).default([]),
    ),
    rev: numberWithDefault(0),
    allowed_actions: stringList,
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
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
  status?: GateRecordResult;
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
}

export interface CollabGateVoteInput {
  result: GateVoteResult;
  reason?: string;
  returnTo?: GateReturnTargetOption | null;
  proof?: GateProof | null;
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
  if (shaped.snapshot === undefined) {
    shaped.snapshot =
      source.snapshot ?? source.gate ?? source.gate_config ?? source.config ?? undefined;
  }
  if (shaped.result === undefined) {
    shaped.result = source.result ?? source.conclusion ?? source.status ?? source.outcome;
  }
  if (shaped.round === undefined) {
    shaped.round = source.round ?? source.current_round;
  }
  if (shaped.submitted_by === undefined) {
    shaped.submitted_by = source.submitted_by ?? source.submitter ?? null;
  }
  if (shaped.submitted_at === undefined) {
    shaped.submitted_at = source.submitted_at ?? source.submitter_at ?? null;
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
  if (shaped.evidence === undefined) {
    shaped.evidence = source.evidence ?? source.proofs ?? source.proof ?? [];
  }
  if (shaped.separation_of_duties === undefined && source.snapshot) {
    const snapshotMode = rawField(source.snapshot, ["separation_of_duties"]);
    if (typeof snapshotMode === "boolean") shaped.separation_of_duties = snapshotMode;
  }
  return GateRecordSchema.parse(shaped);
}

/**
 * Fill derived fields on a parsed record: snapshot defaults, role states from
 * the snapshot or raw role list, flattened evidence and submitter fallback.
 */
export function normalizeGateRecord(record: GateRecord): GateRecord {
  const snapshot: TemplateGate = { ...record.snapshot };
  const snapshotStage = snapshot.stage.trim();
  if (!snapshotStage) snapshot.stage = record.stage.trim();
  if (!snapshot.name.trim()) {
    snapshot.name = record.stage_name.trim() || snapshot.stage || record.stage.trim();
  }
  const configRoles = snapshot.roles.map((role) => role.trim()).filter(Boolean);
  let roles: GateRoleState[] = (
    record.roles as unknown as GateRoleState[]
  )
    .map((role) => ({ ...role, role: role.role.trim() }))
    .filter((role) => role.role.length > 0);
  if (configRoles.length === 0 && roles.length > 0) {
    snapshot.roles = [...new Set(roles.map((role) => role.role))];
  }
  if (roles.length === 0) {
    const stageExempt =
      record.result === "exempt" || record.source === "exempt" || !snapshot.enabled;
    roles = snapshot.roles
      .map((role) => role.trim())
      .filter(Boolean)
      .map((role) => ({
        role,
        users: [] as string[],
        candidates: [] as string[],
        source: stageExempt ? "exempt" : record.source,
        mode: snapshot.countersign_mode,
        exempt: stageExempt,
        blocked_reason: null as string | null,
        votes: [] as GateVote[],
      }));
  }
  roles = roles.map((role) => ({
    ...role,
    exempt: role.exempt || record.result === "exempt",
    mode: role.mode || snapshot.countersign_mode,
    source: role.source || record.source,
    blocked_reason: role.blocked_reason ?? null,
  }));

  const submissions = record.submissions.map((submission) => ({
    ...submission,
    round: submission.round > 0 ? submission.round : record.round,
  }));

  const submissionEvidence = submissions.flatMap((submission) => {
    const proofs = [...submission.proofs];
    if (submission.proof && submission.proof.ref.trim()) proofs.push(submission.proof);
    return proofs;
  });
  const voteEvidence = roles.flatMap((role) =>
    role.votes.flatMap((vote) => (vote.proof && vote.proof.ref.trim() ? [vote.proof] : [])),
  );
  const evidence = [...record.evidence, ...submissionEvidence, ...voteEvidence].filter(
    (proof, index, all) =>
      all.findIndex((item) => item.type === proof.type && item.ref === proof.ref) === index,
  );

  const lastSubmission = [...submissions]
    .reverse()
    .find((submission) => submission.submitted_by)?.submitted_by;
  const submittedBy = record.submitted_by ?? lastSubmission ?? null;

  return {
    ...record,
    stage_name: record.stage_name.trim() || snapshot.name || snapshot.stage || record.stage,
    snapshot,
    roles,
    submissions,
    submitted_by: submittedBy,
    reason: record.reason.trim() || record.opinion.trim(),
    evidence,
    source: record.source || (record.result === "exempt" ? "exempt" : ""),
    allow_basis:
      record.allow_basis || (record.result === "exempt" ? "exempt" : ""),
  };
}

export function makeGateSubject(
  kind: GateSubjectKind,
  id: string,
): GateSubject {
  return { kind, id };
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
    record.result === "exempt" ||
    record.source === "exempt" ||
    (record.allow_basis !== "" && record.allow_basis === "exempt")
  );
}

export function gateIsAgentSubmitted(record: GateRecord): boolean {
  return record.submitted_by?.kind === "agent";
}

export function gateIsPending(record: GateRecord): boolean {
  return record.result === "pending";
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
  if (reported && reported !== "ROLE_UNMAPPED") return reported;
  if (gateRoleUsers(role).length === 0) return "ROLE_UNMAPPED";
  return null;
}

export function gateRoleIsExempt(record: GateRecord, role: GateRoleState): boolean {
  return role.exempt || gateIsExempt(record) || !record.snapshot.enabled;
}

function currentRoundVotes(record: GateRecord, role: GateRoleState): GateVote[] {
  return role.votes.filter((vote) => vote.round === record.round);
}

export function gateRolePassed(record: GateRecord, role: GateRoleState): boolean {
  if (gateRoleIsExempt(record, role)) return true;
  if (record.result === "passed") return true;
  const mode = role.mode || record.snapshot.countersign_mode;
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
  if (!record.snapshot.evidence_required) return false;
  return !record.evidence.some((proof) => proof.ref.trim() !== "");
}

export function gateSamePersonRestriction(record: GateRecord): boolean {
  const submitter = record.submitted_by;
  if (!submitter || submitter.kind !== "user" || !submitter.id) return false;
  if (!record.snapshot.separation_of_duties) return false;
  return record.roles.some((role) => gateRoleUsers(role).includes(submitter.id));
}

export function gateSelfCheckAllowed(record: GateRecord): boolean {
  const submitter = record.submitted_by;
  if (!submitter || submitter.kind !== "user" || !submitter.id) return false;
  if (record.snapshot.separation_of_duties) return false;
  return record.roles.some((role) => gateRoleUsers(role).includes(submitter.id));
}

export type GateVoteBlockReason =
  | "finalized"
  | "exempt"
  | "agent"
  | "not_resolver"
  | "role_blocked"
  | "already_voted"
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
  if (recordInput.result !== "pending") return { allowed: false, reason: "finalized" };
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
  const role = recordInput.roles.find(
    (item) =>
      !gateRolePassed(recordInput, item) &&
      gateRoleUsers(item).includes(actor.id),
  );
  if (!role) return { allowed: false, reason: "not_resolver" };
  const voted = currentRoundVotes(recordInput, role).some(
    (vote) => vote.actor_id === actor.id,
  );
  if (voted) return { allowed: false, reason: "already_voted", role: role.role };
  if (
    recordInput.snapshot.separation_of_duties &&
    recordInput.submitted_by?.kind === "user" &&
    recordInput.submitted_by.id === actor.id
  ) {
    return { allowed: false, reason: "sod", role: role.role };
  }
  return { allowed: true, role: role.role };
}

export function gateSnapshotOf(record: GateRecord): TemplateGate {
  return record.snapshot;
}

export function parseCollabGateList(raw: unknown): CollabGateList {
  return CollabGateListSchema.parse(raw);
}
