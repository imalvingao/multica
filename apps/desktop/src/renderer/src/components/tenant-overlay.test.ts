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

  it("resolves platform console paths through the shared surface registry", () => {
    expect(parseTenantOverlayPath("/platform")).toEqual({ kind: "platform-tenants" });
    expect(parseTenantOverlayPath("/platform/tenants")).toEqual({ kind: "platform-tenants" });
    expect(parseTenantOverlayPath("/platform/tenants/ten-1")).toEqual({
      kind: "platform-tenant",
      tenantId: "ten-1",
    });
    expect(parseTenantOverlayPath("/platform/applications?status=pending")).toEqual({
      kind: "platform-applications",
    });
    expect(parseTenantOverlayPath("/platform/audit?tenant_id=t1")).toEqual({
      kind: "platform-audit",
    });
    expect(parseTenantOverlayPath("/platform/content/t1/agents/a%201")).toEqual({
      kind: "platform-content-agent",
      tenantId: "t1",
      agentId: "a 1",
    });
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

  it("maps the platform console routes", () => {
    expect(parseTenantOverlayPath("/platform")).toEqual({ kind: "platform-tenants" });
    expect(parseTenantOverlayPath("/platform/tenants")).toEqual({
      kind: "platform-tenants",
    });
    expect(parseTenantOverlayPath("/platform/tenants/ten-1")).toEqual({
      kind: "platform-tenant",
      tenantId: "ten-1",
    });
    expect(parseTenantOverlayPath("/platform/applications?status=pending")).toEqual({
      kind: "platform-applications",
    });
    expect(parseTenantOverlayPath("/platform/applications/app-1")).toEqual({
      kind: "platform-application",
      applicationId: "app-1",
    });
    expect(parseTenantOverlayPath("/platform/audit?tenant_id=t1")).toEqual({
      kind: "platform-audit",
    });
    expect(parseTenantOverlayPath("/platform/content/t1")).toEqual({
      kind: "platform-content",
      tenantId: "t1",
    });
    expect(parseTenantOverlayPath("/platform/content/t1/workspaces/ws1")).toEqual({
      kind: "platform-content-workspace",
      tenantId: "t1",
      workspaceId: "ws1",
    });
    expect(parseTenantOverlayPath("/platform/content/t1/agents/a%201")).toEqual({
      kind: "platform-content-agent",
      tenantId: "t1",
      agentId: "a 1",
    });
    expect(parseTenantOverlayPath("/platform/content/t1/personal-agents/a2")).toEqual({
      kind: "platform-content-personal-agent",
      tenantId: "t1",
      agentId: "a2",
    });
  });

  it("falls back safely on malformed or unknown platform paths", () => {
    expect(parseTenantOverlayPath("/platform/content/%E0%A4%A")).toEqual({
      kind: "platform-content",
      tenantId: "%E0%A4%A",
    });
    expect(parseTenantOverlayPath("/platform/unknown")).toEqual({ kind: "tenants" });
    expect(parseTenantOverlayPath("/platform/content")).toEqual({ kind: "tenants" });
    expect(parseTenantOverlayPath("/platform/content/t1/unknown/id")).toEqual({
      kind: "tenants",
    });
    expect(parseTenantOverlayPath("/something-else")).toEqual({ kind: "tenants" });
  });
});
