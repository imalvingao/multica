// @vitest-environment jsdom
// Live HTTP UI integration against the real T-04a collabv1 handler.
// Opt in with COLLAB_LIVE_URL (platform directory endpoints are stubbed).
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { setCurrentTenantId } from "@multica/core/tenant/store";
import { collabApi } from "@multica/core/collab/t04/api";
import type { CollabScope } from "@multica/core/collab/t04/schema";
import { renderWithI18n } from "../../test/i18n";
import { CollabOrgDetailPage, CollabRequirementRolesPage } from "./index";

vi.mock("../../navigation/context", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    openInNewTab: undefined,
    getShareableUrl: (href: string) => href,
    prefetch: undefined,
  }),
}));

const LIVE_URL = process.env.COLLAB_LIVE_URL;
const realFetch = globalThis.fetch.bind(globalThis);
const TENANT = "00000000-0000-4000-8000-000000000001";
const WS = "00000000-0000-4000-8000-000000000010";
const ADMIN = "00000000-0000-4000-8000-000000000030";
const MEMBER = "00000000-0000-4000-8000-000000000031";
const LEAD = "00000000-0000-4000-8000-000000000033";
const REQ = "00000000-0000-4000-8000-000000000100";

const workspaceScope: CollabScope = { kind: "workspace", tenant_id: TENANT, workspace_id: WS, project_id: null };

const people = [
  { id: "m-1", workspace_id: WS, user_id: ADMIN, name: "Admin", email: "admin@example.test", avatar_url: null, role: "admin", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
  { id: "m-2", workspace_id: WS, user_id: MEMBER, name: "Member", email: "member@example.test", avatar_url: null, role: "member", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
  { id: "m-3", workspace_id: WS, user_id: LEAD, name: "Lead", email: "lead@example.test", avatar_url: null, role: "member", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
];

let liveUser = ADMIN;

function jsonResponse(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

function renderPage(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">{ui}</WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
}

describe.skipIf(!LIVE_URL)("collab live T-04a UI integration", () => {
  let client: ApiClient;

  beforeAll(() => {
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      const raw =
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const url = new URL(raw, "http://collab.test");
      if (url.pathname.startsWith("/api/collab/v1/")) {
        const headers = new Headers(init?.headers);
        headers.set("X-Test-User", liveUser);
        return realFetch(new URL(url.pathname + url.search, LIVE_URL!), { ...init, headers });
      }
      if (url.pathname === "/api/workspaces") {
        return jsonResponse([
          {
            id: WS,
            name: "Main",
            slug: "acme",
            description: null,
            context: null,
            settings: {},
            repos: [],
            issue_prefix: "MAI",
            avatar_url: null,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          },
        ]);
      }
      if (url.pathname === `/api/workspaces/${WS}/members`) {
        return jsonResponse(people);
      }
      throw new Error(`Unexpected live UI fetch: ${url.pathname}`);
    });
    client = new ApiClient("http://collab.test");
    client.setToken("live-test-token");
    client.setTenantId(TENANT);
    setApiInstance(client);
    setCurrentTenantId(TENANT);
    liveUser = ADMIN;
  });

  afterEach(() => {
    cleanup();
  });

  afterAll(() => {
    vi.unstubAllGlobals();
  });

  it("saves requirement nominations and resolves them via the real server", async () => {
    const user = userEvent.setup();
    renderPage(<CollabRequirementRolesPage requirementId={REQ} />);

    expect(await screen.findByText("Live contract requirement")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add role" }));
    await user.type(screen.getByRole("textbox", { name: "Role" }), "approver");
    await user.click(await screen.findByRole("checkbox", { name: "approver: Admin" }));
    await user.click(screen.getByRole("checkbox", { name: "approver: Member" }));
    await user.click(screen.getByRole("button", { name: "Save roles" }));

    await waitFor(() =>
      expect((screen.getByRole("button", { name: "Save roles" }) as HTMLButtonElement).disabled).toBe(true),
    );
    const saved = await collabApi.getNomination(REQ, "approver");
    expect(saved.data).toEqual({ role: "approver", users: [ADMIN, MEMBER], rev: 1 });

    await user.type(screen.getByRole("textbox", { name: "Stage" }), "S2");
    await user.type(screen.getByRole("textbox", { name: "Role to resolve" }), "approver");
    await user.click(screen.getByRole("button", { name: "Resolve" }));
    expect(await screen.findByText("Resolution result")).toBeInTheDocument();
    const result = within(screen.getByText("Resolution result").closest("div")!);
    expect(await result.findByText("Admin")).toBeInTheDocument();
    expect(result.getByText("Member")).toBeInTheDocument();
    expect(result.getByText("Requirement role")).toBeInTheDocument();
    expect(result.getByText("All must approve")).toBeInTheDocument();
  }, 20000);

  it("removes only the selected role row and updates the organization revision", async () => {
    liveUser = ADMIN;
    const org = await collabApi.createOrg({ name: "Live Role Org", scope: workspaceScope });
    const first = await collabApi.addMember(org.data.id, org.data.rev, {
      user: MEMBER, role: "reviewer", rank: 1, primary: true,
    });
    const beforeSecond = await collabApi.getOrg(org.data.id);
    await collabApi.addMember(org.data.id, beforeSecond.data.rev, {
      user: MEMBER, role: "approver", rank: 2, primary: false,
    });
    expect(first.data.user).toBe(MEMBER);

    const user = userEvent.setup();
    renderPage(<CollabOrgDetailPage orgId={org.data.id} />);
    expect(await screen.findByText("Live Role Org")).toBeInTheDocument();
    await waitFor(() => expect(screen.getAllByText("Member")).toHaveLength(2));

    const rows = screen.getAllByRole("row");
    const approverRow = rows.find((row) => within(row).queryByText("approver"));
    expect(approverRow).toBeTruthy();
    await user.click(within(approverRow!).getByRole("button", { name: "Remove" }));

    const dialog = within(screen.getByRole("dialog"));
    expect(
      await dialog.findByText("Remove Member from the approver role in this organization?"),
    ).toBeInTheDocument();
    await user.click(dialog.getByRole("button", { name: "Remove" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(screen.queryByText("approver")).toBeNull());
    expect(screen.getAllByText("reviewer").length).toBeGreaterThan(0);

    const remaining = await collabApi.listMembers(org.data.id);
    expect(remaining.items.map((row) => row.role)).toEqual(["reviewer"]);
    const finalOrg = await collabApi.getOrg(org.data.id);
    expect(finalOrg.data.state).toBe("active");
  }, 20000);
});
