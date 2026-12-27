// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { setApiInstance } from "../api";
import { QueryClient } from "@tanstack/react-query";
import {
  AccessConversionPreviewSchema,
  AuditEventListSchema,
  ConflictResolutionResultSchema,
  MigrationReportSchema,
  MyInvitationsEnvelopeSchema,
  PlatformTenantDetailSchema,
  ScopeChangeRequestListSchema,
  TenantAgentListSchema,
  TenantInvitationListSchema,
  TenantMemberListSchema,
} from "./schema";
import { tenantApi, tenantAgentApi } from "./api";
import { tenantErrorKey, isSelfGrantCode } from "./errors";
import {
  getCurrentTenantId,
  resetTenantContextForTests,
  switchTenant,
  setCurrentTenantId,
  tenantQueryKey,
} from "./store";

const searchIndex = vi.hoisted(() => ({
  wipe: vi.fn(() => Promise.resolve()),
}));

vi.mock("../search-index/instance", () => ({
  wipeLocalSearchIndex: searchIndex.wipe,
}));

beforeEach(() => {
  searchIndex.wipe.mockClear();
});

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
    expect(report.conflicts[0]?.status).toBe("new_state");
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
    expect(AuditEventListSchema.parse({ items: [{ id: "e1", result: "denied" }] }).items[0]?.result).toBe("denied");
  });

  it("keeps restricted guests from the final restricted_items field and the legacy alias", () => {
    const guest = {
      user_id: "g1",
      name: "Guest",
      email: "g@example.test",
      role: "guest",
      status: "restricted",
    };
    expect(
      TenantMemberListSchema.parse({ items: [], restricted_items: [guest] }).restricted_items,
    ).toHaveLength(1);
    expect(
      TenantMemberListSchema.parse({ items: [], restricted_guests: [guest] }).restricted_items,
    ).toHaveLength(1);
    expect(
      TenantMemberListSchema.parse({
        items: [],
        restricted_items: [guest],
        restricted_guests: [{ ...guest, user_id: "stale" }],
      }).restricted_items[0]?.user_id,
    ).toBe("g1");
  });

  it("normalizes members with masked email and legacy agent count aliases", () => {
    const invitation = TenantInvitationListSchema.parse({
      items: [{ id: "i1", email: "a***@example.test", role: "admin", status: "pending" }],
    }).items[0];
    expect(invitation?.invitee_email).toBe("a***@example.test");
    const agents = TenantAgentListSchema.parse({
      items: [],
      pending_transfers: 2,
      pending_scope_changes: 3,
    });
    expect(agents.pending_transfer_count).toBe(2);
    expect(agents.pending_scope_change_count).toBe(3);
  });

  it("parses supported_decisions, self_grant_blocked and object metadata on migration conflicts", () => {
    const report = MigrationReportSchema.parse({
      tenant_id: "t1",
      readiness: { ready_for_tenant_mode: false, blockers: [] },
      conflicts: [
        {
          id: "project-workspace:p1",
          type: "legacy_project_visibility",
          status: "pending_confirmation",
          hash: "h1",
          self_grant_blocked: true,
          supported_decisions: ["convert_project", "keep_legacy"],
          object_type: "project",
          object_id: "p1",
          object_name: "Legacy plan",
          impact: "would_lose_access",
          recommended_resolution: "convert_project",
        },
        {
          id: "agent-private:a1",
          type: "private_agent_scope",
          status: "pending_confirmation",
          hash: "h2",
          supported_decisions: "not-an-array",
        },
      ],
    });
    expect(report.conflicts[0]).toMatchObject({
      self_grant_blocked: true,
      supported_decisions: ["convert_project", "keep_legacy"],
      object_type: "project",
      object_id: "p1",
      object_name: "Legacy plan",
      impact: "would_lose_access",
      recommended_resolution: "convert_project",
    });
    expect(report.conflicts[1]).toMatchObject({
      self_grant_blocked: false,
      supported_decisions: [],
    });
  });

  it("normalizes the server migration report and conflict resolution shapes", () => {
    const report = MigrationReportSchema.parse({
      inventory: {
        workspaces: [
          {
            id: "ws1",
            slug: "hq",
            projects: [{ id: "p1", title: "Legacy plan" }],
          },
        ],
      },
      conflicts: {
        readiness: {
          ready_for_tenant_mode: false,
          blockers: [{ code: "constraint_migration_pending", message: "apply 993" }],
        },
        items: [
          {
            id: "project-workspace:p1",
            type: "legacy_project_visibility",
            workspace_id: "ws1",
            object_type: "project",
            object_id: "p1",
            status: "pending_confirmation",
            expected_hash: "sha256:abc",
            impact: "members will change",
          },
          {
            id: "guest:g1",
            type: "guest_membership",
            workspace_id: "ws1",
            object_type: "guest",
            object_id: "g1",
            user_id: "g1",
            status: "pending_confirmation",
            expected_hash: "sha256:def",
          },
        ],
      },
      pending_projects: 1,
      pending_guests: 1,
    });
    expect(report.readiness.blockers).toEqual(["constraint_migration_pending: apply 993"]);
    expect(report.conflicts[0]).toMatchObject({
      id: "project-workspace:p1",
      hash: "sha256:abc",
      project_id: "p1",
      project_title: "Legacy plan",
      workspace_name: "hq",
    });
    expect(report.conflicts[1]).toMatchObject({ project_id: null, user_id: "g1" });
    expect(report.pending_project_count).toBe(1);

    const resolved = ConflictResolutionResultSchema.parse({
      results: [{ conflict_id: "c1", status: "resolved" }],
    });
    expect(resolved.items[0]?.conflict_id).toBe("c1");

    const preview = AccessConversionPreviewSchema.parse({
      mode: "preview",
      plan: {
        project_id: "p1",
        expected_hash: "sha256:abc",
        will_add_members: ["u2", "u3"],
        self_grant_blocked: true,
      },
    });
    expect(preview.project_id).toBe("p1");
    expect(preview.will_add.map((m) => m.user_id)).toEqual(["u2", "u3"]);
    expect(preview.self_grant_blocked).toBe(true);
  });
});

