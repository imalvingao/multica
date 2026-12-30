// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  isIterationReopen,
  isTerminalIterationStatus,
  iterationTransitions,
  releaseTransitions,
} from "./transitions";

describe("iteration transitions", () => {
  it("offers forward edges and cancel from plan / in_progress", () => {
    expect(iterationTransitions("plan").map((o) => o.to)).toEqual(["in_progress", "cancelled"]);
    expect(iterationTransitions("in_progress").map((o) => o.to)).toEqual(["completed", "cancelled"]);
    expect(iterationTransitions("plan").every((o) => o.kind === "normal")).toBe(true);
  });

  it("offers reopen targets that require a reason from terminal states", () => {
    expect(iterationTransitions("completed")).toEqual([
      { to: "plan", kind: "reopen", requiresReason: true },
      { to: "in_progress", kind: "reopen", requiresReason: true },
    ]);
    expect(iterationTransitions("cancelled")).toEqual([
      { to: "plan", kind: "reopen", requiresReason: true },
      { to: "in_progress", kind: "reopen", requiresReason: true },
    ]);
    expect(isTerminalIterationStatus("completed")).toBe(true);
    expect(isTerminalIterationStatus("cancelled")).toBe(true);
    expect(isTerminalIterationStatus("plan")).toBe(false);
    expect(isIterationReopen("completed", "cancelled")).toBe(true);
    expect(isIterationReopen("plan", "cancelled")).toBe(false);
    expect(isIterationReopen("completed", "completed")).toBe(false);
  });
});

describe("release transitions", () => {
  it("follows plan → in_development → pending_publish → published → closed", () => {
    expect(releaseTransitions("plan").map((o) => o.to)).toEqual(["in_development", "cancelled"]);
    expect(releaseTransitions("in_development").map((o) => o.to)).toEqual(["pending_publish", "cancelled"]);
    expect(releaseTransitions("pending_publish").map((o) => o.to)).toEqual(["published", "cancelled"]);
    expect(releaseTransitions("published").map((o) => o.to)).toEqual(["closed", "cancelled"]);
  });

  it("treats closed and cancelled as terminal", () => {
    expect(releaseTransitions("closed")).toEqual([]);
    expect(releaseTransitions("cancelled")).toEqual([]);
  });
});
