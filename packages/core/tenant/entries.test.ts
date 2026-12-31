// @vitest-environment node
import { describe, expect, it } from "vitest";
import { paths } from "../paths";
import {
  TENANT_CONSOLE_SECTIONS,
  isTenantConsoleSection,
  isTenantSurfacePath,
  resolveTenantSurfacePath,
  tenantSectionPath,
} from "./entries";

describe("tenant console section registry", () => {
  it("maps every known section to its path helper", () => {
    const expected: Record<(typeof TENANT_CONSOLE_SECTIONS)[number], string> = {
      overview: paths.tenant("t1"),
      directory: paths.tenantDirectory("t1"),
      members: paths.tenantMembers("t1"),
      invitations: paths.tenantInvitations("t1"),
      workspaces: paths.tenantWorkspaces("t1"),
      collabTemplates: paths.tenantCollabTemplates("t1"),
      collabChecks: paths.tenantCollabChecks("t1"),
      collabAcceptances: paths.tenantCollabAcceptances("t1"),
      agents: paths.tenantAgents("t1"),
      audit: paths.tenantAudit("t1"),
      migration: paths.tenantMigration("t1"),
      settings: paths.tenantSettings("t1"),
      init: paths.tenantInit("t1"),
    };
    for (const section of TENANT_CONSOLE_SECTIONS) {
      expect(isTenantConsoleSection(section)).toBe(true);
      expect(tenantSectionPath("t1", section)).toBe(expected[section]);
    }
    expect(isTenantConsoleSection("overview-extra")).toBe(false);
    expect(isTenantConsoleSection("")).toBe(false);
  });
});

describe("resolveTenantSurfacePath", () => {
  it("resolves the self-service apply route", () => {
    expect(resolveTenantSurfacePath("/apply")).toEqual({ kind: "apply" });
    expect(resolveTenantSurfacePath("/apply?from=login#step-2")).toEqual({ kind: "apply" });
    expect(resolveTenantSurfacePath("/apply/extra")).toBeNull();
    expect(resolveTenantSurfacePath("/applied")).toBeNull();
  });

  it("resolves the tenant home and tenant console sections", () => {
    expect(resolveTenantSurfacePath("/tenants")).toEqual({ kind: "tenants" });
    expect(resolveTenantSurfacePath("/tenants?invite=1")).toEqual({ kind: "tenants" });
    expect(resolveTenantSurfacePath("/tenants/ten-1")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "overview",
    });
    expect(resolveTenantSurfacePath("/tenants/ten-1/")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "overview",
    });
    for (const section of TENANT_CONSOLE_SECTIONS) {
      expect(resolveTenantSurfacePath(`/tenants/ten-1/${section}`)).toEqual({
        kind: "tenant",
        tenantId: "ten-1",
        section,
      });
    }
    expect(resolveTenantSurfacePath("/tenants/ten-1/settings?tab=access#top")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "settings",
    });
  });

  it("decodes ids and keeps malformed or unknown values renderable", () => {
    expect(resolveTenantSurfacePath("/tenants/ten%201/members")).toEqual({
      kind: "tenant",
      tenantId: "ten 1",
      section: "members",
    });
    expect(resolveTenantSurfacePath("/tenants/%E0%A4%A/members")).toEqual({
      kind: "tenant",
      tenantId: "%E0%A4%A",
      section: "members",
    });
    expect(resolveTenantSurfacePath("/tenants/ten-1/unknown")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "unknown",
    });
    // Extra trailing segments do not change the selected console section.
    expect(resolveTenantSurfacePath("/tenants/ten-1/members/extra")).toEqual({
      kind: "tenant",
      tenantId: "ten-1",
      section: "members",
    });
  });

  it("resolves every platform console route", () => {
    expect(resolveTenantSurfacePath("/platform")).toEqual({ kind: "platform-tenants" });
    expect(resolveTenantSurfacePath("/platform/tenants")).toEqual({ kind: "platform-tenants" });
    expect(resolveTenantSurfacePath("/platform/tenants/t%201")).toEqual({
      kind: "platform-tenant",
      tenantId: "t 1",
    });
    expect(resolveTenantSurfacePath("/platform/tenants/t1/extra")).toEqual({
      kind: "platform-tenant",
      tenantId: "t1",
    });
    expect(resolveTenantSurfacePath("/platform/applications")).toEqual({
      kind: "platform-applications",
    });
    expect(resolveTenantSurfacePath("/platform/applications/app-1")).toEqual({
      kind: "platform-application",
      applicationId: "app-1",
    });
    expect(resolveTenantSurfacePath("/platform/audit?tenant_id=t1")).toEqual({
      kind: "platform-audit",
    });
    expect(resolveTenantSurfacePath("/platform/content/ten%201")).toEqual({
      kind: "platform-content",
      tenantId: "ten 1",
    });
    expect(resolveTenantSurfacePath("/platform/content/t1/workspaces/ws1")).toEqual({
      kind: "platform-content-workspace",
      tenantId: "t1",
      workspaceId: "ws1",
    });
    expect(resolveTenantSurfacePath("/platform/content/t1/agents/a1")).toEqual({
      kind: "platform-content-agent",
      tenantId: "t1",
      agentId: "a1",
    });
    expect(resolveTenantSurfacePath("/platform/content/t1/personal-agents/a2")).toEqual({
      kind: "platform-content-personal-agent",
      tenantId: "t1",
      agentId: "a2",
    });
  });

  it("rejects paths outside the tenant surfaces and malformed platform routes", () => {
    for (const path of [
      "",
      "/",
      "/login",
      "/acme/issues",
      "/tenants-extra",
      "/platform/unknown",
      "/platform/audit/extra",
      "/platform/content",
      "/platform/content/t1/workspaces",
      "/platform/content/t1/bogus/x",
    ]) {
      expect(resolveTenantSurfacePath(path)).toBeNull();
    }
  });

  it("reports whether a path belongs to the tenant surfaces", () => {
    expect(isTenantSurfacePath("/apply")).toBe(true);
    expect(isTenantSurfacePath("/tenants")).toBe(true);
    expect(isTenantSurfacePath("/tenants/t1/members")).toBe(true);
    expect(isTenantSurfacePath("/platform")).toBe(true);
    expect(isTenantSurfacePath("/platform/tenants")).toBe(true);
    expect(isTenantSurfacePath("/platform/content/t1/agents/a1?x=1")).toBe(true);
    expect(isTenantSurfacePath("/acme/issues")).toBe(false);
    expect(isTenantSurfacePath("/platform/unknown")).toBe(false);
  });
});
