// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import { ApiClient, setApiInstance } from "../../api";
import { ApiError, errorCode } from "../../api/errors";
import { collabApi, collabExecutionApi } from "./api";
import {
  childReleases,
  evaluateReleaseMergeGate,
  findRuntimeItem,
  mergeBackComplete,
  mergeBackFormValues,
  mergeResultConsistent,
  releasesForIteration,
  validateMergeBackForm,
  type MergeBackFormValues,
} from "./execution";
import {
  MOCK_COLLAB_IDS as IDS,
  createCollabMockServer,
  createSeedIterations,
  createSeedReleases,
} from "./mock";
import { executionIterationListOptions, executionReleaseListOptions } from "./queries";
import {
  ExecutionIterationItemSchema,
  ExecutionReleaseListSchema,
  normalizeExecutionReleaseList,
  normalizeIterationExecutionItem,
} from "./schema";
import type { ExecutionReleaseItem, MergeBack } from "./types";

const SCOPE = {
  kind: "workspace" as const,
  tenant_id: IDS.tenant,
  workspace_id: IDS.workspace,
};

const PR_UUID = "99999999-9999-4999-8999-999999999912";
const FULL_EVIDENCE = {
  source: "release/1.0.0",
  target: "main",
  status: "merged" as const,
  commit: "abcdef1",
  pr: PR_UUID,
  proof: { type: "commit" as const, ref: "abcdef1", note: "merged via release branch" },
};

function install(server: ReturnType<typeof createCollabMockServer>) {
  setApiInstance(server.client as unknown as ApiClient);
  return server;
}

async function expectApiError(promise: Promise<unknown>, code: string, status: number) {
  try {
    await promise;
    throw new Error("expected ApiError");
  } catch (err) {
    expect(err).toBeInstanceOf(ApiError);
    expect(errorCode(err)).toBe(code);
    expect((err as ApiError).status).toBe(status);
    return err as ApiError;
  }
}

function form(overrides: Partial<MergeBackFormValues> = {}): MergeBackFormValues {
  return {
    source: "release/1.0.0",
    target: "main",
    status: "pending",
    commit: "",
    pr: "",
    proofType: "commit",
    proofRef: "",
    proofNote: "",
    ...overrides,
  };
}

afterEach(() => {
  setApiInstance({
    request: () => Promise.reject(new Error("no mock installed")),
  } as unknown as ApiClient);
});