describe("tenant API contract normalization", () => {
  it("accepts both legacy and final member update responses", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        Response.json({
          items: [{ user_id: "u2", name: "Bob", email: "b***@x.test", role: "admin", status: "active" }],
          restricted_guests: [],
        }),
      )
      .mockResolvedValueOnce(
        Response.json({
          user_id: "u2",
          name: "Bob",
          email: "b***@x.test",
          role: "admin",
          status: "active",
        }),
      )
      .mockResolvedValueOnce(
        Response.json({
          admins: [{ user_id: "u2", name: "Bob", email: "b***@x.test", status: "active" }],
          pending_invitations: [],
        }),
      )
      .mockResolvedValueOnce(
        Response.json({
          user_id: "u2",
          name: "Bob",
          email: "b***@x.test",
          role: "admin",
          status: "active",
        }),
      );
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));

    const legacyPatch = await tenantApi.updateMember("t1", "u2", { role: "admin" });
    expect(legacyPatch).toMatchObject({ user_id: "u2", role: "admin", status: "active" });
    const finalPatch = await tenantApi.updateMember("t1", "u2", { role: "admin" });
    expect(finalPatch).toMatchObject({ user_id: "u2", role: "admin" });

    const legacyTransfer = await tenantApi.adminTransfer("t1", { user_id: "u2" });
    expect(legacyTransfer).toMatchObject({ user_id: "u2", role: "admin" });
    const finalTransfer = await tenantApi.adminTransfer("t1", { user_id: "u2" });
    expect(finalTransfer).toMatchObject({ user_id: "u2", role: "admin" });
  });

  it("parses the extended invitation envelope for both inverters and workspace lists", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        Response.json({
          tenant_invitations: [
            {
              id: "ti1",
              tenant_id: "t1",
              tenant_name: "Acme",
              invitee_email: "a@example.test",
              role: "admin",
              status: "pending",
            },
            {
              id: "ti2",
              tenant_id: "t1",
              invitee_email: "b@example.test",
              role: "member",
              status: "declined",
            },
          ],
          workspace_invitations: [
            {
              id: "wi1",
              workspace_id: "ws1",
              invitee_email: "a@example.test",
              role: "member",
              status: "pending",
            },
          ],
        }),
      )
      .mockResolvedValueOnce(
        Response.json([
          {
            id: "wi1",
            workspace_id: "ws1",
            inviter_id: "u1",
            invitee_email: "a@example.test",
            invitee_user_id: null,
            role: "member",
            status: "pending",
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
            expires_at: "2026-01-08T00:00:00Z",
          },
        ]),
      );
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    setApiInstance(client);

    const tenantInvites = await tenantApi.listMyTenantInvitations();
    expect(tenantInvites.map((i) => i.id)).toEqual(["ti1"]);
    expect(tenantInvites[0]?.tenant_name).toBe("Acme");

    const workspaceInvites = await client.listMyInvitations();
    expect(workspaceInvites.map((i) => i.id)).toEqual(["wi1"]);
  });

  it("parses transfer list and wrapped create responses", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json({ items: [{ id: "tr1", status: "pending" }] }))
      .mockResolvedValueOnce(
        Response.json({ transfer: { id: "tr2", agent_id: "a1", status: "pending" } }),
      );
    vi.stubGlobal("fetch", fetchMock);
    setApiInstance(new ApiClient("https://api.example.test"));
    const list = await tenantAgentApi.listTransfers("a1");
    expect(list[0]?.id).toBe("tr1");
    const created = await tenantAgentApi.createTransfer("a1", { to_user_id: "u2" });
    expect(created.id).toBe("tr2");
  });

  it("normalizes platform tenant detail and applications envelopes", () => {
    const detail = PlatformTenantDetailSchema.parse({
      tenant: { id: "t1", name: "Acme", status: "active", source: "platform" },
      admins: [{ user_id: "u1", name: "Admin", status: "active" }],
      pending_admin_invitations: [],
      usage: { members: 1, workspaces: 2, projects: 3, agents: 4 },
    });
    expect(detail).toMatchObject({ id: "t1", name: "Acme", status: "active" });
    expect(detail.admins[0]?.user_id).toBe("u1");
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

  it("leaves no tenant, workspace, project or permission cache behind", () => {
    const qc = new QueryClient();
    const scopedEntries: [readonly unknown[], unknown][] = [
      [["tenant", "old", "members"], [{ id: "u1" }]],
      [["tenant", "old", "detail"], { id: "old" }],
      [["workspaces"], [{ id: "ws-old" }]],
      [["workspace-list"], [{ id: "ws-old" }]],
      [["workspace-by-slug", "acme"], { id: "ws-old" }],
      [["workspace-features", "ws-old"], { flag: true }],
      [["issues", "ws-old"], [{ id: "issue-old" }]],
      [["issue-detail", "issue-old"], { title: "Secret issue" }],
      [["agents", "ws-old"], [{ id: "agent-old" }]],
      [["projects", "ws-old"], [{ id: "project-old" }]],
      [["autopilot", "ws-old"], [{ id: "auto-old" }]],
      [["workspace-wakeups", "ws-old"], []],
      [["invitations"], [{ id: "invite-old" }]],
      [["search", "query"], { items: ["secret"] }],
      [["platform", "tenants"], [{ id: "tenant-old" }]],
      [["usage", "ws-old"], { members: 3 }],
      [["permissions", "ws-old", "v3"], { role: "admin" }],
    ];
    for (const [key, value] of scopedEntries) {
      qc.setQueryData(key, value);
    }
    qc.setQueryData(["me"], { id: "u1" });
    qc.setQueryData(["app-config", "billing-available"], true);

    expect(switchTenant(qc, "t-new")).toBe(true);

    for (const [key] of scopedEntries) {
      expect(qc.getQueryData(key)).toBeUndefined();
    }
    expect(qc.getQueryCache().getAll().map((query) => query.queryKey).sort()).toEqual(
      [["app-config", "billing-available"], ["me"]].sort(),
    );
    expect(searchIndex.wipe).toHaveBeenCalledOnce();
  });

  it("cancels in-flight tenant queries and discards responses that arrive after the switch", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let resolveLate!: (value: unknown) => void;
    let requestSignal: AbortSignal | undefined;
    const pending = qc.fetchQuery({
      queryKey: ["issues", "ws-old", "detail"],
      queryFn: ({ signal }) => {
        requestSignal = signal;
        return new Promise((resolve) => {
          resolveLate = resolve;
        });
      },
    });
    pending.catch(() => undefined);
    await vi.waitFor(() => expect(requestSignal).toBeDefined());

    expect(switchTenant(qc, "t-new")).toBe(true);
    expect(requestSignal?.aborted).toBe(true);

    // A server response that ignores the abort still cannot repopulate the
    // cache under the new tenant.
    resolveLate({ id: "issue-old", title: "Previous tenant data" });
    await pending.catch(() => undefined);
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(qc.getQueryCache().find({ queryKey: ["issues", "ws-old", "detail"] })).toBeUndefined();
    expect(qc.getQueryData(["issues", "ws-old", "detail"])).toBeUndefined();
    expect(qc.getQueryCache().findAll()).toEqual([]);
  });

  it("keeps the API client's X-Tenant-ID in lockstep with the switch", () => {
    const client = new ApiClient("https://api.example.test");
    setApiInstance(client);
    client.setTenantId("t-old");
    const qc = new QueryClient();

    expect(switchTenant(qc, "t-new")).toBe(true);
    expect(client.getTenantId()).toBe("t-new");
    expect(switchTenant(qc, null)).toBe(true);
    expect(client.getTenantId()).toBeNull();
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
