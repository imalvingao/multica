import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { configStore } from "@multica/core/config";
import { RESOURCES } from "@multica/views/locales";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";

const api = vi.hoisted(() => ({
  listMine: vi.fn(),
  getTenant: vi.fn(),
  getMigrationReport: vi.fn(),
  getDirectory: vi.fn(),
  listMembers: vi.fn(),
  listInvitations: vi.fn(),
  listWorkspaces: vi.fn(),
  listAgents: vi.fn(),
  listAudit: vi.fn(),
  getMe: vi.fn(),
  listTenants: vi.fn(),
  createTenant: vi.fn(),
}));

const auth = vi.hoisted(() => ({
  state: { user: null as { id: string; name: string; email: string } | null, isLoading: false },
}));

vi.mock("@multica/core/auth", () => {
  const state = auth.state;
  return {
    useAuthStore: Object.assign(
      (selector?: (s: unknown) => unknown) => (selector ? selector(state) : state),
      { getState: () => state },
    ),
  };
});

vi.mock("@multica/core/tenant/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/tenant/api")>();
  return {
    ...actual,
    tenantApi: {
      ...actual.tenantApi,
      listMine: api.listMine,
      getTenant: api.getTenant,
      getMigrationReport: api.getMigrationReport,
      getDirectory: api.getDirectory,
      listMembers: api.listMembers,
      listInvitations: api.listInvitations,
      listWorkspaces: api.listWorkspaces,
      listAgents: api.listAgents,
      listAudit: api.listAudit,
    },
    platformApi: {
      ...actual.platformApi,
      getMe: api.getMe,
      listTenants: api.listTenants,
      createTenant: api.createTenant,
    },
  };
});

import { TenantOverlayContent } from "./tenant-overlay";

const nav: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  forward: vi.fn(),
  canGoBack: () => false,
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  hash: "",
};

function renderOverlay(overlay: { type: "tenants"; path: string }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: RESOURCES.en }}>
        <NavigationProvider value={nav}>
          <TenantOverlayContent overlay={overlay} />
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  auth.state.user = { id: "u1", name: "Test User", email: "u@example.com" };
  auth.state.isLoading = false;
  configStore.getState().setTenantConfig({ tenant_mode: "tenant", onboarding_enabled: true });
  api.getMe.mockResolvedValue({ is_platform_admin: true, user_id: "u1", granted_at: null });
  api.listTenants.mockResolvedValue({
    items: [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        source: "platform",
        contact_name: null,
        contact_email: null,
        contact_phone: null,
        created_at: "2026-01-01T00:00:00Z",
        activated_at: null,
        member_count: 1,
        workspace_count: 1,
        admin_count: 1,
        pending_admin_invitation_count: 0,
        admin_state: "ok",
        ready_to_activate: false,
      },
    ],
    next_cursor: null,
  });
  api.listMine.mockResolvedValue({
    items: [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "admin",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ],
  });
  api.getTenant.mockResolvedValue({
    id: "t1",
    name: "Acme",
    status: "active",
    source: "platform",
    contact_name: "Ada",
    contact_email: "ada@example.com",
    contact_phone: null,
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
    workspaces: [{ id: "ws1", name: "HQ", slug: "hq", role: "admin", join_state: "joined" }],
  });
  api.getMigrationReport.mockResolvedValue({ pending_project_count: 0 });
  api.getDirectory.mockResolvedValue({ items: [] });
  api.listMembers.mockResolvedValue({ items: [], restricted_items: [] });
  api.listInvitations.mockResolvedValue({ items: [] });
  api.listWorkspaces.mockResolvedValue({ items: [] });
  api.listAgents.mockResolvedValue({
    items: [],
    pending_scope_change_count: 0,
    pending_transfer_count: 0,
  });
  api.listAudit.mockResolvedValue({ items: [], next_cursor: null });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("TenantOverlayContent entries", () => {
  it("renders the platform console for platform administrators", async () => {
    renderOverlay({ type: "tenants", path: "/platform/tenants" });
    expect(await screen.findByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("Platform console")).toBeInTheDocument();
  });

  it("shows an explicit denial for signed-in users who are not platform administrators", async () => {
    api.getMe.mockResolvedValue({ is_platform_admin: false, user_id: "u1", granted_at: null });
    renderOverlay({ type: "tenants", path: "/platform/tenants" });
    expect(
      await screen.findByText("Platform administrators only"),
    ).toBeInTheDocument();
    expect(screen.queryByText("Acme")).not.toBeInTheDocument();
  });

  it("renders the enterprise console home for tenant members", async () => {
    renderOverlay({ type: "tenants", path: "/tenants" });
    expect(await screen.findByText("Acme")).toBeInTheDocument();
    expect(api.listMine).toHaveBeenCalled();
  });

  it("renders a tenant overview for a member of that tenant", async () => {
    renderOverlay({ type: "tenants", path: "/tenants/t1" });
    expect(await screen.findByText("Company information")).toBeInTheDocument();
    expect(screen.getAllByText("Acme").length).toBeGreaterThan(0);
  });

  it("shows an explicit forbidden state when the user does not belong to the tenant", async () => {
    api.listMine.mockResolvedValue({ items: [] });
    renderOverlay({ type: "tenants", path: "/tenants/t-other" });
    expect(
      await screen.findByText("No access to this enterprise"),
    ).toBeInTheDocument();
    expect(screen.queryByText("Company information")).not.toBeInTheDocument();
  });
});