describe("execution projection helpers (S-2 local completeness)", () => {
  it("computes merge-back completeness from the full evidence tuple", () => {
    const base: MergeBack = {
      status: "pending",
      source: "release/1.0.0",
      target: "main",
      commit: null,
      pr: null,
      proof: null,
      updated_at: null,
    };
    expect(mergeBackComplete(base, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE }, "main")).toBe(true);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, status: "verified" }, " main ")).toBe(true);
    // Status-level "merged" without evidence is not complete.
    expect(mergeBackComplete({ ...base, status: "merged" }, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, commit: "abc" }, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, commit: "zzzzzz1" }, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, pr: "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA" }, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, proof: null }, "main")).toBe(false);
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, proof: { type: "link", ref: " ", note: null } }, "main")).toBe(false);
    // Proof ref limit is UTF-8 bytes (2048), matching the server.
    expect(
      mergeBackComplete(
        { ...base, ...FULL_EVIDENCE, proof: { type: "test", ref: "é".repeat(1024), note: null } },
        "main",
      ),
    ).toBe(true);
    expect(
      mergeBackComplete(
        { ...base, ...FULL_EVIDENCE, proof: { type: "test", ref: "é".repeat(1025), note: null } },
        "main",
      ),
    ).toBe(false);
    // Target must match the release main branch.
    expect(mergeBackComplete({ ...base, ...FULL_EVIDENCE, target: "develop" }, "main")).toBe(false);
  });

  it("derives the close gate for required/optional releases across projection states", () => {
    function projection(overrides: Partial<ExecutionReleaseItem> = {}): ExecutionReleaseItem {
      return {
        id: IDS.release1,
        scope: SCOPE,
        master: {
          number: "1.0.0",
          name: "Release 1.0.0",
          kind: "major",
          parent: null,
          main: "main",
          target: "release/1.0.0",
          must_merge: true,
          content: [],
          state: "published",
          published_at: "2026-12-01T08:00:00Z",
          closed_at: null,
          source_version: 1,
          updated_at: "2026-11-30T08:00:00Z",
        },
        local: {
          story_ids: [],
          progress: { total: 0, done: 0 },
          acceptance_summary: { result: "pending", round: 0, updated_at: "" },
          merge_back: {
            status: "pending",
            source: "release/1.0.0",
            target: "main",
            commit: null,
            pr: null,
            proof: null,
            updated_at: null,
          },
        },
        stale: false,
        stale_reason: null,
        sync_status: "success",
        ...overrides,
      };
    }
    const release = { must_merge: true, main: "main", source_version: 1 };
    const optionalRelease = { ...release, must_merge: false };
    const pending = projection();
    const complete = projection({
      local: { ...pending.local, merge_back: { ...pending.local.merge_back, ...FULL_EVIDENCE, updated_at: "2026-12-02T00:00:00Z" } },
    });
    const invalidEvidence = projection({
      local: { ...pending.local, merge_back: { ...pending.local.merge_back, status: "merged" } },
    });
    const wrongTarget = projection({
      local: { ...pending.local, merge_back: { ...pending.local.merge_back, ...FULL_EVIDENCE, target: "develop", updated_at: "2026-12-02T00:00:00Z" } },
    });
    const stale = projection({ stale: true, stale_reason: "ahead" });
    const mismatchMain = projection({ master: { ...pending.master, main: "develop" } });
    const mismatchMustMerge = projection({ master: { ...pending.master, must_merge: false } });
    const mismatchVersion = projection({ master: { ...pending.master, source_version: 2 } });
    const optional = projection({ master: { ...pending.master, must_merge: false } });

    // Required release (must_merge=true): missing/stale/mismatch blocks.
    expect(evaluateReleaseMergeGate(release, undefined)).toEqual({
      canClose: false,
      reason: "projection_unavailable",
      mergeBackComplete: false,
    });
    expect(evaluateReleaseMergeGate(release, stale)).toEqual({
      canClose: false,
      reason: "projection_stale",
      mergeBackComplete: false,
    });
    for (const mismatch of [mismatchMain, mismatchMustMerge, mismatchVersion]) {
      expect(evaluateReleaseMergeGate(release, mismatch)).toEqual({
        canClose: false,
        reason: "projection_mismatch",
        mergeBackComplete: false,
      });
    }
    expect(evaluateReleaseMergeGate(release, pending)).toEqual({
      canClose: false,
      reason: "merge_required",
      mergeBackComplete: false,
    });
    expect(evaluateReleaseMergeGate(release, invalidEvidence)).toEqual({
      canClose: false,
      reason: "merge_back_mismatch",
      mergeBackComplete: false,
    });
    expect(evaluateReleaseMergeGate(release, wrongTarget)).toEqual({
      canClose: false,
      reason: "merge_back_mismatch",
      mergeBackComplete: false,
    });
    expect(evaluateReleaseMergeGate(release, complete)).toEqual({
      canClose: true,
      reason: "complete",
      mergeBackComplete: true,
    });

    // Optional release (must_merge=false): never blocked client-side; stale
    // and missing projections still leave the alert to the execution card.
    for (const projectionState of [undefined, pending, stale, optional, wrongTarget]) {
      expect(evaluateReleaseMergeGate(optionalRelease, projectionState).canClose).toBe(true);
      expect(evaluateReleaseMergeGate(optionalRelease, projectionState).reason).toBe("not_required");
    }
    expect(evaluateReleaseMergeGate(optionalRelease, optional)).toEqual({
      canClose: true,
      reason: "not_required",
      mergeBackComplete: false,
    });
  });

  it("flags a status-only server hint as inconsistent with incomplete evidence (S-2)", () => {
    const statusOnly: MergeBack = {
      status: "merged",
      source: "release/1.0.0",
      target: "main",
      commit: null,
      pr: null,
      proof: null,
      updated_at: "2026-12-02T00:00:00Z",
    };
    expect(
      mergeResultConsistent({ merge_back: statusOnly, required_merge_satisfied: true }, "main"),
    ).toBe(false);
    expect(
      mergeResultConsistent(
        { merge_back: { ...statusOnly, ...FULL_EVIDENCE, updated_at: "2026-12-02T00:00:00Z" }, required_merge_satisfied: true },
        "main",
      ),
    ).toBe(true);
  });

  it("validates the merge-back form mirroring server rules", () => {
    const pending = validateMergeBackForm(form());
    expect(pending.errors).toEqual({});
    expect(pending.input).toEqual({ source: "release/1.0.0", target: "main", status: "pending" });

    const missing = validateMergeBackForm(form({ status: "merged" }));
    expect(missing.input).toBeUndefined();
    expect(missing.errors).toMatchObject({
      commit: "required",
      pr: "required",
      proof_ref: "required",
    });

    const invalid = validateMergeBackForm(
      form({ status: "verified", commit: "xyz", pr: "not-a-uuid", proofType: "email", proofRef: "x" }),
    );
    expect(invalid.errors).toMatchObject({
      commit: "invalid_commit",
      pr: "invalid_uuid",
      proof_type: "invalid_type",
    });

    const missingBranches = validateMergeBackForm(form({ source: " ", target: "", status: "bogus" }));
    expect(missingBranches.errors).toMatchObject({
      source: "required",
      target: "required",
      status: "invalid_status",
    });
    expect(validateMergeBackForm(form({ source: "a".repeat(256) })).errors.source).toBe("too_long");
    expect(validateMergeBackForm(form({ proofRef: "x".repeat(2048) })).errors).toEqual({});
    expect(validateMergeBackForm(form({ proofRef: "x".repeat(2049) })).errors.proof_ref).toBe("too_long");
    expect(validateMergeBackForm(form({ proofRef: "é".repeat(1024) })).errors).toEqual({});
    expect(validateMergeBackForm(form({ proofRef: "é".repeat(1025) })).errors.proof_ref).toBe("too_long");

    const valid = validateMergeBackForm(
      form({ status: "verified", commit: "ABCDEF1", pr: PR_UUID, proofType: "test", proofRef: "run-42", proofNote: " " }),
    );
    expect(valid.errors).toEqual({});
    expect(valid.input).toEqual({
      source: "release/1.0.0",
      target: "main",
      status: "verified",
      commit: "ABCDEF1",
      pr: PR_UUID,
      proof: { type: "test", ref: "run-42", note: null },
    });
    expect(mergeBackFormValues(FULL_EVIDENCE, { main: "main" })).toEqual({
      source: "release/1.0.0",
      target: "main",
      status: "merged",
      commit: "abcdef1",
      pr: PR_UUID,
      proofType: "commit",
      proofRef: "abcdef1",
      proofNote: "merged via release branch",
    });
  });

  it("selects related releases and child releases from execution projections", () => {
    const items: ExecutionReleaseItem[] = normalizeExecutionReleaseList(
      ExecutionReleaseListSchema.parse({
        items: [
          {
            id: IDS.release1,
            scope: SCOPE,
            master: {
              number: "1.0.0",
              name: "Release 1.0.0",
              kind: "major",
              parent: null,
              main: "main",
              target: "release/1.0.0",
              must_merge: true,
              content: [{ kind: "iteration", id: IDS.iteration1 }],
              state: "published",
              published_at: null,
              closed_at: null,
              source_version: 1,
              updated_at: "2026-12-01T00:00:00Z",
            },
            local: {},
            stale: false,
            stale_reason: null,
            sync_status: "success",
          },
          {
            id: IDS.release2,
            scope: SCOPE,
            master: {
              number: "1.0.1",
              name: "Release 1.0.1",
              kind: "patch",
              parent: IDS.release1,
              main: "main",
              target: "release/1.0.1",
              must_merge: false,
              content: [{ kind: "story", id: IDS.story101 }],
              state: "plan",
              published_at: null,
              closed_at: null,
              source_version: 1,
              updated_at: "2026-12-01T00:00:00Z",
            },
            local: {},
            stale: false,
            stale_reason: null,
            sync_status: "success",
          },
        ],
        next_cursor: null,
        trace_id: "trace",
      }),
    ).items;
    expect(releasesForIteration(IDS.iteration1, items).map((item) => item.id)).toEqual([IDS.release1]);
    expect(childReleases(IDS.release1, items).map((item) => item.id)).toEqual([IDS.release2]);
    expect(findRuntimeItem(items, IDS.release2)?.master.number).toBe("1.0.1");
  });

  it("degrades malformed or unknown execution payload fields leniently", () => {
    const item = normalizeIterationExecutionItem(
      ExecutionIterationItemSchema.parse({
        id: IDS.iteration1,
        scope: SCOPE,
        master: { name: "Sprint", state: "weird", start_at: "not-a-date" },
        local: { story_ids: ["x", 3, ""], progress: { total: "7", done: -2 } },
        stale: true,
        stale_reason: "ahead",
        sync_status: "unknown",
      }),
    );
    expect(item.master.name).toBe("Sprint");
    expect(item.master.state).toBe("plan");
    expect(item.master.start_at).toBe("not-a-date");
    expect(item.local.story_ids).toEqual(["x"]);
    expect(item.local.progress).toEqual({ total: 0, done: 0 });
    expect(item.stale).toBe(true);
    expect(item.sync_status).toBe("pending");

    const page = normalizeExecutionReleaseList(
      ExecutionReleaseListSchema.parse({
        items: [
          {
            id: IDS.release1,
            scope: SCOPE,
            master: { number: "1.0.0", main: "main", state: "not-a-state", must_merge: true },
            local: {
              acceptance_summary: { result: "unknown", round: "2", updated_at: "bad" },
              merge_back: { status: "weird", source: "s", target: "main" },
              progress: { total: 1, done: 10 },
            },
          },
        ],
        next_cursor: null,
      }),
    );
    const rel = page.items[0]!;
    expect(rel.master.state).toBe("plan");
    expect(rel.local.acceptance_summary.result).toBe("pending");
    expect(rel.local.acceptance_summary.round).toBe(0);
    expect(rel.local.acceptance_summary.updated_at).toBe("bad");
    expect(rel.local.merge_back.status).toBe("pending");
    expect(rel.local.progress).toEqual({ total: 1, done: 1 });
    expect(rel.master.content).toEqual([]);
  });
});

