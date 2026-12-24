// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { QueryClient } from "@tanstack/react-query";
import {
  AuditEventListSchema,
  MyInvitationsEnvelopeSchema,
  MigrationReportSchema,
  PlatformTenantDetailSchema,
  ScopeChangeRequestListSchema,
  TenantInvitationListSchema,
} from "./schema";
import { tenantErrorKey, isSelfGrantCode } from "./errors";
import {
  getCurrentTenantId,
  resetTenantContextForTests,
  switchTenant,
  setCurrentTenantId,
  tenantQueryKey,
} from "./store";

afterEach(() => {
  resetTenantContextForTests();
  vi.unstubAllGlobals();
});

describe("multi-tenant schemas", () => {
  it("fills defaults for unknown tenant detail fields", () => {
    const parsed = PlatformTenantDetailSchema.parse({
      id: "t1",
      name: "Acme",
      status: "unexpected-status",
      usage: { members: "nope" },
      migration: null,
    });
    expect(parsed.id).toBe("t1");
    expect(parsed.status).toBe("pending_review");
    expect(parsed.usage).toEqual({ members: 0, workspaces: 0, projects: 0, agents: 0 });
    expect(parsed.migration.ready_for_tenant_mode).toBe(false);
    expect(parsed.admins).toEqual([]);
  });

  it("keeps unknown enum values for migration conflicts and reports", () => {
    const report = MigrationReportSchema.parse({
      readiness: { ready_for_tenant_mode: true, blockers: ["legacy_guest"] },
      conflicts: [{ id: "c1", type: "project_access", status: "new_state" }],
    });
    expect(report.readiness.ready_for_tenant_mode).toBe(true);
    expect(report.conflicts[0].status).toBe("new_state");
  });

  it("parses legacy invitation arrays and the extended two-list envelope", () => {
    const legacy = MyInvitationsEnvelopeSchema.parse([{ id: "w1", workspace_id: "ws" }]);
    expect(legacy.workspace_invitations).toHaveLength(1);
    expect(legacy.tenant_invitations).toEqual([]);

    const extended = MyInvitationsEnvelopeSchema.parse({
      workspace_invitations: [{ id: "w1" }],
      tenant_invitations: [
        {
          id: "i1",
          tenant_id: "t1",
          tenant_name: "Acme",
          invitee_email: "a@example.com",
          role: "admin",
          status: "pending",
        },
      ],
    });
    expect(extended.workspace_invitations).toHaveLength(1);
    expect(extended.tenant_invitations[0]).toMatchObject({
      id: "i1",
      role: "admin",
      status: "pending",
    });
  });

  it("normalizes list endpoints that return an object or malformed body", () => {
    expect(TenantInvitationListSchema.parse({ items: [{ id: "x" }] }).items).toHaveLength(1);
    expect(TenantInvitationListSchema.parse({ items: null }).items).toEqual([]);
    expect(ScopeChangeRequestListSchema.parse({ items: "bad" }).items).toEqual([]);
    expect(AuditEventListSchema.parse({ items: [{ id: "e1", result: "denied" }] }).items[0].result).toBe("denied");
  });
});

describe("tenant error mapping", () => {
  it("maps machine codes and recognizes self-grant errors", () => {
    expect(tenantErrorKey("tenant_suspended")).toBe("errors.tenant_suspended");
    expect(tenantErrorKey("unknown_code")).toBeUndefined();
    expect(tenantErrorKey(undefined)).toBeUndefined();
    expect(isSelfGrantCode("self_grant_forbidden")).toBe(true);
    expect(isSelfGrantCode("self_approval_forbidden")).toBe(true);
    expect(isSelfGrantCode("forbidden")).toBe(false);
  });
});

describe("tenant context and API header", () => {
  it("switches tenant, drops tenant-scoped caches and keeps account caches", () => {
    const qc = new QueryClient();
    qc.setQueryData(["tenant", "old", "detail"], { id: "old" });
    qc.setQueryData(["workspaces", "ws1"], { id: "ws1" });
    qc.setQueryData(["invitations"], []);
    qc.setQueryData(["me"], { id: "u1" });

    expect(switchTenant(qc, "t-new")).toBe(true);
    expect(getCurrentTenantId()).toBe("t-new");
    expect(qc.getQueryData(["tenant", "old", "detail"])).toBeUndefined();
    expect(qc.getQueryData(["workspaces", "ws1"])).toBeUndefined();
    expect(qc.getQueryData(["invitations"])).toBeUndefined();
    expect(qc.getQueryData(["me"])).toEqual({ id: "u1" });
    expect(switchTenant(qc, "t-new")).toBe(false);
    expect(tenantQueryKey("t-new")).toEqual(["tenant", "t-new"]);
    expect(tenantQueryKey(null)).toEqual(["tenant", "__none__"]);
  });

  it("stamps X-Tenant-ID on requests only while a tenant is active", async () => {
    const fetchMock = vi.fn(async () => Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    client.setTenantId("tenant-1");
    await client.request("/api/tenants");
    client.setTenantId(null);
    await client.request("/api/tenants");
    const first = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    const second = fetchMock.mock.calls[1] as unknown as [string, RequestInit];
    expect((first[1].headers as Record<string, string>)["X-Tenant-ID"]).toBe("tenant-1");
    expect((second[1].headers as Record<string, string>)["X-Tenant-ID"]).toBeUndefined();
    expect(client.getTenantId()).toBeNull();
  });

  it("ignores blank tenant ids", () => {
    const client = new ApiClient("https://api.example.test");
    client.setTenantId("   ");
    expect(client.getTenantId()).toBeNull();
    client.setTenantId(" t1 ");
    expect(client.getTenantId()).toBe("t1");
    setCurrentTenantId(null);
  });
});
