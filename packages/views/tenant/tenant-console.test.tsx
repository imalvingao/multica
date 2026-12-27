import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { configStore } from "@multica/core/config";
import {
  getCurrentTenantId,
  resetTenantContextForTests,
  setCurrentTenantId,
} from "@multica/core/tenant/store";
import { renderWithI18n } from "../test/i18n";

const api = vi.hoisted(() => ({
  listMine: vi.fn(),
  getTenant: vi.fn(),
  listMembers: vi.fn(),
  getMigrationReport: vi.fn(),
  resolveMigrationConflicts: vi.fn(),
  listWorkspaces: vi.fn(),
  listDirectory: vi.fn(),
  listJoinRequests: vi.fn(),
  createJoinRequest: vi.fn(),
  approveJoinRequest: vi.fn(),
  rejectJoinRequest: vi.fn(),
  listTenantAgents: vi.fn(),
  listScopeChangeRequests: vi.fn(),
  approveScopeChangeRequest: vi.fn(),
  rejectScopeChangeRequest: vi.fn(),
  listPendingTransfers: vi.fn(),
  listTransfers: vi.fn(),
  acceptTransfer: vi.fn(),
  rejectTransfer: vi.fn(),
  pause: vi.fn(),
  resume: vi.fn(),
}));

const auth = vi.hoisted(() => ({ user: { id: "u1" } as { id: string } | null }));

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: unknown) => unknown) => {
    const state = { user: auth.user, isLoading: false };
    return selector ? selector(state) : state;
  },
}));

vi.mock("@multica/core/tenant/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/api")>()),
  tenantApi: api,
  tenantWorkspaceApi: api,
  tenantAgentApi: api,
}));

import {
  TenantAgentsPage,
  TenantMembersPage,
  TenantOverviewPage,
  TenantWorkspacesPage,
  TenantsHomePage,
} from "./index";

const DETAIL = {
  id: "t1",
  name: "Acme",
  status: "active",
  source: "platform",
  contact_name: "Ada",
  contact_email: "ada@acme.test",
  contact_phone: "+1555",
  contact_title: null,
  application_note: null,
  review_note: null,
  reviewed_by: null,
  reviewed_at: null,
  submitted_at: null,
  activated_at: null,
  suspended_at: null,
  suspend_reason: null,
  authz_version: 1,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  my_role: "admin",
  workspaces: [],
};

function renderPage(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  resetTenantContextForTests();
  auth.user = { id: "u1" };
  configStore.getState().setTenantConfig({
    tenant_mode: "tenant",
    onboarding_enabled: true,
  });
  api.listMine.mockResolvedValue({
    items: [
      { id: "t1", name: "Acme", status: "active", role: "admin", workspace_ids: ["ws1"], pending: false },
      { id: "t2", name: "Beta", status: "pending_admin", role: "member", workspace_ids: [], pending: true },
    ],
  });
  api.getTenant.mockResolvedValue(DETAIL);
  api.listMembers.mockResolvedValue({ items: [], restricted_items: [] });
  api.getMigrationReport.mockResolvedValue({
    tenant_id: "t1",
    readiness: { ready_for_tenant_mode: false, blockers: [] },
    conflicts: [],
    pending_project_count: 0,
    pending_guest_count: 0,
  });
  api.resolveMigrationConflicts.mockResolvedValue({ items: [{ conflict_id: "c1", status: "resolved" }] });
  api.listWorkspaces.mockResolvedValue([]);
  api.listDirectory.mockResolvedValue([]);
  api.listJoinRequests.mockResolvedValue([]);
  api.createJoinRequest.mockResolvedValue({ id: "jr1", status: "pending" });
  api.approveJoinRequest.mockResolvedValue({ id: "jr1", status: "approved" });
  api.rejectJoinRequest.mockResolvedValue({ id: "jr1", status: "rejected" });
  api.listTenantAgents.mockResolvedValue({
    items: [],
    pending_scope_change_count: 0,
    pending_transfer_count: 0,
  });
  api.listScopeChangeRequests.mockResolvedValue([]);
  api.listPendingTransfers.mockResolvedValue([]);
  api.listTransfers.mockResolvedValue([]);
  api.approveScopeChangeRequest.mockResolvedValue({ id: "scr1", status: "approved" });
  api.rejectScopeChangeRequest.mockResolvedValue({ id: "scr1", status: "rejected" });
  api.acceptTransfer.mockResolvedValue({ id: "tr1", status: "accepted" });
  api.rejectTransfer.mockResolvedValue({ id: "tr1", status: "rejected" });
  api.pause.mockResolvedValue({ id: "a1", lifecycle_status: "suspended" });
  api.resume.mockResolvedValue({ id: "a1", lifecycle_status: "active" });
});