describe("execution projection API against the contract mock", () => {
  it("lists execution iterations and releases with scope, state, paging and filters", async () => {
    const server = install(createCollabMockServer());
    const iterations = await collabExecutionApi.listIterations({ scope: SCOPE, include_archived: true });
    expect(iterations.items).toHaveLength(1);
    const iter = iterations.items[0]!;
    expect(iter.id).toBe(IDS.iteration1);
    expect(iter.master).toMatchObject({
      name: "Sprint 1",
      state: "in_progress",
      start_at: "2026-12-01T00:00:00Z",
      end_at: "2026-12-15T00:00:00Z",
    });
    expect(iter.local.story_ids).toEqual([IDS.story101]);
    expect(iter.local.progress).toEqual({ total: 1, done: 0 });
    expect(iter.stale).toBe(false);

    const first = await collabExecutionApi.listReleases({ scope: SCOPE, include_archived: true, limit: 1 });
    expect(first.items.map((item) => item.id)).toEqual([IDS.release1]);
    expect(first.next_cursor).toBeTruthy();
    expect(first.items[0]!.master).toMatchObject({
      number: "1.0.0",
      must_merge: true,
      state: "published",
      content: [{ kind: "iteration", id: IDS.iteration1 }],
    });
    expect(first.items[0]!.local.merge_back).toEqual({
      status: "pending",
      source: "release/1.0.0",
      target: "main",
      commit: null,
      pr: null,
      proof: null,
      updated_at: null,
    });
    const second = await collabExecutionApi.listReleases({
      scope: SCOPE,
      include_archived: true,
      limit: 1,
      cursor: first.next_cursor!,
    });
    expect(second.items.map((item) => item.id)).toEqual([IDS.release2]);
    expect(second.next_cursor).toBe("");
    expect(second.items[0]!.master.parent).toBe(IDS.release1);
    expect(second.items[0]!.local.story_ids).toEqual([IDS.story103]);
    expect(second.items[0]!.local.progress).toEqual({ total: 1, done: 1 });

    const filtered = await collabExecutionApi.listReleases({ scope: SCOPE, state: "published" });
    expect(filtered.items.map((item) => item.id)).toEqual([IDS.release1]);
    // Cursor is bound to the filter fingerprint.
    await expectApiError(
      collabExecutionApi.listReleases({
        scope: SCOPE,
        state: "plan",
        limit: 1,
        cursor: first.next_cursor!,
      }),
      "INVALID_FIELD",
      400,
    );
    const req = server.requests.find((item) => item.method === "GET" && item.path.endsWith("/execution/releases"));
    expect(req?.status).toBe(200);
    expect(req?.path).toBe("/api/collab/v1/execution/releases");
  });

  it("consumes next_cursor across all execution pages for targets and relations", async () => {
    const id = (n: number) => `00000000-0000-4000-8000-${n.toString(16).padStart(12, "0")}`;
    const seedIteration = createSeedIterations()[0]!;
    const targetIterationId = id(9001);
    const iterations = [
      ...Array.from({ length: 500 }, (_, index) => ({
        ...seedIteration,
        id: id(10000 + index),
        name: `Sprint ${index + 1}`,
      })),
      { ...seedIteration, id: targetIterationId, name: "Sprint 501" },
    ];
    const seedRelease = createSeedReleases()[1]!;
    const targetReleaseId = id(9002);
    const parentReleaseId = id(9003);
    const childReleaseId = id(9004);
    const relatedReleaseId = id(9005);
    const releases = [
      { ...seedRelease, id: parentReleaseId, number: "1.0.0", parent: null, must_merge: false, content: [] },
      ...Array.from({ length: 497 }, (_, index) => ({
        ...seedRelease,
        id: id(20000 + index),
        number: `2.0.${index}`,
        parent: null,
        must_merge: false,
        content: [],
      })),
      {
        ...seedRelease,
        id: targetReleaseId,
        number: "3.0.0",
        parent: parentReleaseId,
        must_merge: true,
        content: [{ kind: "iteration" as const, id: targetIterationId }],
      },
      {
        ...seedRelease,
        id: childReleaseId,
        number: "3.0.1",
        parent: targetReleaseId,
        must_merge: false,
        content: [],
      },
      {
        ...seedRelease,
        id: relatedReleaseId,
        number: "4.0.0",
        parent: null,
        must_merge: false,
        content: [{ kind: "iteration" as const, id: targetIterationId }],
      },
    ];
    // 501 iterations and 501 releases: targets/relations sit beyond page 1 (limit 500).
    expect(iterations).toHaveLength(501);
    expect(releases).toHaveLength(501);
    install(createCollabMockServer({ iterations, releases }));
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const releasePage = await queryClient.fetchQuery(
      executionReleaseListOptions(IDS.tenant, SCOPE, { includeArchived: true }),
    );
    const iterationPage = await queryClient.fetchQuery(
      executionIterationListOptions(IDS.tenant, SCOPE, { includeArchived: true }),
    );
    expect(releasePage.items).toHaveLength(501);
    expect(iterationPage.items).toHaveLength(501);
    expect(releasePage.items.map((item) => item.id)).toEqual(
      expect.arrayContaining([parentReleaseId, targetReleaseId, childReleaseId, relatedReleaseId]),
    );
    expect(iterationPage.items.map((item) => item.id)).toContain(targetIterationId);
    expect(releasePage.items.find((item) => item.id === targetReleaseId)?.master.parent).toBe(
      parentReleaseId,
    );
    expect(releasePage.items.find((item) => item.id === childReleaseId)?.master.parent).toBe(
      targetReleaseId,
    );
  });

  it("rejects a later execution page failure and succeeds on retry", async () => {
    const id = (n: number) => `00000000-0000-4000-8000-${n.toString(16).padStart(12, "0")}`;
    const seedIteration = createSeedIterations()[0]!;
    const seedRelease = createSeedReleases()[1]!;
    const iterations = Array.from({ length: 501 }, (_, index) => ({
      ...seedIteration,
      id: id(30000 + index),
      name: `Sprint ${index + 1}`,
    }));
    const releases = Array.from({ length: 501 }, (_, index) => ({
      ...seedRelease,
      id: id(40000 + index),
      number: `5.0.${index}`,
      parent: null,
      must_merge: false,
      content: [],
    }));
    const server = createCollabMockServer({ iterations, releases });
    let failNextCursorPage = true;
    setApiInstance({
      request: async (path: string, init?: RequestInit) => {
        if (
          failNextCursorPage &&
          path.includes("/execution/releases") &&
          path.includes("cursor=")
        ) {
          failNextCursorPage = false;
          throw new Error("second execution page failed");
        }
        return server.client.request(path, init);
      },
    } as unknown as ApiClient);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await expect(
      queryClient.fetchQuery(
        executionReleaseListOptions(IDS.tenant, SCOPE, { includeArchived: true }),
      ),
    ).rejects.toThrow("second execution page failed");
    const retried = await queryClient.fetchQuery(
      executionReleaseListOptions(IDS.tenant, SCOPE, { includeArchived: true }),
    );
    expect(retried.items).toHaveLength(501);
  });

  it("enforces planning permissions on execution reads and merge writes", async () => {
    const server = install(createCollabMockServer());
    server.setPlanningActions(["iteration.read"]);
    await expectApiError(
      collabExecutionApi.listReleases({ scope: SCOPE }),
      "DENIED",
      403,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 1),
      "DENIED",
      403,
    );
  });
});

