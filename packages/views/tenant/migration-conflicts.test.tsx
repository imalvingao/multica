import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api/errors";
import { MigrationReportSchema, type MigrationReport } from "@multica/core/tenant/schema";
import { renderWithI18n } from "../test/i18n";

const api = vi.hoisted(() => ({
  resolveMigrationConflicts: vi.fn(),
  previewAccessConversion: vi.fn(),
  applyAccessConversion: vi.fn(),
}));

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("sonner", () => ({ toast }));

vi.mock("@multica/core/tenant/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/api")>()),
  tenantApi: api,
  tenantWorkspaceApi: api,
  platformApi: api,
}));

import { MigrationConflictsPanel } from "./migration-conflicts";

function makeReport(conflicts: Record<string, unknown>[]): MigrationReport {
  return MigrationReportSchema.parse({
    tenant_id: "t1",
    readiness: { ready_for_tenant_mode: false, blockers: [] },
    conflicts,
    pending_project_count: 0,
    pending_guest_count: 0,
  });
}

function renderPanel(report: MigrationReport) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <MigrationConflictsPanel tenantId="t1" report={report} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  api.resolveMigrationConflicts.mockImplementation(async (_tenantId: string, items: { conflict_id: string }[]) => ({
    items: items.map((item) => ({ conflict_id: item.conflict_id, status: "resolved" })),
  }));
  api.previewAccessConversion.mockResolvedValue({
    project_id: "p3",
    expected_hash: "hash-project-3",
    will_add: [],
    will_remove: [],
    self_grant_blocked: false,
  });
  api.applyAccessConversion.mockResolvedValue({ applied: true });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("MigrationConflictsPanel", () => {
  it("submits backend-accepted decisions for a mixed conflict list", async () => {
    const report = makeReport([
      {
        id: "guest:g1:ws1",
        type: "guest_membership",
        status: "pending_confirmation",
        hash: "hash-guest",
        user_id: "g1",
        user_name: "Guest One",
        workspace_id: "ws1",
        workspace_name: "HQ",
      },
      {
        id: "project-workspace:p1",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project",
        object_type: "project",
        object_id: "p1",
        project_id: "p1",
        project_title: "Alpha Project",
        workspace_id: "ws1",
        workspace_name: "HQ",
        self_grant_blocked: false,
      },
      {
        id: "agent-private:a1",
        type: "private_agent_scope",
        status: "pending_confirmation",
        hash: "hash-agent-private",
        object_type: "agent",
        object_id: "a1",
        workspace_id: "ws1",
        workspace_name: "HQ",
        impact: "behavior_unchanged_but_flagged",
      },
      {
        id: "agent-targets:a2",
        type: "agent_member_targets",
        status: "pending_confirmation",
        hash: "hash-agent-targets",
        object_type: "agent",
        object_id: "a2",
        workspace_id: "ws1",
        workspace_name: "HQ",
        impact: "behavior_unchanged_but_flagged",
      },
    ]);
    renderPanel(report);

    expect(screen.getByText("Restricted guest")).toBeInTheDocument();
    expect(screen.getByText("Legacy project visibility")).toBeInTheDocument();
    expect(screen.getByText("Private agent scope")).toBeInTheDocument();
    expect(screen.getByText("Agent member targets")).toBeInTheDocument();
    expect(screen.getAllByText("Only keeping legacy access is supported for this conflict type.")).toHaveLength(2);

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));

    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "guest:g1:ws1", decision: "promote_member", expected_hash: "hash-guest" },
        { conflict_id: "project-workspace:p1", decision: "convert_project", expected_hash: "hash-project" },
        { conflict_id: "agent-private:a1", decision: "keep_legacy", expected_hash: "hash-agent-private" },
        { conflict_id: "agent-targets:a2", decision: "keep_legacy", expected_hash: "hash-agent-targets" },
      ]);
    });
    expect(toast.success).toHaveBeenCalledWith("Migration decisions saved.");
  });

  it("warns about self-grant blocks and defaults blocked project conflicts to keep_legacy", async () => {
    const report = makeReport([
      {
        id: "project-workspace:p2",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project-2",
        object_type: "project",
        object_id: "p2",
        project_id: "p2",
        project_title: "Blocked Project",
        workspace_id: "ws1",
        workspace_name: "HQ",
        self_grant_blocked: true,
        supported_decisions: ["convert_project", "keep_legacy"],
      },
    ]);
    renderPanel(report);

    expect(screen.getByText(/another enterprise administrator/i)).toBeInTheDocument();
    expect(screen.getByText("Keep legacy access")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));

    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "project-workspace:p2", decision: "keep_legacy", expected_hash: "hash-project-2" },
      ]);
    });
  });

  it("switches a project conflict to keep_legacy when the preview reports a self-grant block", async () => {
    api.previewAccessConversion.mockResolvedValue({
      project_id: "p3",
      expected_hash: "hash-project-3",
      will_add: [{ user_id: "u1", name: "Current Admin" }],
      will_remove: [],
      self_grant_blocked: true,
    });
    const report = makeReport([
      {
        id: "project-workspace:p3",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project-3",
        object_type: "project",
        object_id: "p3",
        project_id: "p3",
        project_title: "Preview Blocked Project",
        workspace_id: "ws1",
        workspace_name: "HQ",
        self_grant_blocked: false,
      },
    ]);
    renderPanel(report);

    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/cannot be run by your own account/i)).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
    expect(screen.getByText(/cannot be run by your own account/i)).toBeInTheDocument();
    expect(
      screen.getByText("Keep legacy access", { selector: '[data-slot="select-value"]' }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));
    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "project-workspace:p3", decision: "keep_legacy", expected_hash: "hash-project-3" },
      ]);
    });
  });

  it("respects supported_decisions and never submits convert_project for agent conflicts", async () => {
    const report = makeReport([
      {
        id: "project-workspace:p4",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project-4",
        object_type: "project",
        object_id: "p4",
        project_id: "p4",
        project_title: "Legacy Only Project",
        workspace_id: "ws1",
        supported_decisions: ["keep_legacy"],
      },
      {
        id: "agent-private:a4",
        type: "private_agent_scope",
        status: "pending_confirmation",
        hash: "hash-agent-4",
        object_type: "agent",
        object_id: "a4",
        workspace_id: "ws1",
        supported_decisions: ["convert_project", "keep_legacy"],
      },
    ]);
    renderPanel(report);

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));
    await waitFor(() => {
      expect(api.resolveMigrationConflicts).toHaveBeenCalledWith("t1", [
        { conflict_id: "project-workspace:p4", decision: "keep_legacy", expected_hash: "hash-project-4" },
        { conflict_id: "agent-private:a4", decision: "keep_legacy", expected_hash: "hash-agent-4" },
      ]);
    });
  });

  it("shows every failed item with a readable reason", async () => {
    api.resolveMigrationConflicts.mockResolvedValue({
      items: [
        { conflict_id: "guest:g1:ws1", status: "error", code: "validation_failed" },
        { conflict_id: "project-workspace:p1", status: "error", code: "self_grant_forbidden" },
      ],
    });
    const report = makeReport([
      {
        id: "guest:g1:ws1",
        type: "guest_membership",
        status: "pending_confirmation",
        hash: "hash-guest",
        user_id: "g1",
        user_name: "Guest One",
      },
      {
        id: "project-workspace:p1",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project",
        object_type: "project",
        object_id: "p1",
        project_id: "p1",
        project_title: "Alpha Project",
        workspace_id: "ws1",
      },
    ]);
    renderPanel(report);

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));

    const title = await screen.findByText("Some decisions could not be saved");
    const alert = title.closest('[role="alert"]') as HTMLElement;
    expect(alert).not.toBeNull();
    expect(within(alert).getByText("Guest One")).toBeInTheDocument();
    expect(within(alert).getByText("Please check the information you entered.")).toBeInTheDocument();
    expect(within(alert).getByText("Alpha Project")).toBeInTheDocument();
    expect(
      within(alert).getByText("You cannot grant or approve access for yourself. Ask another administrator."),
    ).toBeInTheDocument();
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(toast.error.mock.calls[0]?.[0]).toContain("Guest One");
    expect(toast.error.mock.calls[0]?.[0]).toContain("Alpha Project");
  });

  it("keeps all failure reasons visible when the resolve endpoint responds with 422", async () => {
    api.resolveMigrationConflicts.mockRejectedValue(
      new ApiError("validation failed", 422, "Unprocessable Entity", {
        items: [
          { conflict_id: "guest:g1:ws1", status: "error", code: "validation_failed" },
          { conflict_id: "project-workspace:p1", status: "error", code: "self_grant_forbidden" },
        ],
        results: [
          { conflict_id: "guest:g1:ws1", status: "error", code: "validation_failed" },
          { conflict_id: "project-workspace:p1", status: "error", code: "self_grant_forbidden" },
        ],
      }),
    );
    const report = makeReport([
      {
        id: "guest:g1:ws1",
        type: "guest_membership",
        status: "pending_confirmation",
        hash: "hash-guest",
        user_id: "g1",
        user_name: "Guest One",
      },
      {
        id: "project-workspace:p1",
        type: "legacy_project_visibility",
        status: "pending_confirmation",
        hash: "hash-project",
        object_type: "project",
        object_id: "p1",
        project_id: "p1",
        project_title: "Alpha Project",
        workspace_id: "ws1",
      },
    ]);
    renderPanel(report);

    fireEvent.click(screen.getByRole("button", { name: "Apply decisions" }));

    expect(await screen.findByText("Some decisions could not be saved")).toBeInTheDocument();
    expect(screen.getByText("Please check the information you entered.")).toBeInTheDocument();
    expect(
      screen.getByText("You cannot grant or approve access for yourself. Ask another administrator."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Request failed. Please try again.")).not.toBeInTheDocument();
  });
});
