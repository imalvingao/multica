import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../test/i18n";

const api = vi.hoisted(() => ({
  getMe: vi.fn(),
  listTenants: vi.fn(),
  createTenant: vi.fn(),
  listContentWorkspaces: vi.fn(),
  listTenantContentAgents: vi.fn(),
  listPersonalAgents: vi.fn(),
  searchContent: vi.fn(),
}));

const auth = vi.hoisted(() => ({ user: { id: "u1", name: "Admin", email: "a@example.com" } as { id: string } | null }));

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
  platformApi: api,
}));

import {
  PlatformContentPage,
  PlatformGate,
  PlatformTenantsPage,
} from "./index";

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  auth.user = { id: "u1" };
  api.getMe.mockResolvedValue({ is_platform_admin: true });
  api.listTenants.mockResolvedValue({ items: [], next_cursor: null });
  api.createTenant.mockResolvedValue({ tenant: { id: "t1", name: "Acme" } });
  api.listContentWorkspaces.mockResolvedValue({ items: [], next_cursor: null });
  api.listTenantContentAgents.mockResolvedValue({ items: [], next_cursor: null });
  api.listPersonalAgents.mockResolvedValue({ items: [], next_cursor: null });
  api.searchContent.mockResolvedValue({ items: [], next_cursor: null });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("PlatformGate", () => {
  it("rejects signed-in users who are not platform administrators", async () => {
    api.getMe.mockResolvedValue({ is_platform_admin: false });
    wrap(<PlatformGate><div>secret console</div></PlatformGate>);
    expect(await screen.findByText("Platform administrators only")).toBeInTheDocument();
    expect(screen.queryByText("secret console")).not.toBeInTheDocument();
  });

  it("renders children for platform administrators", async () => {
    wrap(<PlatformGate><div>secret console</div></PlatformGate>);
    expect(await screen.findByText("secret console")).toBeInTheDocument();
  });
});

describe("PlatformTenantsPage", () => {
  it("lists tenants and creates one with an administrator email", async () => {
    api.listTenants.mockResolvedValue({
      items: [
        {
          id: "t1",
          name: "Acme",
          status: "active",
          admin_state: "ok",
          created_at: "2026-01-01T00:00:00Z",
        },
        {
          id: "t2",
          name: "Beta",
          status: "pending_admin",
          admin_state: "missing",
          created_at: "2026-01-02T00:00:00Z",
        },
      ],
      next_cursor: null,
    });
    wrap(<PlatformTenantsPage />);
    expect(await screen.findByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("Beta")).toBeInTheDocument();
    expect(screen.getByText("Pending admin")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Create enterprise/i }));
    fireEvent.change(screen.getByLabelText("Enterprise name"), { target: { value: "Gamma" } });
    fireEvent.change(screen.getByLabelText("Administrator email"), {
      target: { value: "admin@gamma.test" },
    });
    fireEvent.click(screen.getAllByRole("button", { name: /^Create$/i }).at(-1)!);
    await waitFor(() => {
      expect(api.createTenant).toHaveBeenCalledWith({
        name: "Gamma",
        admin_email: "admin@gamma.test",
        activate: false,
      });
    });
  });
});

describe("PlatformContentPage", () => {
  it("renders an audited read-only viewer with no mutation controls", async () => {
    api.listContentWorkspaces.mockResolvedValue({
      items: [{ id: "ws1", name: "HQ", slug: "hq", member_count: 3 }],
      next_cursor: null,
    });
    wrap(<PlatformContentPage tenantId="t1" />);
    expect(await screen.findByText(/Read-only view/i)).toBeInTheDocument();
    expect(await screen.findByText("HQ")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /delete|edit|save/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: /password|credential|secret/i })).not.toBeInTheDocument();
  });
});