describe("release merge-back contract simulation (T-07-C01)", () => {
  it("records merge-back evidence with If-Match and Idempotency-Key and replays idempotently", async () => {
    const server = install(createCollabMockServer());
    const revBefore = (await collabApi.getRelease(IDS.release1)).data;
    const merged = await collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, revBefore.rev, {
      idempotencyKey: "idem-merge-1",
    });
    expect(merged.allowed_actions).toEqual([]);
    expect(merged.data.release_id).toBe(IDS.release1);
    expect(merged.data.merge_back).toMatchObject({
      ...FULL_EVIDENCE,
      status: "merged",
    });
    expect(merged.data.merge_back.updated_at).toEqual(expect.any(String));
    expect(merged.data.required_merge_satisfied).toBe(true);
    expect(merged.data.missing_gate_items).toEqual([]);

    const mergeReq = server.requests.find((item) => item.path.endsWith(`/execution/releases/${IDS.release1}/merge`));
    expect(mergeReq).toMatchObject({
      method: "POST",
      idempotencyKey: "idem-merge-1",
      ifMatch: String(revBefore.rev),
      status: 200,
    });
    expect(mergeReq?.body).toEqual(FULL_EVIDENCE);

    const replay = await collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 999, {
      idempotencyKey: "idem-merge-1",
    });
    expect(replay.data.merge_back).toEqual(merged.data.merge_back);

    await expectApiError(
      collabExecutionApi.mergeRelease(
        IDS.release1,
        { ...FULL_EVIDENCE, status: "verified" },
        revBefore.rev,
        { idempotencyKey: "idem-merge-1" },
      ),
      "KEY_REUSED",
      409,
    );

    // Merge does not advance the release master rev (contract §5.3).
    const revAfter = (await collabApi.getRelease(IDS.release1)).data;
    expect(revAfter.rev).toBe(revBefore.rev);
    expect(revAfter.source_version).toBe(revBefore.source_version);
    expect(revAfter.updated_at).toBe(revBefore.updated_at);

    const projected = await collabExecutionApi.listReleases({ scope: SCOPE });
    const rel = projected.items.find((item) => item.id === IDS.release1)!;
    expect(rel.local.merge_back).toEqual(merged.data.merge_back);
  });

  it("validates merge-back request fields and rejects status downgrade", async () => {
    install(createCollabMockServer());
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, { source: "s", target: "t", status: "merged" }, 1),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, { ...FULL_EVIDENCE, commit: "xyz" }, 1),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, { ...FULL_EVIDENCE, pr: "bad" }, 1),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(
        IDS.release1,
        { ...FULL_EVIDENCE, proof: { type: "email" as never, ref: "x", note: null } },
        1,
      ),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, { ...FULL_EVIDENCE, target: "x".repeat(256) }, 1),
      "INVALID_FIELD",
      400,
    );
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 2),
      "REV_CONFLICT",
      409,
    );

    const merged = await collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 1, {
      idempotencyKey: "idem-up-1",
    });
    const verified = await collabExecutionApi.mergeRelease(
      IDS.release1,
      { ...FULL_EVIDENCE, status: "verified", proof: { type: "test", ref: "e2e-77", note: null } },
      1,
      { idempotencyKey: "idem-up-2" },
    );
    expect(verified.data.merge_back.status).toBe("verified");
    expect(verified.data.merge_back.updated_at).toBeTruthy();
    expect(merged.data.merge_back.status).toBe("merged");

    await expectApiError(
      collabExecutionApi.mergeRelease(
        IDS.release1,
        { ...FULL_EVIDENCE, status: "pending" },
        1,
        { idempotencyKey: "idem-up-3" },
      ),
      "INVALID_EDGE",
      422,
    );
  });

  it("returns 503 SYNC_UNAVAILABLE when the release projection is stale or unavailable", async () => {
    const server = install(createCollabMockServer());
    server.setStaleRelease(IDS.release1);
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 1, { idempotencyKey: "idem-stale-1" }),
      "SYNC_UNAVAILABLE",
      503,
    );
    const listed = await collabExecutionApi.listReleases({ scope: SCOPE });
    const stale = listed.items.find((item) => item.id === IDS.release1)!;
    expect(stale.stale).toBe(true);
    expect(stale.stale_reason).toBeTruthy();

    server.setStaleRelease(IDS.release1, false);
    server.setSyncUnavailable(true);
    await expectApiError(
      collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 1, { idempotencyKey: "idem-stale-2" }),
      "SYNC_UNAVAILABLE",
      503,
    );
  });

  it("blocks release close until must-merge evidence is complete and allows close once complete", async () => {
    const server = install(createCollabMockServer());
    await expectApiError(
      collabApi.transitionRelease(
        IDS.release1,
        { to: "closed" },
        1,
        { idempotencyKey: "idem-close-1" },
      ),
      "MERGE_REQUIRED",
      409,
    );

    // Evidence targeting a branch other than main blocks the close.

    await collabExecutionApi.mergeRelease(
      IDS.release1,
      { ...FULL_EVIDENCE, target: "develop" },
      1,
      { idempotencyKey: "idem-short-2" },
    );
    await expectApiError(
      collabApi.transitionRelease(
        IDS.release1,
        { to: "closed" },
        1,
        { idempotencyKey: "idem-close-2" },
      ),
      "MERGE_REQUIRED",
      409,
    );

    // Complete evidence with matching target satisfies the gate.
    await collabExecutionApi.mergeRelease(
      IDS.release1,
      { ...FULL_EVIDENCE, status: "verified", proof: { type: "test", ref: "e2e-close", note: null } },
      1,
      { idempotencyKey: "idem-short-3" },
    );
    const closed = await collabApi.transitionRelease(
      IDS.release1,
      { to: "closed" },
      1,
      { idempotencyKey: "idem-close-3" },
    );
    expect(closed.data.state).toBe("closed");
    expect(closed.data.closed_at).toEqual(expect.any(String));
    expect(server.releases.find((item) => item.id === IDS.release1)?.state).toBe("closed");
  });

  it("blocks close when the release projection is stale, even with prior evidence", async () => {
    const server = install(createCollabMockServer());
    await collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, 1, { idempotencyKey: "idem-s-1" });
    server.setStaleRelease(IDS.release1);
    await expectApiError(
      collabApi.transitionRelease(
        IDS.release1,
        { to: "closed" },
        1,
        { idempotencyKey: "idem-s-2" },
      ),
      "MERGE_REQUIRED",
      409,
    );
  });

  it("allows releases with must_merge=false to close without merge-back evidence", async () => {
    install(createCollabMockServer());
    let rev = 1;
    for (const to of ["in_development", "pending_publish", "published", "closed"] as const) {
      const res = await collabApi.transitionRelease(
        IDS.release2,
        { to },
        rev,
        { idempotencyKey: `idem-opt-${to}` },
      );
      rev = res.data.rev;
      expect(res.data.state).toBe(to);
    }
    const listed = await collabExecutionApi.listReleases({ scope: SCOPE });
    const rel = listed.items.find((item) => item.id === IDS.release2)!;
    expect(rel.master.state).toBe("closed");
    expect(rel.master.must_merge).toBe(false);
    expect(rel.local.merge_back.status).toBe("pending");
    expect(evaluateReleaseMergeGate(rel.master, rel).reason).toBe("not_required");
  });
});

