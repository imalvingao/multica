// @vitest-environment node
import { describe, expect, it } from "vitest";
import { defaultSplitPolicyConfig } from "./schema";
import {
  SPLIT_DEV_STATUSES,
  SPLIT_EPIC_STATES,
  SPLIT_STORY_STATES,
  normalizeSplitPolicyConfig,
  splitPolicyConfigsEqual,
  splitPolicyDevStatuses,
  splitPolicyEpicStates,
  splitPolicyStoryStates,
  splitProgressRetryable,
  splitSyncStatusKey,
  splitTemplateStoryStateSlugs,
  splitTraceLinkedNodes,
  splitTraceRunNodes,
  validateSplitPolicyConfig,
} from "./policy";
import type { SplitPolicyConfig, SplitTrace } from "./schema";

function policy(patch: Partial<SplitPolicyConfig> = {}): SplitPolicyConfig {
  return { ...defaultSplitPolicyConfig(), ...patch };
}

describe("split policy validation", () => {
  it("accepts the default policy from the contract example", () => {
    expect(validateSplitPolicyConfig(defaultSplitPolicyConfig())).toEqual([]);
    expect(SPLIT_EPIC_STATES).toEqual(["draft", "active", "blocked", "done"]);
    expect(SPLIT_STORY_STATES).toEqual([
      "draft",
      "todo",
      "in_progress",
      "active",
      "blocked",
      "done",
    ]);
    expect(SPLIT_DEV_STATUSES).toEqual(["pending", "in_progress", "blocked", "done"]);
  });

  it("flags every source state missing a mapping", () => {
    const issues = validateSplitPolicyConfig(
      policy({
        story_to_epic: { draft: "draft", todo: "draft" },
        epic_to_requirement: { draft: "pending" },
      }),
    );
    expect(issues.filter((item) => item.mapping === "story_to_epic").map((item) => item.source)).toEqual([
      "in_progress",
      "active",
      "blocked",
      "done",
    ]);
    expect(issues.filter((item) => item.mapping === "story_to_epic")[0]?.code).toBe(
      "MISSING_MAPPING",
    );
    expect(
      issues.filter((item) => item.mapping === "epic_to_requirement").map((item) => item.source),
    ).toEqual(["active", "blocked", "done"]);
  });

  it("treats blank targets as missing mappings", () => {
    const issues = validateSplitPolicyConfig(
      policy({
        story_to_epic: { ...defaultSplitPolicyConfig().story_to_epic, done: "  " },
      }),
    );
    expect(issues).toEqual([
      { mapping: "story_to_epic", source: "done", code: "MISSING_MAPPING" },
    ]);
  });

  it("rejects targets outside the epic and development-status enums", () => {
    const issues = validateSplitPolicyConfig(
      policy({
        story_to_epic: { ...defaultSplitPolicyConfig().story_to_epic, done: "closed" },
        epic_to_requirement: {
          ...defaultSplitPolicyConfig().epic_to_requirement,
          done: "shipped",
        },
      }),
    );
    expect(issues).toEqual([
      {
        mapping: "story_to_epic",
        source: "done",
        code: "INVALID_TARGET",
        target: "closed",
      },
      {
        mapping: "epic_to_requirement",
        source: "done",
        code: "INVALID_TARGET",
        target: "shipped",
      },
    ]);
  });

  it("requires custom story slugs to be mapped, without guessing a completion", () => {
    const custom = ["ready_for_review", "reopened"];
    const missing = validateSplitPolicyConfig(
      policy(),
      { storyStates: custom },
    );
    expect(missing).toEqual([
      { mapping: "story_to_epic", source: "ready_for_review", code: "MISSING_MAPPING" },
      { mapping: "story_to_epic", source: "reopened", code: "MISSING_MAPPING" },
    ]);

    const mapped = validateSplitPolicyConfig(
      policy({
        story_to_epic: {
          ...defaultSplitPolicyConfig().story_to_epic,
          ready_for_review: "active",
          reopened: "active",
        },
      }),
      { storyStates: custom },
    );
    expect(mapped).toEqual([]);
  });

  it("rejects invalid slug keys and targets", () => {
    const issues = validateSplitPolicyConfig(
      policy({
        story_to_epic: {
          ...defaultSplitPolicyConfig().story_to_epic,
          done: "Done!",
          "Bad Key": "done",
        },
      }),
    );
    expect(issues).toContainEqual({
      mapping: "story_to_epic",
      source: "done",
      code: "INVALID_SLUG",
      target: "Done!",
    });
    expect(issues).toContainEqual({
      mapping: "story_to_epic",
      source: "Bad Key",
      code: "INVALID_SLUG",
    });
  });

  it("honours explicit enum overrides for custom epic states and dev statuses", () => {
    const issues = validateSplitPolicyConfig(
      policy({
        story_to_epic: { ...defaultSplitPolicyConfig().story_to_epic, done: "completed" },
        epic_to_requirement: {
          ...defaultSplitPolicyConfig().epic_to_requirement,
          done: "accepted",
        },
      }),
      { epicStates: ["completed"], devStatuses: ["accepted"] },
    );
    // `completed` is now a valid target, but the new epic source itself must be mapped.
    expect(issues).toEqual([
      { mapping: "epic_to_requirement", source: "completed", code: "MISSING_MAPPING" },
    ]);
    expect(splitPolicyEpicStates(["completed"])).toContain("completed");
    expect(splitPolicyDevStatuses(["accepted"])).toContain("accepted");
    expect(splitPolicyStoryStates(["custom"])).toContain("custom");
  });
});

