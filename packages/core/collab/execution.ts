import { isUuid } from "./scope";
import {
  BRANCH_NAME_MAX,
  COLLAB_PROOF_TYPES,
  MERGE_BACK_STATUSES,
  type CollabProof,
  type ExecutionReleaseItem,
  type MergeBack,
  type MergeBackFieldErrors,
  type MergeBackStatus,
  type ReleaseContentRef,
  type Release,
  type ReleaseMergeInput,
  type ReleaseMergeResult,
} from "./types";

/**
 * Execution projection and merge-back helpers shared by views and the
 * contract simulation. Mirrors the server rules in
 * `server/internal/collabv1/execution_local.go` while keeping the UI honest:
 * `required_merge_satisfied` from the merge endpoint is only a status-level
 * hint (contract review S-2), so completeness is computed locally from the
 * full evidence tuple.
 */

export const MERGE_BACK_COMMIT_RE = /^[0-9a-fA-F]{7,64}$/;
/** Server limit is UTF-8 bytes (`len(proof.ref) <= 2048`), not characters. */
export const MERGE_BACK_PROOF_REF_MAX = 2048;

function utf8ByteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

export function isMergeBackStatus(value: string): value is MergeBackStatus {
  return (MERGE_BACK_STATUSES as readonly string[]).includes(value);
}

export function isCollabProofType(value: string): value is CollabProof["type"] {
  return (COLLAB_PROOF_TYPES as readonly string[]).includes(value);
}

export function isCanonicalUuid(value: string | null | undefined): boolean {
  return isUuid(value);
}

/** True only when status is merged/verified and every evidence field is valid. */
export function mergeBackComplete(
  mergeBack: Pick<MergeBack, "status" | "target" | "commit" | "pr" | "proof">,
  main: string,
): boolean {
  if (mergeBack.status !== "merged" && mergeBack.status !== "verified") return false;
  if (mergeBack.target.trim() !== main.trim()) return false;
  if (!mergeBack.commit || !MERGE_BACK_COMMIT_RE.test(mergeBack.commit.trim())) return false;
  if (!isCanonicalUuid(mergeBack.pr)) return false;
  const proof = mergeBack.proof;
  if (!proof) return false;
  if (!isCollabProofType(proof.type)) return false;
  const ref = proof.ref.trim();
  if (!ref || utf8ByteLength(ref) > MERGE_BACK_PROOF_REF_MAX) return false;
  return true;
}

export type ReleaseMergeGateReason =
  | "not_required"
  | "complete"
  | "merge_required"
  | "merge_back_mismatch"
  | "projection_stale"
  | "projection_mismatch"
  | "projection_unavailable";

export interface ReleaseMergeGate {
  /** Whether the close action may proceed from the client's perspective. */
  canClose: boolean;
  reason: ReleaseMergeGateReason;
  /** Local completeness computed from evidence (S-2). */
  mergeBackComplete: boolean;
}

function projectionMatchesRelease(
  release: Pick<Release, "must_merge" | "main" | "source_version">,
  projection: Pick<ExecutionReleaseItem, "master">,
): boolean {
  return (
    projection.master.must_merge === release.must_merge &&
    projection.master.main.trim() === release.main.trim() &&
    projection.master.source_version === release.source_version
  );
}

/**
 * Evaluates the close gate using the current release detail as the authority
 * for `must_merge` / `main` (review R-2) and the execution projection for
 * freshness and merge-back evidence.
 *
 * - Optional releases (`must_merge=false`) are never blocked client-side:
 *   stale or missing projections remain visible as notices/alerts, but the
 *   server only gates required merge-back closes (S-5).
 * - Required releases block when the projection is missing, stale, or does not
 *   match the release detail version (must_merge/main/source_version);
 *   otherwise the full evidence tuple decides completeness (S-2).
 */
export function evaluateReleaseMergeGate(
  release: Pick<Release, "must_merge" | "main" | "source_version">,
  projection: Pick<ExecutionReleaseItem, "master" | "stale" | "local"> | undefined,
): ReleaseMergeGate {
  if (!release.must_merge) {
    // S-5: must_merge=false keeps merge-back informational ("not applicable").
    const complete = projection ? mergeBackComplete(projection.local.merge_back, release.main) : false;
    return { canClose: true, reason: "not_required", mergeBackComplete: complete };
  }
  if (!projection) {
    return { canClose: false, reason: "projection_unavailable", mergeBackComplete: false };
  }
  if (projection.stale) {
    return { canClose: false, reason: "projection_stale", mergeBackComplete: false };
  }
  if (!projectionMatchesRelease(release, projection)) {
    return { canClose: false, reason: "projection_mismatch", mergeBackComplete: false };
  }
  const mb = projection.local.merge_back;
  const complete = mergeBackComplete(mb, release.main);
  if (complete) {
    return { canClose: true, reason: "complete", mergeBackComplete: true };
  }
  if (mb.status === "merged" || mb.status === "verified") {
    return { canClose: false, reason: "merge_back_mismatch", mergeBackComplete: false };
  }
  return { canClose: false, reason: "merge_required", mergeBackComplete: false };
}