describe("iteration/release state independence and local field persistence (T-07-C02, T-07-C03)", () => {
  it("completing an iteration does not publish or close releases", async () => {
    const server = install(createCollabMockServer());
    const completed = await collabApi.transitionIteration(
      IDS.iteration1,
      { to: "completed" },
      1,
      { idempotencyKey: "idem-iter-done-1" },
    );
    expect(completed.data.state).toBe("completed");
    expect(server.releases.find((item) => item.id === IDS.release1)?.state).toBe("published");
    expect(server.releases.find((item) => item.id === IDS.release1)?.closed_at).toBeNull();
    expect(server.releases.find((item) => item.id === IDS.release2)?.state).toBe("plan");
    const exec = await collabExecutionApi.listIterations({ scope: SCOPE });
    expect(exec.items[0]!.master.state).toBe("completed");
  });

  it("publishing or closing a release does not complete the iteration or mutate acceptance", async () => {
    const server = install(createCollabMockServer());
    let rev = 1;
    for (const to of ["in_development", "pending_publish", "published"] as const) {
      const res = await collabApi.transitionRelease(
        IDS.release2,
        { to },
        rev,
        { idempotencyKey: `idem-rel-run-${to}` },
      );
      rev = res.data.rev;
    }
    const afterPublish = await collabExecutionApi.listIterations({ scope: SCOPE });
    expect(afterPublish.items[0]!.master.state).toBe("in_progress");
    const releaseAfterPublish = (await collabExecutionApi.listReleases({ scope: SCOPE })).items.find(
      (item) => item.id === IDS.release2,
    )!;
    expect(releaseAfterPublish.local.acceptance_summary).toEqual({
      result: "pending",
      round: 0,
      updated_at: "",
    });

    const closed = await collabApi.transitionRelease(
      IDS.release2,
      { to: "closed" },
      rev,
      { idempotencyKey: "idem-rel-run-close" },
    );
    expect(closed.data.state).toBe("closed");
    const afterClose = await collabExecutionApi.listIterations({ scope: SCOPE });
    expect(afterClose.items[0]!.master.state).toBe("in_progress");
    expect(server.iterations.find((item) => item.id === IDS.iteration1)?.state).toBe("in_progress");
  });

  it("persists execution-local overlay fields without changing master data", async () => {
    const server = install(
      createCollabMockServer({
        execution: {
          iterations: {
            [IDS.iteration1]: {
              story_ids: [IDS.story101, IDS.story102],
              progress: { total: 2, done: 1 },
            },
          },
          releases: {
            [IDS.release1]: {
              story_ids: [IDS.story101, IDS.story102],
              progress: { total: 2, done: 1 },
              acceptance_summary: {
                result: "passed",
                round: 2,
                updated_at: "2026-12-03T09:00:00Z",
              },
            },
          },
        },
      }),
    );
    const masterBefore = (await collabApi.getIteration(IDS.iteration1)).data;
    const releaseBefore = (await collabApi.getRelease(IDS.release1)).data;

    const iterations = await collabExecutionApi.listIterations({ scope: SCOPE });
    expect(iterations.items[0]!.local).toEqual({
      story_ids: [IDS.story101, IDS.story102],
      progress: { total: 2, done: 1 },
    });
    const releases = await collabExecutionApi.listReleases({ scope: SCOPE });
    const rel = releases.items.find((item) => item.id === IDS.release1)!;
    expect(rel.local.story_ids).toEqual([IDS.story101, IDS.story102]);
    expect(rel.local.progress).toEqual({ total: 2, done: 1 });
    expect(rel.local.acceptance_summary).toEqual({
      result: "passed",
      round: 2,
      updated_at: "2026-12-03T09:00:00Z",
    });

    await collabExecutionApi.mergeRelease(IDS.release1, FULL_EVIDENCE, releaseBefore.rev, {
      idempotencyKey: "idem-local-1",
    });

    // Master data is unchanged by local execution fields and merge-back.
    const iterationAfter = (await collabApi.getIteration(IDS.iteration1)).data;
    expect(iterationAfter).toEqual(masterBefore);
    const releaseAfter = (await collabApi.getRelease(IDS.release1)).data;
    expect(releaseAfter).toEqual(releaseBefore);
    expect(releaseAfter.must_merge).toBe(releaseBefore.must_merge);
    expect(releaseAfter.main).toBe(releaseBefore.main);

    // Local overlay fields survive on the read projection.
    const finalRelease = (await collabExecutionApi.listReleases({ scope: SCOPE })).items.find(
      (item) => item.id === IDS.release1,
    )!;
    expect(finalRelease.local.story_ids).toEqual([IDS.story101, IDS.story102]);
    expect(finalRelease.local.acceptance_summary.result).toBe("passed");
    expect(finalRelease.local.merge_back.status).toBe("merged");
    expect(server.iterations.find((item) => item.id === IDS.iteration1)?.name).toBe("Sprint 1");
  });
});