describe("split policy normalization and equality", () => {
  it("trims, sorts and drops blank mapping entries", () => {
    const normalized = normalizeSplitPolicyConfig(
      policy({
        enabled: true,
        agents: { epic: "a1", story: null, issue: "a3" },
        story_to_epic: { " done ": " done ", draft: "", todo: "draft" },
      }),
    );
    expect(normalized.story_to_epic).toEqual({ done: "done", todo: "draft" });
    expect(Object.keys(normalized.story_to_epic)).toEqual(["done", "todo"]);
    expect(normalized.agents).toEqual({ epic: "a1", story: null, issue: "a3" });
  });

  it("compares policies independent of key order", () => {
    const a = policy({
      story_to_epic: { draft: "draft", todo: "draft" },
    });
    const b = policy({
      story_to_epic: { todo: " draft ", draft: "draft" },
    });
    expect(splitPolicyConfigsEqual(a, b)).toBe(true);
    expect(splitPolicyConfigsEqual(a, policy({ enabled: false }))).toBe(false);
    expect(splitPolicyConfigsEqual(null, a)).toBe(false);
  });
});

describe("split template and trace helpers", () => {
  it("extracts custom story slugs from a template record", () => {
    expect(splitTemplateStoryStateSlugs({ story_state_linkage: { done: "active", " ready ": "active" } })).toEqual([
      "done",
      "ready",
    ]);
    expect(splitTemplateStoryStateSlugs({ story_state_linkage: { done: "active", ready: "active" } })).toEqual([
      "done",
      "ready",
    ]);
    expect(splitTemplateStoryStateSlugs({})).toEqual([]);
    expect(splitTemplateStoryStateSlugs(null)).toEqual([]);
    expect(splitTemplateStoryStateSlugs({ story_state_linkage: ["nope"] })).toEqual([]);
  });

  it("normalizes sync status tokens and detects retryable failures", () => {
    expect(splitSyncStatusKey("ok")).toBe("synced");
    expect(splitSyncStatusKey("synced")).toBe("synced");
    expect(splitSyncStatusKey("pending")).toBe("pending");
    expect(splitSyncStatusKey("queued")).toBe("pending");
    expect(splitSyncStatusKey("failed")).toBe("failed");
    expect(splitSyncStatusKey("disabled")).toBe("disabled");
    expect(splitSyncStatusKey("weird")).toBeNull();
    expect(splitSyncStatusKey(null)).toBeNull();

    expect(splitProgressRetryable({ sync_status: "failed", event_id: "evt-1" })).toBe(true);
    expect(splitProgressRetryable({ sync_status: "failed", event_id: "" })).toBe(false);
    expect(splitProgressRetryable({ sync_status: "pending", event_id: "evt-1" })).toBe(false);
    expect(splitProgressRetryable(null)).toBe(false);
  });

  it("splits trace nodes into linked outputs and read-only issue/run nodes", () => {
    const trace: SplitTrace = {
      nodes: [
        { kind: "requirement", id: "r1", code: "REQ-1", title: "Req", rev: 1, status: "in_development", url: "/r/r1" },
        { kind: "epic", id: "e1", code: "EP-1", title: "Epic", rev: 1, status: "active", url: "/e/e1" },
        { kind: "story", id: "s1", code: "ST-1", title: "Story", rev: 1, status: "in_progress", url: null },
        { kind: "issue", id: "i1", code: "MUL-1", title: "Issue", rev: 1, status: "in_progress", url: "/i/i1" },
        { kind: "sub_issue", id: "i2", code: "MUL-2", title: "Sub", rev: 1, status: "todo", url: null },
        { kind: "run", id: "run-1", code: null, title: "Run", rev: null, status: "succeeded", url: null },
      ],
      edges: [],
      progress: { value: "in_progress", updated_at: "2026-12-31T00:00:00Z", sync_status: "ok" },
      next_cursor: null,
    };
    expect(splitTraceLinkedNodes(trace).map((node) => node.id)).toEqual(["e1", "s1", "i1", "i2"]);
    expect(splitTraceRunNodes(trace).map((node) => node.id)).toEqual(["i1", "i2", "run-1"]);
    expect(splitTraceLinkedNodes(null)).toEqual([]);
    expect(splitTraceRunNodes(undefined)).toEqual([]);
  });
});