export interface MergeBackFormValues {
  source: string;
  target: string;
  status: string;
  commit: string;
  pr: string;
  proofType: string;
  proofRef: string;
  proofNote: string;
}

export function mergeBackFormValues(
  mergeBack: Pick<MergeBack, "source" | "target" | "status" | "commit" | "pr" | "proof">,
  master: Pick<ExecutionReleaseItem["master"], "main">,
): MergeBackFormValues {
  return {
    source: mergeBack.source || "",
    target: mergeBack.target || master.main || "",
    status: mergeBack.status || "pending",
    commit: mergeBack.commit ?? "",
    pr: mergeBack.pr ?? "",
    proofType: mergeBack.proof?.type ?? "commit",
    proofRef: mergeBack.proof?.ref ?? "",
    proofNote: mergeBack.proof?.note ?? "",
  };
}

export interface MergeBackValidationResult {
  errors: MergeBackFieldErrors;
  /** Present when there are no field errors. */
  input?: ReleaseMergeInput;
}

function branchLength(value: string): number {
  return Array.from(value).length;
}

/**
 * Validates the merge-back form mirroring the server rules. Empty optional
 * fields become omitted; merged/verified require commit, pr and proof.
 */
export function validateMergeBackForm(values: MergeBackFormValues): MergeBackValidationResult {
  const errors: MergeBackFieldErrors = {};
  const source = values.source.trim();
  const target = values.target.trim();
  if (!source) errors.source = "required";
  else if (branchLength(source) > BRANCH_NAME_MAX) errors.source = "too_long";
  if (!target) errors.target = "required";
  else if (branchLength(target) > BRANCH_NAME_MAX) errors.target = "too_long";

  const status = values.status.trim().toLowerCase();
  if (!isMergeBackStatus(status)) errors.status = "invalid_status";

  const evidenceRequired = status === "merged" || status === "verified";

  const commitRaw = values.commit.trim();
  if (commitRaw) {
    if (!MERGE_BACK_COMMIT_RE.test(commitRaw)) errors.commit = "invalid_commit";
  } else if (evidenceRequired) {
    errors.commit = "required";
  }

  const prRaw = values.pr.trim();
  if (prRaw) {
    if (!isCanonicalUuid(prRaw)) errors.pr = "invalid_uuid";
  } else if (evidenceRequired) {
    errors.pr = "required";
  }

  const proofTypeRaw = values.proofType.trim();
  const proofRefRaw = values.proofRef.trim();
  const proofNoteRaw = values.proofNote.trim();
  const hasProofInput = Boolean(proofRefRaw || proofNoteRaw);
  if (evidenceRequired && (!proofTypeRaw || !proofRefRaw)) {
    if (!proofTypeRaw) errors.proof_type = "required";
    if (!proofRefRaw) errors.proof_ref = "required";
  }
  if (hasProofInput) {
    if (!proofTypeRaw) errors.proof_type = "required";
    else if (!isCollabProofType(proofTypeRaw)) errors.proof_type = "invalid_type";
    if (proofRefRaw) {
      if (utf8ByteLength(proofRefRaw) > MERGE_BACK_PROOF_REF_MAX) errors.proof_ref = "too_long";
    } else if (!errors.proof_ref) {
      errors.proof_ref = "required";
    }
  }

  if (Object.keys(errors).length > 0) return { errors };

  const input: ReleaseMergeInput = {
    source,
    target,
    status: status as MergeBackStatus,
  };
  if (commitRaw) input.commit = commitRaw;
  if (prRaw) input.pr = prRaw;
  if (proofTypeRaw && proofRefRaw) {
    input.proof = {
      type: proofTypeRaw as CollabProof["type"],
      ref: proofRefRaw,
      note: proofNoteRaw || null,
    };
  }
  return { errors: {}, input };
}

/** Releases whose master content references the given iteration. */
export function releasesForIteration(
  iterationId: string,
  releases: ExecutionReleaseItem[],
): ExecutionReleaseItem[] {
  return releases.filter((item) =>
    item.master.content.some((ref) => ref.kind === "iteration" && ref.id === iterationId),
  );
}

/** Direct child releases of the given parent release id. */
export function childReleases(
  parentId: string,
  releases: ExecutionReleaseItem[],
): ExecutionReleaseItem[] {
  return releases.filter((item) => item.master.parent === parentId);
}

export function findRuntimeItem<T extends { id: string }>(
  items: T[] | undefined,
  id: string,
): T | undefined {
  return items?.find((item) => item.id === id);
}

export function formatContentRefLabel(ref: ReleaseContentRef): string {
  return `${ref.kind}:${ref.id}`;
}

/**
 * Checks the merge-result hint against the locally computed gate. Used by
 * tests and the UI to make the S-2 distinction explicit.
 */
export function mergeResultConsistent(
  result: Pick<ReleaseMergeResult, "merge_back" | "required_merge_satisfied">,
  main: string,
): boolean {
  const computed = mergeBackComplete(result.merge_back, main);
  return computed === result.required_merge_satisfied;
}