afterEach(() => {
  cleanup();
  resetTenantContextForTests();
  vi.clearAllMocks();
});

describe("TenantsHomePage", () => {
  it("lists the caller's enterprises and links to the tenant console", async () => {
    renderPage(<TenantsHomePage />);
    expect(await screen.findByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("Beta")).toBeInTheDocument();
    expect(screen.getByText("Pending admin")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Apply for an enterprise" }).getAttribute("href"),
    ).toBe("/apply");
  });
});

describe("TenantConsoleShell", () => {
  it("shows admin navigation for tenant administrators", async () => {
    renderPage(<TenantOverviewPage tenantId="t1" />);
    expect(await screen.findByText("Enterprise overview")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Members" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Migration" })).toBeInTheDocument();
  });

  it("hides admin-only navigation from members and denies direct access", async () => {
    api.listMine.mockResolvedValue({
      items: [{ id: "t1", name: "Acme", status: "active", role: "member", workspace_ids: ["ws1"], pending: false }],
    });
    api.getTenant.mockResolvedValue({ ...DETAIL, my_role: "member" });
    renderPage(<TenantMembersPage tenantId="t1" />);
    expect(await screen.findByText("No access to this enterprise")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Members" })).not.toBeInTheDocument();
  });

  it("denies access to tenants the caller does not belong to", async () => {
    renderPage(<TenantOverviewPage tenantId="t-unknown" />);
    expect(await screen.findByText("No access to this enterprise")).toBeInTheDocument();
  });

  it("shows a suspended enterprise banner", async () => {
    api.getTenant.mockResolvedValue({ ...DETAIL, status: "suspended", suspend_reason: "Non-payment" });
    renderPage(<TenantOverviewPage tenantId="t1" />);
    expect(await screen.findByText(/This enterprise is suspended/i)).toBeInTheDocument();
  });

  it("syncs a direct console URL tenant over a stale tenant context", async () => {
    setCurrentTenantId("t2");
    renderPage(<TenantOverviewPage tenantId="t1" />);
    expect(await screen.findByText("Enterprise overview")).toBeInTheDocument();
    expect(getCurrentTenantId()).toBe("t1");
  });

  it("does not switch the tenant context for a tenant the caller does not belong to", async () => {
    setCurrentTenantId("t2");
    renderPage(<TenantOverviewPage tenantId="t-unknown" />);
    expect(await screen.findByText("No access to this enterprise")).toBeInTheDocument();
    expect(getCurrentTenantId()).toBe("t2");
  });
});

describe("TenantMembersPage", () => {
  it("promotes or keeps restricted guests through migration conflict resolution", async () => {
    api.getMigrationReport.mockResolvedValue({
      tenant_id: "t1",
      readiness: { ready_for_tenant_mode: false, blockers: [] },
      conflicts: [
        {
          id: "c1",
          type: "guest_membership",
          status: "pending_confirmation",
          hash: "hash-1",
          user_id: "guest-1",
          user_name: "Guest One",
        },
        {
          id: "c2",
          type: "guest_membership",
          status: "pending_confirmation",
          hash: "hash-2",
          user_id: "guest-2",
          user_name: "Guest Two",
        },
      ],
      pending_project_count: 0,
      pending_guest_count: 2,
    });
    api.listMembers.mockResolvedValue({
      items: [
        { user_id: "u1", name: "Admin", email: "a@acme.test", role: "admin", status: "active" },
      ],
      restricted_items: [
        { user_id: "guest-1", name: "Guest One", email: "g1@acme.test", role: "guest", status: "restricted" },
        { user_id: "guest-2", name: "Guest Two", email: "g2@acme.test", role: "guest", status: "restricted" },
      ],
    });

    renderPage(<TenantMembersPage tenantId="t1" />);
    expect(await screen.findByText("Admin")).toBeInTheDocument();
    fireEvent.click(screen.getByText("Show restricted guests"));
    expect(await screen.findByText("Guest One")).toBeInTheDocument();

    const promoteButtons = screen.getAllByRole("button", { name: "Promote" });
    fireEvent.click(promoteButtons[0]!);
    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "c1", decision: "promote_member", expected_hash: "hash-1" },
      ]);
    });

    const keepButtons = screen.getAllByRole("button", { name: "Keep restricted" });
    fireEvent.click(keepButtons[1]!);
    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "c2", decision: "keep_guest", expected_hash: "hash-2" },
      ]);
    });
  });
});

