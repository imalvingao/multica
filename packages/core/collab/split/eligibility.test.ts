// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  isHiddenSplitBlocker,
  splitBlockerFixKind,
  splitBlockerFixKinds,
  splitEligibilityHidden,
} from "./eligibility";

describe("split eligibility blockers", () => {
  it("hides unreadable or out-of-scope sources", () => {
    expect(isHiddenSplitBlocker({ code: "FORBIDDEN" })).toBe(true);
    expect(isHiddenSplitBlocker({ code: "NOT_FOUND" })).toBe(true);
    expect(isHiddenSplitBlocker({ code: "ROLE_FORBIDDEN" })).toBe(true);
    expect(isHiddenSplitBlocker({ code: "BASELINE_REQUIRED" })).toBe(false);
    expect(isHiddenSplitBlocker({ code: "UNKNOWN_CODE" })).toBe(false);

    expect(splitEligibilityHidden([])).toBe(false);
    expect(
      splitEligibilityHidden([{ code: "HANDOVER_PENDING" }, { code: "FORBIDDEN" }]),
    ).toBe(true);
  });

  it("maps blockers to review, handover, baseline and template fix destinations", () => {
    expect(splitBlockerFixKind({ code: "NOT_RD_ALLOWED", field: "state" })).toBe("review");
    expect(splitBlockerFixKind({ code: "NOT_RD_ALLOWED", field: "" })).toBe("review");
    expect(splitBlockerFixKind({ code: "NOT_RD_ALLOWED", field: "template" })).toBe("template");
    expect(splitBlockerFixKind({ code: "REVIEW_PENDING", field: "" })).toBe("review");
    expect(splitBlockerFixKind({ code: "HANDOVER_PENDING", field: "handover" })).toBe("handover");
    expect(splitBlockerFixKind({ code: "BASELINE_REQUIRED", field: "baseline" })).toBe("baseline");
    expect(splitBlockerFixKind({ code: "BASELINE_CHANGED", field: "baseline" })).toBe("baseline");
    for (const code of ["ARCHIVED", "ROLE_UNMAPPED", "SOLUTION_REQUIRED", "ALREADY_LINKED", "OTHER"]) {
      expect(splitBlockerFixKind({ code, field: "" })).toBeNull();
    }
  });

  it("deduplicates fix destinations in stable display order", () => {
    expect(
      splitBlockerFixKinds([
        { code: "BASELINE_REQUIRED", field: "baseline" },
        { code: "BASELINE_CHANGED", field: "baseline" },
        { code: "HANDOVER_PENDING", field: "handover" },
        { code: "NOT_RD_ALLOWED", field: "state" },
        { code: "NOT_RD_ALLOWED", field: "template" },
        { code: "ARCHIVED", field: "source" },
        { code: "UNKNOWN_CODE", field: "" },
      ]),
    ).toEqual(["review", "handover", "baseline", "template"]);
  });
});
