import { act, render, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { configStore } from "@multica/core/config";
import { modelApiKeys } from "@multica/core/model-api";
import type { ModelApiAccess } from "./model-api-access";

const state = vi.hoisted(() => ({
  auth: { user: { id: "u1" } as { id: string } | null, isLoading: false },
  workspace: {
    id: "ws1",
    name: "Acme",
    tenant_id: "t1" as string | null,
    feature_flags: {},
  } as { id: string; name: string; tenant_id: string | null; feature_flags: Record<string, boolean> } | null,
  members: [{ user_id: "u1", role: "owner" }] as Array<{ user_id: string; role: string }>,
  tenants: [
    {
      id: "t1",
      name: "Acme",
      status: "active",
      role: "admin",
      workspace_ids: ["ws1"],
      pending: false,
    },
  ] as Array<{
    id: string;
    name: string;
    status: string;
    role: string | null;
    workspace_ids: string[];
    pending: boolean;
  }>,
  memberFn: vi.fn(),
  tenantsFn: vi.fn(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: typeof state.auth) => unknown) =>
    selector ? selector(state.auth) : state.auth,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => state.workspace,
}));

vi.mock("@multica/core/workspace/queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/workspace/queries")>()),
  memberListOptions: (wsId: string) => ({
    queryKey: ["test-members", wsId],
    queryFn: state.memberFn,
  }),
}));

vi.mock("@multica/core/tenant/queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/queries")>()),
  myTenantsOptions: () => ({
    queryKey: ["test-my-tenants"],
    queryFn: state.tenantsFn,
  }),
}));

import { useModelApiAccess } from "./model-api-access";

let latest: ModelApiAccess | null = null;

function Probe() {
  latest = useModelApiAccess();
  return <div data-testid="access">{latest.status}:{String(latest.canViewAny)}</div>;
}

function renderProbe(qc: QueryClient) {
  return render(
    <QueryClientProvider client={qc}>
      <Probe />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  latest = null;
  state.auth = { user: { id: "u1" }, isLoading: false };
  state.workspace = {
    id: "ws1",
    name: "Acme",
    tenant_id: "t1",
    feature_flags: {},
  };
  state.members = [{ user_id: "u1", role: "owner" }];
  state.tenants = [
    {
      id: "t1",
      name: "Acme",
      status: "active",
      role: "admin",
      workspace_ids: ["ws1"],
      pending: false,
    },
  ];
  state.memberFn = vi.fn(async () => state.members);
  state.tenantsFn = vi.fn(async () => state.tenants);
  configStore.getState().setTenantConfig({ tenant_mode: "dual" });
});

afterEach(() => {
  configStore.getState().setTenantConfig();
});