describe("TenantWorkspacesPage", () => {
  it("lets a member request to join an unjoined workspace", async () => {
    api.getTenant.mockResolvedValue({ ...DETAIL, my_role: "member" });
    api.listMine.mockResolvedValue({
      items: [{ id: "t1", name: "Acme", status: "active", role: "member", workspace_ids: [], pending: false }],
    });
    api.listWorkspaces.mockResolvedValue([
      { id: "ws1", name: "HQ", slug: "hq", member_count: 0, role: null, join_state: null },
    ]);
    renderPage(<TenantWorkspacesPage tenantId="t1" />);
    expect(await screen.findByText("HQ")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Request to join" }));
    fireEvent.change(screen.getByLabelText("Message (optional)"), { target: { value: "Please add me" } });
    fireEvent.click(screen.getByRole("button", { name: "Request to join" }));
    await waitFor(() => {
      expect(api.createJoinRequest).toHaveBeenCalledWith("ws1", { message: "Please add me" });
    });
  });

  it("lets a tenant administrator approve pending join requests", async () => {
    api.listWorkspaces.mockResolvedValue([
      { id: "ws1", name: "HQ", slug: "hq", member_count: 2, role: null, join_state: null },
    ]);
    api.listJoinRequests.mockResolvedValue([
      {
        id: "jr1",
        tenant_id: "t1",
        workspace_id: "ws1",
        user_id: "u2",
        name: "Bob",
        email: "bob@acme.test",
        message: "Hi",
        status: "pending",
      },
    ]);
    renderPage(<TenantWorkspacesPage tenantId="t1" />);
    expect(await screen.findByText("HQ")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Join requests" }));
    expect(await screen.findByText("Bob")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(api.approveJoinRequest).toHaveBeenCalledWith("ws1", "jr1"));
  });
});

describe("TenantAgentsPage", () => {
  it("approves scope-change requests and pauses active agents", async () => {
    api.listTenantAgents.mockResolvedValue({
      items: [
        {
          id: "a1",
          name: "Helper",
          description: null,
          scope_type: "workspace",
          scope_id: "ws1",
          lifecycle_status: "active",
          manager_user_id: "u1",
          created_at: "2026-01-01T00:00:00Z",
        },
      ],
      pending_scope_change_count: 2,
      pending_transfer_count: 0,
    });
    api.listScopeChangeRequests.mockResolvedValue([
      {
        id: "scr1",
        tenant_id: "t1",
        agent_id: "a1",
        agent_name: "Helper",
        from_scope_type: "workspace",
        from_scope_id: "ws1",
        to_scope_type: "project",
        to_scope_id: "p1",
        requested_by: "u2",
        requester_name: "Bob",
        reason: "Move to project",
        status: "pending",
        can_decide: true,
        self_request: false,
      },
      {
        id: "scr2",
        tenant_id: "t1",
        agent_id: "a1",
        agent_name: "Helper",
        from_scope_type: "workspace",
        from_scope_id: "ws1",
        to_scope_type: "tenant",
        to_scope_id: "t1",
        requested_by: "u1",
        requester_name: "Admin",
        reason: "Self",
        status: "pending",
        can_decide: true,
        self_request: true,
      },
    ]);
    renderPage(<TenantAgentsPage tenantId="t1" />);
    expect((await screen.findAllByText("Helper")).length).toBeGreaterThan(0);
    const approveButtons = screen.getAllByRole("button", { name: "Approve" });
    expect(approveButtons[1]).toBeDisabled();
    fireEvent.click(approveButtons[0]!);
    await waitFor(() =>
      expect(api.approveScopeChangeRequest).toHaveBeenCalledWith("a1", "scr1"),
    );

    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Maintenance" } });
    fireEvent.click(screen.getAllByRole("button", { name: "Pause" }).at(-1)!);
    await waitFor(() =>
      expect(api.pause).toHaveBeenCalledWith("a1", { reason: "Maintenance" }),
    );
  });

  it("accepts pending personal-agent transfers assigned to the caller", async () => {
    api.listTenantAgents.mockResolvedValue({
      items: [
        {
          id: "a1",
          name: "Personal Bot",
          description: null,
          scope_type: "personal",
          scope_id: "u2",
          lifecycle_status: "paused_pending_transfer",
          manager_user_id: "u1",
          created_at: "2026-01-01T00:00:00Z",
        },
      ],
      pending_scope_change_count: 0,
      pending_transfer_count: 1,
    });
    api.listTransfers.mockResolvedValue([
      {
        id: "tr1",
        tenant_id: "t1",
        agent_id: "a1",
        agent_name: "Personal Bot",
        from_user_id: "u2",
        from_user_name: "Bob",
        to_user_id: "u1",
        to_user_name: "Admin",
        requested_by: "u2",
        status: "pending",
        can_accept: true,
      },
    ]);
    renderPage(<TenantAgentsPage tenantId="t1" />);
    expect((await screen.findAllByText("Personal Bot")).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button", { name: "Accept transfer" }));
    await waitFor(() => expect(api.acceptTransfer).toHaveBeenCalledWith("a1", "tr1"));
  });
});
