import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../../test/i18n";

const mockApi = vi.hoisted(() => ({
  listMembers: vi.fn(),
  getProjectMembers: vi.fn(),
  addProjectMembers: vi.fn(),
  removeProjectMember: vi.fn(),
  updateProject: vi.fn(),
}));

const tenantWorkspaceApi = vi.hoisted(() => ({
  previewAccessConversion: vi.fn(),
  applyAccessConversion: vi.fn(),
}));

const tenantApi = vi.hoisted(() => ({
  listMine: vi.fn(),
}));

const auth = vi.hoisted(() => ({ user: { id: "u1" } as { id: string } | null }));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: unknown) => unknown) => {
    const state = { user: auth.user };
    return selector ? selector(state) : state;
  },
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: mockApi,
}));
vi.mock("@multica/core/tenant/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/api")>()),
  tenantWorkspaceApi,
  tenantApi,
}));

import type { Project } from "@multica/core/types";
import { ProjectMembersAccessControl } from "./project-members-access";

const BASE_PROJECT = {
  id: "p1",
  workspace_id: "ws1",
  title: "Plan",
  description: "",
  status: "planned",
  priority: "none",
  icon: null,
  created_at: "",
  updated_at: "",
  lead_type: "member",
  lead_id: "u1",
  visibility: "members",
  legacy_access: false,
} as unknown as Project;

function renderControl(project: Project) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ProjectMembersAccessControl project={project} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  auth.user = { id: "u1" };
  mockApi.listMembers.mockResolvedValue([
    { user_id: "u1", name: "Owner", email: "owner@test", role: "owner" },
    { user_id: "u2", name: "Bob", email: "bob@test", role: "member" },
    { user_id: "u3", name: "Carol", email: "carol@test", role: "member" },
  ]);
  mockApi.getProjectMembers.mockResolvedValue({
    members: [{ project_id: "p1", user_id: "u2", name: "Bob", email: "bob@test", avatar_url: null }],
    total: 1,
    manager_id: "u1",
  });
  mockApi.addProjectMembers.mockResolvedValue({
    members: [
      { project_id: "p1", user_id: "u2", name: "Bob", email: "bob@test", avatar_url: null },
      { project_id: "p1", user_id: "u3", name: "Carol", email: "carol@test", avatar_url: null },
    ],
    total: 2,
    manager_id: "u1",
  });
  mockApi.removeProjectMember.mockResolvedValue(undefined);
  tenantApi.listMine.mockResolvedValue({
    items: [
      { id: "t1", name: "Acme", status: "active", role: "admin", workspace_ids: ["ws1"], pending: false },
    ],
  });
  tenantWorkspaceApi.previewAccessConversion.mockResolvedValue({
    project_id: "p1",
    expected_hash: "hash-1",
    will_add: [{ user_id: "u2", name: "Bob", email: "bob@test" }],
    will_remove: [],
    self_grant_blocked: false,
  });
  tenantWorkspaceApi.applyAccessConversion.mockResolvedValue({ applied: true, project_id: "p1" });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ProjectMembersAccessControl", () => {
  it("lists members and adds other workspace members without offering the caller as a candidate", async () => {
    renderControl(BASE_PROJECT);
    fireEvent.click(screen.getByRole("button", { name: "Project access" }));
    expect(await screen.findByText("bob@test")).toBeInTheDocument();
    expect(screen.getByText(/You cannot add yourself as a project member/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("combobox"));
    expect(screen.queryByRole("option", { name: /Owner/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Bob/ })).not.toBeInTheDocument();
    const carol = await screen.findByRole("option", { name: /Carol/ });
    fireEvent.click(carol);
    fireEvent.click(screen.getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(mockApi.addProjectMembers).toHaveBeenCalledWith("p1", ["u3"]));

    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(mockApi.removeProjectMember).toHaveBeenCalledWith("p1", "u2"));
  });

  it("hides member management for workspace members who do not manage the project", async () => {
    auth.user = { id: "u2" };
    mockApi.listMembers.mockResolvedValue([
      { user_id: "u1", name: "Owner", email: "owner@test", role: "owner" },
      { user_id: "u2", name: "Bob", email: "bob@test", role: "member" },
    ]);
    mockApi.getProjectMembers.mockResolvedValue({
      members: [{ project_id: "p1", user_id: "u2", name: "Bob", email: "bob@test", avatar_url: null }],
      total: 1,
      manager_id: "u1",
    });
    const project = { ...BASE_PROJECT, lead_type: null, lead_id: null } as unknown as Project;
    renderControl(project);
    fireEvent.click(screen.getByRole("button", { name: "Project access" }));
    expect(await screen.findByText("bob@test")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add member" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove" })).not.toBeInTheDocument();
  });

  it("shows the legacy access badge and lets a tenant admin preview and convert", async () => {
    const legacy = { ...BASE_PROJECT, visibility: "workspace", legacy_access: true } as unknown as Project;
    renderControl(legacy);
    expect(screen.getByRole("button", { name: "Project access" })).toHaveTextContent("Legacy access");
    fireEvent.click(screen.getByRole("button", { name: "Project access" }));
    expect(await screen.findByText(/still uses legacy workspace-wide access/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add member" })).not.toBeInTheDocument();

    fireEvent.click(await screen.findByRole("button", { name: "Preview conversion" }));
    await waitFor(() =>
      expect(tenantWorkspaceApi.previewAccessConversion).toHaveBeenCalledWith("ws1", "p1"),
    );
    expect((await screen.findAllByText(/Bob/)).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button", { name: "Convert to members-only" }));
    await waitFor(() =>
      expect(tenantWorkspaceApi.applyAccessConversion).toHaveBeenCalledWith("ws1", "p1", "hash-1"),
    );
  });

  it("blocks conversion when the preview would add the caller", async () => {
    tenantWorkspaceApi.previewAccessConversion.mockResolvedValue({
      project_id: "p1",
      expected_hash: "hash-2",
      will_add: [{ user_id: "u1", name: "Owner", email: "owner@test" }],
      will_remove: [],
      self_grant_blocked: true,
    });
    const legacy = { ...BASE_PROJECT, visibility: "workspace", legacy_access: true } as unknown as Project;
    renderControl(legacy);
    fireEvent.click(screen.getByRole("button", { name: "Project access" }));
    fireEvent.click(await screen.findByRole("button", { name: "Preview conversion" }));
    expect(await screen.findByText(/would add you as a member/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Convert to members-only" })).toBeDisabled();
  });

  it("does not offer conversion to workspace members who are not tenant admins", async () => {
    tenantApi.listMine.mockResolvedValue({
      items: [
        { id: "t1", name: "Acme", status: "active", role: "member", workspace_ids: ["ws1"], pending: false },
      ],
    });
    const legacy = { ...BASE_PROJECT, visibility: "workspace", legacy_access: true } as unknown as Project;
    renderControl(legacy);
    fireEvent.click(screen.getByRole("button", { name: "Project access" }));
    expect(await screen.findByText(/still uses legacy workspace-wide access/i)).toBeInTheDocument();
    await waitFor(() => expect(tenantApi.listMine).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "Preview conversion" })).not.toBeInTheDocument();
  });
});
