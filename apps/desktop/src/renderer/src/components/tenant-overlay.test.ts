// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseTenantOverlayPath } from "./tenant-overlay-path";

describe("parseTenantOverlayPath", () => {
  it("maps apply to the onboarding wizard", () => {
    expect(parseTenantOverlayPath("/apply")).toEqual({ kind: "apply" });
    expect(parseTenantOverlayPath("/apply?from=login")).toEqual({ kind: "apply" });
  });

  it("maps the tenant home and default tenant overview", () => {
    expect(parseTenantOverlayPath("/tenants")).toEqual({ kind: "tenants" });
    expect(parseTenantOverlayPath("/tenants/ten-1")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "overview",
    });
  });

  it("parses every tenant console section and decodes the id", () => {
    for (const section of [
      "directory",
      "members",
      "invitations",
      "workspaces",
      "agents",
      "audit",
      "migration",
      "settings",
      "collab/templates",
      "collab/checks",
      "collab/acceptances",
    ]) {
      expect(parseTenantOverlayPath(`/tenants/ten%201/${section}?tab=x`)).toEqual({
        kind: "tenant",
        tenantId: "ten 1",
        section,
      });
    }
  });

  it("falls back safely on malformed ids and unknown sections", () => {
    expect(parseTenantOverlayPath("/tenants/%E0%A4%A/members")).toEqual({
      kind: "tenant",
      tenantId: "%E0%A4%A",
      section: "members",
    });
    expect(parseTenantOverlayPath("/tenants/ten-1/unknown")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "unknown",
    });
  });
});