describe("useModelApiAccess", () => {
  it("stays hidden and sends no membership request in legacy tenant mode", async () => {
    configStore.getState().setTenantConfig({ tenant_mode: "legacy" });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    expect(latest).toMatchObject({
      status: "resolved",
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    });
    expect(state.memberFn).not.toHaveBeenCalled();
    expect(state.tenantsFn).not.toHaveBeenCalled();
  });

  it("reports loading until both the workspace role and tenant membership resolve", async () => {
    let resolveMembers!: (value: unknown) => void;
    let resolveTenants!: (value: unknown) => void;
    state.memberFn.mockReturnValue(
      new Promise((resolve) => {
        resolveMembers = resolve;
      }),
    );
    state.tenantsFn.mockReturnValue(
      new Promise((resolve) => {
        resolveTenants = resolve;
      }),
    );
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("loading"));
    expect(latest?.canViewAny).toBe(false);

    await act(async () => {
      resolveMembers([{ user_id: "u1", role: "owner" }]);
      resolveTenants([]);
      await Promise.resolve();
    });
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      tenantId: null,
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    });
  });

  it("resolves the tenant from workspace.tenant_id and exposes read capabilities", async () => {
    state.members = [{ user_id: "u1", role: "admin" }];
    state.tenants = [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "admin",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(state.memberFn).toHaveBeenCalledWith(expect.anything());
    expect(latest).toEqual({
      status: "resolved",
      userId: "u1",
      tenantId: "t1",
      workspaceId: "ws1",
      canViewTenant: true,
      canViewWorkspace: true,
      canViewAny: true,
    });
  });

  it("distinguishes a workspace admin who is only a tenant member", async () => {
    state.members = [{ user_id: "u1", role: "admin" }];
    state.tenants = [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "member",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      canViewTenant: false,
      canViewWorkspace: true,
      canViewAny: true,
    });
  });

  it("keeps workspace access for a tenant member who owns the workspace", async () => {
    state.members = [{ user_id: "u1", role: "owner" }];
    state.tenants = [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "member",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      tenantId: "t1",
      canViewTenant: false,
      canViewWorkspace: true,
      canViewAny: true,
    });
  });

  it("denies a tenant guest parsed as null even when the workspace role is owner or admin", async () => {
    state.members = [{ user_id: "u1", role: "admin" }];
    state.tenants = [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: null,
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    });
  });

  it("does not fall back to workspace_ids when workspace.tenant_id has no matching tenant", async () => {
    state.members = [{ user_id: "u1", role: "owner" }];
    state.workspace = {
      id: "ws1",
      name: "Acme",
      tenant_id: "t-missing",
      feature_flags: {},
    };
    state.tenants = [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "admin",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      tenantId: null,
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    });
  });

  it("matches the tenant through workspace_ids when the workspace has no tenant_id", async () => {
    state.workspace = {
      id: "ws1",
      name: "Acme",
      tenant_id: null,
      feature_flags: {},
    };
    state.tenants = [
      {
        id: "t2",
        name: "Other",
        status: "active",
        role: "admin",
        workspace_ids: ["ws-other"],
        pending: false,
      },
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "admin",
        workspace_ids: ["ws1"],
        pending: false,
      },
    ];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest?.tenantId).toBe("t1");
    expect(latest?.canViewTenant).toBe(true);
  });

  it("denies access for plain members, pending tenants, and missing auth", async () => {
    state.members = [{ user_id: "u1", role: "member" }];
    state.tenants = [{ ...state.tenants[0]!, role: "member" }];
    let qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const first = renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest?.canViewAny).toBe(false);
    expect(latest?.tenantId).toBe("t1");
    first.unmount();

    state.members = [{ user_id: "u1", role: "admin" }];
    state.tenants = [{ ...state.tenants[0]!, pending: true }];
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const second = renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest?.canViewAny).toBe(false);
    second.unmount();

    state.auth = { user: null, isLoading: false };
    state.memberFn.mockClear();
    state.tenantsFn.mockClear();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    expect(latest).toMatchObject({ status: "resolved", canViewAny: false });
    expect(state.memberFn).not.toHaveBeenCalled();
    expect(state.tenantsFn).not.toHaveBeenCalled();
  });

  it("fails closed without requesting configuration when capability reads fail", async () => {
    state.memberFn = vi.fn(async () => {
      throw new Error("members unavailable");
    });
    state.tenantsFn = vi.fn(async () => {
      throw new Error("tenants unavailable");
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.status).toBe("resolved"));
    expect(latest).toMatchObject({
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    });
  });

  it("keeps cached projections while another capability consumer stays mounted and clears them after the last unmounts", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const first = renderProbe(qc);
    const second = renderProbe(qc);
    await waitFor(() => expect(latest?.canViewAny).toBe(true));

    const key = modelApiKeys.tenant("u1", "t1");
    qc.setQueryData(key, { configured: true });
    first.unmount();
    expect(qc.getQueryData(key)).toEqual({ configured: true });

    second.unmount();
    expect(qc.getQueryData(key)).toBeUndefined();
  });

  it("clears cached tenant and workspace projections when access is revoked", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.canViewAny).toBe(true));

    const tenantKey = modelApiKeys.tenant("u1", "t1");
    const workspaceKey = modelApiKeys.workspace("u1", "t1", "ws1");
    qc.setQueryData(tenantKey, { configured: true });
    qc.setQueryData(workspaceKey, { configured: true });

    act(() => {
      qc.setQueryData(["test-members", "ws1"], [{ user_id: "u1", role: "member" }]);
      qc.setQueryData(["test-my-tenants"], [
        {
          id: "t1",
          name: "Acme",
          status: "active",
          role: "member",
          workspace_ids: ["ws1"],
          pending: false,
        },
      ]);
    });

    await waitFor(() => expect(latest?.canViewAny).toBe(false));
    await waitFor(() => expect(qc.getQueryData(tenantKey)).toBeUndefined());
    expect(qc.getQueryData(workspaceKey)).toBeUndefined();
  });

  it("drops model API cache when switching to another tenant identity", async () => {
    state.members = [{ user_id: "u1", role: "admin" }];
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderProbe(qc);
    await waitFor(() => expect(latest?.canViewTenant).toBe(true));

    const oldKey = modelApiKeys.tenant("u1", "t1");
    qc.setQueryData(oldKey, { configured: true });

    act(() => {
      qc.setQueryData(["test-my-tenants"], [
        {
          id: "t2",
          name: "Beta",
          status: "active",
          role: "admin",
          workspace_ids: ["ws1"],
          pending: false,
        },
      ]);
    });
    state.workspace = { ...state.workspace!, tenant_id: "t2" };
    await waitFor(() => expect(latest?.tenantId).toBe("t2"));
    await waitFor(() => expect(qc.getQueryData(oldKey)).toBeUndefined());
  });
});
