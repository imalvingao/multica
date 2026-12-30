// @vitest-environment node
import { describe, expect, it } from "vitest";
import { formatHandoverTime, shortHandoverId } from "./format";

describe("handover formatting helpers", () => {
  it("returns an em dash for missing or empty timestamps", () => {
    expect(formatHandoverTime(null)).toBe("—");
    expect(formatHandoverTime(undefined)).toBe("—");
    expect(formatHandoverTime("")).toBe("—");
  });

  it("keeps unparseable timestamps readable instead of throwing", () => {
    expect(formatHandoverTime("not-a-date")).toBe("not-a-date");
  });

  it("formats valid ISO timestamps", () => {
    const formatted = formatHandoverTime("2026-01-02T03:04:05.000Z");
    expect(formatted).not.toBe("—");
    expect(formatted).not.toBe("2026-01-02T03:04:05.000Z");
    expect(formatted.length).toBeGreaterThan(0);
  });

  it("shortens long ids and leaves short ids intact", () => {
    expect(shortHandoverId("44444444-4444-4444-8444-444444444444")).toBe("44444444...");
    expect(shortHandoverId("short")).toBe("short");
  });
});
