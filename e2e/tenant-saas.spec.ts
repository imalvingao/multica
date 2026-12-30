import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import {
  addProjectMember,
  addTenantMembership,
  addWorkspaceMember,
  assignTenantAdmin,
  createTenant,
  createTenantWorkspace,
  expectStatus,
  loginApi,
  markProjectLegacy,
  openAuthed,
  removeProjectMember,
  saveScreenshot,
  seedAgent,
  stampOnboardingCode,
  withDb,
} from "./tenant-helpers";

/**
 * Multi-tenant SaaS end-to-end flows (I74-198, design v1.1.1 C7–C11).
 *
 * Runs against a real server in `tenant` mode with an isolated database.
 * Every test creates its own users, tenant, workspace and objects through the
 * real API or the public schema; no seeded tenant/account is assumed.
 */

const RUN = `${process.env.TEST_WORKER_INDEX ?? "0"}-${process.env.E2E_RUN_ID ?? `${Date.now().toString(36)}-${process.pid.toString(36)}`}`;
let seq = 0;
function uid(prefix: string) {
  seq += 1;
  return `${prefix}-${RUN}-${seq}-${Date.now().toString(36)}`;
}
function phone() {
  const digits = String(Date.now()).slice(-9);
  return `+1555${digits}`;
}
function email(prefix: string) {
  return `${prefix}-${RUN}-${seq++}-${Date.now().toString(36)}@multica.ai`;
}
function slug(prefix: string) {
  return `${prefix}-${RUN}-${Date.now().toString(36)}`.toLowerCase().replace(/[^a-z0-9-]/g, "-");
}

async function config() {
  const res = await fetch(`${process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`}/api/config`);
  expect(res.ok).toBe(true);
  return (await res.json()) as { tenant_mode: string; onboarding_enabled: boolean };
}

async function platformAdmin(): Promise<TestApiClient> {
  const api = await loginApi(email("platform-admin"), "E2E Platform Admin");
  await api.grantPlatformAdmin();
  return api;
}

async function activeTenantSetup(opts?: {
  adminName?: string;
  tenantName?: string;
  extraAdmins?: string[];
}) {
  const platform = await platformAdmin();
  const adminEmail = email("tenant-admin");
  const admin = await loginApi(adminEmail, opts?.adminName ?? "E2E Tenant Admin");
  const tenant = await createTenant(platform, opts?.tenantName ?? uid("E2E Enterprise"), adminEmail, true);
  expect(tenant.status).toBe("active");
  for (const extra of opts?.extraAdmins ?? []) {
    await assignTenantAdmin(platform, tenant.id, extra, false);
  }
  return { platform, admin, adminEmail, tenant };
}

test.describe("multi-tenant SaaS frontend", () => {
  test("E2E-01 self-service onboarding verifies email and phone then submits for review", async ({
    page,
  }) => {
    const cfg = await config();
    expect(cfg.tenant_mode).toBe("tenant");
    expect(cfg.onboarding_enabled).toBe(true);

    const applyEmail = email("apply");
    const applyPhone = phone();
    const company = uid("E2E Apply Co");
    const api = await loginApi(applyEmail, "E2E Applicant");
    let token = api.getToken()!;

    await openAuthed(page, token, "/apply");
    await expect(page.getByText("Apply for an enterprise")).toBeVisible();
    await page.getByLabel("Company name").fill(company);
    await page.getByLabel("Contact name").fill("E2E Applicant");
    await page.getByLabel("Work email").fill(applyEmail);
    await page.getByLabel("Mobile phone").fill(applyPhone);
    await page.getByRole("button", { name: "Continue" }).click();
    await expect(page.getByText("Verify email and phone")).toBeVisible();

    // Email channel: send then stamp the channel/purpose-bound code.
    await page.getByRole("button", { name: "Send code" }).first().click();
    await expect.poll(async () => {
      try {
        await stampOnboardingCode("email", applyEmail, "111111");
        return true;
      } catch {
        return false;
      }
    }).toBe(true);
    await page.locator("#verify-code-email").fill("111111");
    await page.getByRole("button", { name: "Verify" }).first().click();
    await expect(page.locator("#verify-code-email")).toHaveCount(0);

    // Phone channel: only the phone card remains interactive.
    await page.getByRole("button", { name: "Send code" }).first().click();
    await expect.poll(async () => {
      try {
        await stampOnboardingCode("phone", applyPhone, "222222");
        return true;
      } catch {
        return false;
      }
    }).toBe(true);
    await page.locator("#verify-code-phone").fill("222222");
    await page.getByRole("button", { name: "Verify" }).first().click();
    await expect(page.locator("#verify-code-phone")).toHaveCount(0);

    await expect(page.getByText("Verify both your email and phone to continue.")).toHaveCount(0);
    await page.getByRole("button", { name: "Continue" }).click();
    await expect(page.getByText("Review and submit")).toBeVisible();
    await page.getByRole("button", { name: "Submit application" }).click();
    await expect(
      page.getByText("Your application is waiting for platform administrator review."),
    ).toBeVisible();
    await saveScreenshot(page, "e2e-01-onboarding-submitted");

    // The application is visible to platform admins as pending review.
    token = api.getToken()!;
    const mine = await api.request("/api/onboarding/applications/mine");
    expect(mine.status).toBe(200);
    const body = (await mine.json()) as { application: { status: string; company_name: string } };
    expect(body.application.status).toBe("pending_review");
    expect(body.application.company_name).toBe(company);
  });

  test("tenant switcher updates context and drops the previous enterprise cache", async ({
    page,
  }) => {
    const platform = await platformAdmin();
    const userEmail = email("tenant-switcher");
    const api = await loginApi(userEmail, "E2E Tenant Switcher");
    const tenantA = await createTenant(platform, uid("E2E Switch Alpha"), userEmail, true);
    const tenantB = await createTenant(platform, uid("E2E Switch Beta"), userEmail, true);
    const workspaceA = uid("E2E Switch Workspace A");
    const workspaceB = uid("E2E Switch Workspace B");

    await createTenantWorkspace(api, tenantA.id, workspaceA, slug("e2e-switch-a"));
    await createTenantWorkspace(api, tenantB.id, workspaceB, slug("e2e-switch-b"));

    await openAuthed(page, api.getToken()!, `/tenants/${tenantA.id}/workspaces`);
    await expect(page.getByText(workspaceA).first()).toBeVisible();

    await page.getByRole("combobox", { name: "Enterprise ID" }).click();
    const switchedRequest = page.waitForRequest(
      (request) =>
        request.url().includes(`/api/tenants/${tenantB.id}`) &&
        request.headers()["x-tenant-id"] === tenantB.id,
    );
    await page.getByRole("option", { name: tenantB.name }).click();

    await expect(page).toHaveURL(new RegExp(`/tenants/${tenantB.id}$`));
    await switchedRequest;
    await expect(page.getByText(tenantB.name).first()).toBeVisible();
    await page.getByRole("link", { name: "Workspaces" }).click();
    await expect(page).toHaveURL(new RegExp(`/tenants/${tenantB.id}/workspaces$`));
    await expect(page.getByText(workspaceB).first()).toBeVisible();
    await expect(page.getByText(workspaceA)).toHaveCount(0);
    expect(
      await page.evaluate(() => localStorage.getItem("multica_current_tenant_id")),
    ).toBe(tenantB.id);
  });

  test("E2E-02 platform admin creates an enterprise, assigns an administrator and activates it", async ({
    page,
  }) => {
    const platform = await platformAdmin();
    const tenantAdminEmail = email("tenant-admin");
    await loginApi(tenantAdminEmail, "E2E Tenant Admin");
    const enterprise = uid("E2E Enterprise");

    await openAuthed(page, platform.getToken()!, "/platform/tenants");
    await expect(page.getByRole("heading", { name: "Enterprises" })).toBeVisible();
    await page.getByRole("button", { name: "Create enterprise" }).click();
    const dialog = page.getByRole("dialog");
    // Base UI Dialog moves initial focus to the first field asynchronously after
    // opening. Filling before that settles lets the focus move steal focus
    // mid-fill and append the administrator email to the enterprise name.
    await expect(dialog.getByLabel("Enterprise name")).toBeFocused();
    await dialog.getByLabel("Enterprise name").fill(enterprise);
    await dialog.getByLabel("Administrator email").fill(tenantAdminEmail);
    await dialog.getByRole("button", { name: "Create" }).click();
    await expect(dialog).toHaveCount(0);
    const link = page.getByRole("link", { name: enterprise });
    await expect(link).toBeVisible();
    await link.click();

    await expect(page.getByRole("heading", { name: enterprise })).toBeVisible();
    // activate=false leaves a registered-admin tenant in pending_review.
    await expect(page.getByText("Pending review", { exact: true }).first()).toBeVisible();
    await saveScreenshot(page, "e2e-02-platform-pending-review");
    await page.getByRole("button", { name: "Activate" }).click();
    await expect(page.getByRole("button", { name: "Suspend" })).toBeVisible();
    await expect(page.getByText("Active", { exact: true }).first()).toBeVisible();

    const tenantId = new URL(page.url()).pathname.split("/").pop()!;
    const detailRes = await platform.request(`/api/platform/tenants/${tenantId}`);
    expect(detailRes.status).toBe(200);
    const detail = (await detailRes.json()) as {
      tenant: { status: string; name: string };
      admins: Array<{ email: string; status: string }>;
    };
    expect(detail.tenant.status).toBe("active");
    expect(detail.tenant.name).toBe(enterprise);
    expect(detail.admins.some((a) => a.email.includes("***@multica.ai") && a.status === "active")).toBe(true);
    await saveScreenshot(page, "e2e-02-platform-active");
  });

  test("platform pending_admin lifecycle guards activation without an active admin and honors activate=false", async () => {
    const platform = await platformAdmin();
    const pendingEmail = email("pending-admin");
    const enterprise = uid("E2E Pending Admin");

    // Unregistered admin email + activate=true => pending_admin with invitation.
    const createdRes = await platform.request("/api/platform/tenants", {
      method: "POST",
      body: JSON.stringify({ name: enterprise, admin_email: pendingEmail, activate: true }),
    });
    const createdBody = await expectStatus(createdRes, 201, "create pending_admin tenant");
    const created = JSON.parse(createdBody) as {
      tenant: { id: string; status: string };
      invitation?: { id: string };
    };
    expect(created.tenant.status).toBe("pending_admin");
    expect(created.invitation?.id).toBeTruthy();

    // Empty-admin guard: activation must fail while no active admin exists.
    const activateRes = await platform.request(`/api/platform/tenants/${created.tenant.id}/activate`, {
      method: "POST",
      body: JSON.stringify({}),
    });
    const activateBody = await activateRes.text();
    expect(activateRes.status, activateBody).toBeGreaterThanOrEqual(400);
    expect(activateBody).toContain("tenant_admin_required");

    // Registered admin + activate=false => pending_review (not active), then activate works.
    const registeredEmail = email("registered-admin");
    await loginApi(registeredEmail, "E2E Registered Admin");
    const pendingReviewRes = await platform.request("/api/platform/tenants", {
      method: "POST",
      body: JSON.stringify({ name: uid("E2E Pending Review"), admin_email: registeredEmail, activate: false }),
    });
    const pendingReviewBody = await expectStatus(pendingReviewRes, 201, "create pending_review tenant");
    const pendingReview = JSON.parse(pendingReviewBody) as { tenant: { id: string; status: string } };
    expect(pendingReview.tenant.status).toBe("pending_review");

    const activate2 = await platform.request(`/api/platform/tenants/${pendingReview.tenant.id}/activate`, {
      method: "POST",
      body: JSON.stringify({}),
    });
    const activate2Body = await expectStatus(activate2, 200, "activate pending_review tenant");
    expect(JSON.parse(activate2Body).tenant.status).toBe("active");
  });

  test("E2E-03 tenant admin invites a member and handles workspace join requests without self-approval", async ({
    browser,
    page,
  }) => {
    const secondAdminEmail = email("tenant-admin-b");
    const platform = await platformAdmin();
    const admin = await loginApi(email("tenant-admin-a"), "E2E Tenant Admin A");
    const adminEmail = admin.getEmail();
    const adminB = await loginApi(secondAdminEmail, "E2E Tenant Admin B");
    const tenant = await createTenant(platform, uid("E2E Tenant Join"), adminEmail, true);
    await assignTenantAdmin(platform, tenant.id, secondAdminEmail, false);

    const workspaceName = uid("E2E Closed Workspace");
    const workspace = await createTenantWorkspace(admin, tenant.id, workspaceName, slug("e2e-closed-ws"));
    // Only A is a workspace member; tenant admin B is not.

    // Workspace is closed by default: B cannot read issues before joining.
    adminB.setWorkspaceId(workspace.id);
    adminB.setWorkspaceSlug(workspace.slug);
    const closedRead = await adminB.request("/api/issues");
    expect([403, 404]).toContain(closedRead.status);

    // Invitation UI: masked email, no plaintext leak.
    const inviteeEmail = email("e2e-invitee");
    await openAuthed(page, admin.getToken()!, `/tenants/${tenant.id}/invitations`);
    await expect(page.getByRole("heading", { name: "Invitations", exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Invite member" }).click();
    const inviteDialog = page.getByRole("dialog");
    await inviteDialog.getByLabel("Email address").fill(inviteeEmail);
    await inviteDialog.getByRole("button", { name: "Send invitation" }).click();
    await expect(inviteDialog).toHaveCount(0);
    const masked = `${inviteeEmail[0]}***@${inviteeEmail.split("@")[1]}`;
    await expect(page.getByText(masked).first()).toBeVisible();
    await expect(page.getByText(inviteeEmail)).toHaveCount(0);
    await saveScreenshot(page, "e2e-03-invitation-created");

    // B requests to join through the tenant workspaces UI.
    const contextB = await browser.newContext();
    const pageB = await contextB.newPage();
    try {
      await openAuthed(pageB, adminB.getToken()!, `/tenants/${tenant.id}/workspaces`);
      await expect(pageB.getByRole("heading", { name: "Workspaces" })).toBeVisible();
      const row = pageB.getByRole("row").filter({ hasText: workspaceName });
      await expect(row).toBeVisible();
      await row.getByRole("button", { name: "Request to join" }).click();
      const joinDialog = pageB.getByRole("dialog");
      await joinDialog.getByLabel("Message (optional)").fill("Please add me to this workspace");
      await joinDialog.getByRole("button", { name: "Request to join" }).click();
      await expect(joinDialog).toHaveCount(0);

      // Self approval is rejected by the server.
      adminB.setWorkspaceId(workspace.id);
      adminB.setWorkspaceSlug(workspace.slug);
      const listRes = await adminB.request(`/api/workspaces/${workspace.id}/join-requests`);
      const listBody = await expectStatus(listRes, 200, "list join requests as B");
      const list = JSON.parse(listBody) as { items: Array<{ id: string; status: string }> };
      const request = list.items.find((item) => item.status === "pending");
      expect(request).toBeTruthy();
      const selfApprove = await adminB.request(
        `/api/workspaces/${workspace.id}/join-requests/${request!.id}/approve`,
        { method: "POST", body: JSON.stringify({}) },
      );
      const selfApproveBody = await selfApprove.text();
      expect(selfApprove.status, selfApproveBody).toBe(403);
      expect(selfApproveBody).toContain("self_grant_forbidden");

      // UI also disables approving one's own request.
      await row.getByRole("button", { name: "Join requests" }).click();
      const reqDialog = pageB.getByRole("dialog");
      await expect(reqDialog.getByRole("button", { name: "Approve" })).toBeDisabled();
      await saveScreenshot(pageB, "e2e-03-join-request-self-guard");
    } finally {
      await contextB.close();
    }

    // A approves B's request from the UI.
    await openAuthed(page, admin.getToken()!, `/tenants/${tenant.id}/workspaces`);
    const rowA = page.getByRole("row").filter({ hasText: workspaceName });
    await expect(rowA).toBeVisible();
    await rowA.getByRole("button", { name: "Join requests" }).click();
    const dialogA = page.getByRole("dialog");
    await expect(dialogA.getByText("E2E Tenant Admin B")).toBeVisible();
    await dialogA.getByRole("button", { name: "Approve" }).click();
    await expect(dialogA.getByText("E2E Tenant Admin B")).toHaveCount(0);
    await saveScreenshot(page, "e2e-03-join-request-approved");

    // B is now a workspace member and can access the workspace.
    await expect.poll(async () => {
      const res = await adminB.request("/api/issues");
      return res.status;
    }).toBe(200);
  });

  test("E2E-04a project access is members-only, rejects self-grant, and supports legacy conversion", async ({
    page,
  }) => {
    const tenantAdminBEmail = email("tenant-admin-conv");
    const { platform, admin, tenant } = await activeTenantSetup();
    const adminB = await loginApi(tenantAdminBEmail, "E2E Tenant Admin B");
    await assignTenantAdmin(platform, tenant.id, tenantAdminBEmail, false);
    const workspace = await createTenantWorkspace(admin, tenant.id, uid("E2E Project WS"), slug("e2e-project-ws"));

    const memberEmail = email("workspace-member");
    const member = await loginApi(memberEmail, "E2E Workspace Member");
    await addTenantMembership(tenant.id, memberEmail, "member", "active");
    await addWorkspaceMember(workspace.id, memberEmail, "member");

    const title = uid("E2E Members Project");
    const project = await admin.createProject(title, { visibility: "members" });
    const projectId = project.id as string;

    // Non-member workspace member is denied both direct read and listing.
    member.setWorkspaceId(workspace.id);
    member.setWorkspaceSlug(workspace.slug);
    const direct = await member.request(`/api/projects/${projectId}`);
    expect(direct.status).toBeGreaterThanOrEqual(400);
    const listRes = await member.request("/api/projects");
    const listBody = await expectStatus(listRes, 200, "list projects as non-member");
    const list = JSON.parse(listBody) as { items?: Array<{ id: string }> } | Array<{ id: string }>;
    const items = Array.isArray(list) ? list : (list.items ?? []);
    expect(items.some((item) => item.id === projectId)).toBe(false);

    // Self-grant is rejected by the server.
    const selfAdd = await admin.request(`/api/projects/${projectId}/members`, {
      method: "POST",
      body: JSON.stringify({ user_ids: [admin.getUserId()] }),
    });
    const selfAddBody = await selfAdd.text();
    expect(selfAdd.status, selfAddBody).toBe(403);
    expect(selfAddBody).toContain("self_grant_forbidden");

    // UI coverage for the members-only access dialog lives in E2E-04a-UI.

    // Legacy project conversion: A is blocked because conversion would add A;
    // another tenant admin B can preview and apply it.
    const legacyTitle = uid("E2E Legacy Project");
    const legacy = await admin.createProject(legacyTitle, { visibility: "members" });
    await markProjectLegacy(legacy.id as string, { legacy: true, visibility: "workspace" });
    await removeProjectMember(legacy.id as string, admin.getUserId());

    const previewRes = await admin.request(
      `/api/workspaces/${workspace.id}/projects/${legacy.id}/access-conversion`,
      { method: "POST", body: JSON.stringify({ mode: "preview" }) },
    );
    const previewBody = await expectStatus(previewRes, 200, "preview conversion as A");
    const preview = JSON.parse(previewBody) as {
      plan: { expected_hash: string; self_grant_blocked?: boolean };
    };
    expect(preview.plan.self_grant_blocked).toBe(true);
    expect(preview.plan.expected_hash).toBeTruthy();
    const selfApply = await admin.request(
      `/api/workspaces/${workspace.id}/projects/${legacy.id}/access-conversion`,
      {
        method: "POST",
        body: JSON.stringify({ mode: "apply", expected_hash: preview.plan.expected_hash }),
      },
    );
    const selfApplyBody = await selfApply.text();
    expect(selfApply.status, selfApplyBody).toBe(403);
    expect(selfApplyBody).toContain("self_grant_forbidden");

    // UI preview coverage for the self-grant block lives in E2E-04a-UI.

    // B is a tenant admin but not a workspace member, so conversion does not add B.
    const previewBRes = await adminB.request(
      `/api/workspaces/${workspace.id}/projects/${legacy.id}/access-conversion`,
      { method: "POST", body: JSON.stringify({ mode: "preview" }) },
    );
    const previewBBody = await expectStatus(previewBRes, 200, "preview conversion as B");
    const previewB = JSON.parse(previewBBody) as { plan: { expected_hash: string; self_grant_blocked?: boolean } };
    expect(previewB.plan.self_grant_blocked ?? false).toBe(false);
    const applyBRes = await adminB.request(
      `/api/workspaces/${workspace.id}/projects/${legacy.id}/access-conversion`,
      {
        method: "POST",
        body: JSON.stringify({ mode: "apply", expected_hash: previewB.plan.expected_hash }),
      },
    );
    const applyBBody = await expectStatus(applyBRes, 200, "apply conversion as B");
    expect(applyBBody).toContain('"visibility":"members"');
    const projectRow = await withDb(async (db) => {
      const res = await db.query(
        `SELECT visibility, legacy_access FROM project WHERE id = $1::uuid`,
        [legacy.id],
      );
      return res.rows[0] as { visibility: string; legacy_access: boolean };
    });
    expect(projectRow.visibility).toBe("members");
    expect(projectRow.legacy_access).toBe(false);
    await addProjectMember(legacy.id as string, workspace.id, admin.getUserId());
  });

  test("E2E-04a-UI project access dialog shows members-only control and disabled self-grant conversion", async ({
    page,
  }) => {
    const platform = await platformAdmin();
    const admin = await loginApi(email("tenant-admin-project-ui"), "E2E Project UI Admin");
    const tenant = await createTenant(platform, uid("E2E Project UI Tenant"), admin.getEmail(), true);
    const workspace = await createTenantWorkspace(
      admin,
      tenant.id,
      uid("E2E Project UI WS"),
      slug("e2e-project-ui-ws"),
    );

    const project = await admin.createProject(uid("E2E Members Project UI"), { visibility: "members" });
    const projectId = project.id as string;
    await openAuthed(page, admin.getToken()!, `/${workspace.slug}/projects/${projectId}`);
    await page.getByRole("button", { name: "Project access" }).click();
    const accessDialog = page.getByRole("dialog");
    await expect(accessDialog.getByText("Only listed members can access")).toBeVisible();
    await expect(accessDialog.getByText("You cannot add yourself as a project member.")).toBeVisible();
    await saveScreenshot(page, "e2e-04a-project-access-members");

    const legacyTitle = uid("E2E Legacy Project UI");
    const legacy = await admin.createProject(legacyTitle, { visibility: "members" });
    await markProjectLegacy(legacy.id as string, { legacy: true, visibility: "workspace" });
    await removeProjectMember(legacy.id as string, admin.getUserId());

    const memberIdsBefore = await withDb(async (db) => {
      const res = await db.query(
        `SELECT user_id::text AS user_id FROM project_member WHERE project_id = $1::uuid ORDER BY user_id`,
        [legacy.id],
      );
      return res.rows.map((row) => row.user_id as string);
    });

    await openAuthed(page, admin.getToken()!, `/${workspace.slug}/projects/${legacy.id}`);
    await page.getByRole("button", { name: "Project access" }).click();
    const legacyDialog = page.getByRole("dialog");
    await expect(legacyDialog.getByText("Legacy access").first()).toBeVisible();
    await legacyDialog.getByRole("button", { name: "Preview conversion" }).click();
    const previewDialog = page.getByRole("dialog").filter({ hasText: "Access conversion" }).last();
    await expect(
      previewDialog.getByText(
        "This conversion would add you as a member and cannot be run by your own account. Have another enterprise administrator run the conversion, or choose Keep legacy access.",
      ),
    ).toBeVisible();
    await expect(previewDialog.getByRole("button", { name: "Convert to members-only" })).toBeDisabled();
    await saveScreenshot(page, "e2e-04a-legacy-self-grant-blocked");

    // The blocked preview must not have altered membership or project access state.
    const stateAfterBlockedPreview = await withDb(async (db) => {
      const membersRes = await db.query(
        `SELECT user_id::text AS user_id FROM project_member WHERE project_id = $1::uuid ORDER BY user_id`,
        [legacy.id],
      );
      const projectRes = await db.query(
        `SELECT visibility, legacy_access FROM project WHERE id = $1::uuid`,
        [legacy.id],
      );
      return {
        memberIds: membersRes.rows.map((row) => row.user_id as string),
        project: projectRes.rows[0] as { visibility: string; legacy_access: boolean },
      };
    });
    expect(stateAfterBlockedPreview.memberIds).toEqual(memberIdsBefore);
    expect(stateAfterBlockedPreview.memberIds).not.toContain(admin.getUserId());
    expect(stateAfterBlockedPreview.project.visibility).toBe("workspace");
    expect(stateAfterBlockedPreview.project.legacy_access).toBe(true);
  });

  test("E2E-04b agent governance supports pause/resume, scope change approvals, and transfers", async ({
    browser,
    page,
  }) => {
    const adminBEmail = email("tenant-admin-agent-b");
    const platform = await platformAdmin();
    const admin = await loginApi(email("tenant-admin-agent-a"), "E2E Tenant Admin A");
    const adminEmail = admin.getEmail();
    const adminB = await loginApi(adminBEmail, "E2E Tenant Admin B");
    const tenant = await createTenant(platform, uid("E2E Agent Tenant"), adminEmail, true);
    await assignTenantAdmin(platform, tenant.id, adminBEmail, false);
    const workspace = await createTenantWorkspace(admin, tenant.id, uid("E2E Agent WS"), slug("e2e-agent-ws"));
    await addWorkspaceMember(workspace.id, adminBEmail, "admin");

    const agentName = uid("E2E Tenant Agent");
    const agent = await seedAgent(admin, {
      workspaceId: workspace.id,
      tenantId: tenant.id,
      name: agentName,
      ownerEmail: adminEmail,
      scopeType: "tenant",
      scopeId: tenant.id,
    });

    // Pause and resume through the tenant agents UI.
    await openAuthed(page, admin.getToken()!, `/tenants/${tenant.id}/agents`);
    await expect(page.getByRole("heading", { name: "Agents" })).toBeVisible();
    const row = page.getByRole("row").filter({ hasText: agentName });
    await expect(row).toBeVisible();
    await row.getByRole("button", { name: "Pause", exact: true }).click();
    const pauseDialog = page.getByRole("dialog");
    await pauseDialog.getByLabel("Reason").fill("E2E maintenance");
    await pauseDialog.getByRole("button", { name: "Pause", exact: true }).click();
    await expect(row.getByText("Suspended")).toBeVisible();
    await expect(row.getByRole("button", { name: "Resume", exact: true })).toBeVisible();
    await saveScreenshot(page, "e2e-04b-agent-paused");
    await row.getByRole("button", { name: "Resume", exact: true }).click();
    await expect(row.getByRole("button", { name: "Pause", exact: true })).toBeVisible();

    // A requests a scope change to workspace W; A cannot approve their own request.
    await row.getByRole("button", { name: "Request scope change" }).click();
    const scopeDialog = page.getByRole("dialog");
    // Target scope select is the first combobox in the dialog.
    await scopeDialog.getByRole("combobox").first().click();
    await page.getByRole("option", { name: "Workspace" }).click();
    await scopeDialog.locator("#scope-target-id").fill(workspace.id);
    await scopeDialog.locator("#scope-reason").fill("Move to workspace scope");
    await scopeDialog.getByRole("button", { name: "Request scope change" }).click();
    await expect(scopeDialog).toHaveCount(0);
    const scopeApprove = page.getByRole("button", { name: "Approve", exact: true });
    await expect(scopeApprove).toBeVisible();
    await expect(scopeApprove).toBeDisabled();
    await saveScreenshot(page, "e2e-04b-scope-request-self-guard");

    const reqRes = await admin.request(`/api/tenants/${tenant.id}/scope-change-requests`);
    const reqBody = await expectStatus(reqRes, 200, "list scope change requests");
    const request = (JSON.parse(reqBody) as { items: Array<{ id: string; agent_id: string }> }).items.find(
      (item) => item.agent_id === agent.id,
    );
    expect(request).toBeTruthy();
    const selfApprove = await admin.request(
      `/api/agents/${agent.id}/scope-change-requests/${request!.id}/approve`,
      { method: "POST", body: JSON.stringify({}) },
    );
    const selfApproveBody = await selfApprove.text();
    expect(selfApprove.status, selfApproveBody).toBe(403);
    expect(selfApproveBody).toContain("self_approval_forbidden");

    // B (workspace admin + tenant admin) approves from the UI.
    const contextB = await browser.newContext();
    const pageB = await contextB.newPage();
    try {
      await openAuthed(pageB, adminB.getToken()!, `/tenants/${tenant.id}/agents`);
      await expect(pageB.getByRole("heading", { name: "Agents" })).toBeVisible();
      const approve = pageB.getByRole("button", { name: "Approve", exact: true });
      await expect(approve).toBeVisible();
      await expect(approve).toBeEnabled();
      await approve.click();
      await expect.poll(async () => {
        return withDb(async (db) => {
          const res = await db.query(
            `SELECT scope_type, scope_id::text FROM agent WHERE id = $1::uuid`,
            [agent.id],
          );
          return res.rows[0] as { scope_type: string; scope_id: string };
        });
      }).toMatchObject({ scope_type: "workspace", scope_id: workspace.id });
      await saveScreenshot(pageB, "e2e-04b-scope-approved");
    } finally {
      await contextB.close();
    }

    // Transfer flow: create with A, accept by recipient B.
    const transferRes = await admin.request(`/api/agents/${agent.id}/transfers`, {
      method: "POST",
      body: JSON.stringify({ to_user_id: adminB.getUserId(), reason: "Hand off" }),
    });
    const transferBody = await expectStatus(transferRes, 201, "create agent transfer");
    const transfer = JSON.parse(transferBody) as { id?: string; transfer?: { id: string } };
    const transferId = transfer.transfer?.id ?? transfer.id;
    expect(transferId).toBeTruthy();
    const listTransfers = await admin.request(`/api/agents/${agent.id}/transfers`);
    const listTransfersBody = await expectStatus(listTransfers, 200, "list agent transfers");
    expect(listTransfersBody).toContain(transferId);
    const wrongAccept = await admin.request(`/api/agents/${agent.id}/transfers/${transferId}/accept`, {
      method: "POST",
      body: JSON.stringify({}),
    });
    expect(wrongAccept.status).toBe(403);
    const acceptRes = await adminB.request(`/api/agents/${agent.id}/transfers/${transferId}/accept`, {
      method: "POST",
      body: JSON.stringify({}),
    });
    const acceptBody = await expectStatus(acceptRes, 200, "accept agent transfer");
    expect(acceptBody).toContain(adminB.getUserId());
    const owner = await withDb(async (db) => {
      const res = await db.query(
        `SELECT owner_id::text, manager_user_id::text FROM agent WHERE id = $1::uuid`,
        [agent.id],
      );
      return res.rows[0] as { owner_id: string; manager_user_id: string };
    });
    expect(owner.owner_id).toBe(adminB.getUserId());
    expect(owner.manager_user_id).toBe(adminB.getUserId());
  });

  test("E2E-04c migration conflicts resolve promote_member and keep_guest", async ({ page }) => {
    const { admin, tenant } = await activeTenantSetup();
    const workspace = await createTenantWorkspace(admin, tenant.id, uid("E2E Migration WS"), slug("e2e-migration-ws"));

    const promoteEmail = email("guest-promote");
    const keepEmail = email("guest-keep");
    const promoteGuest = await loginApi(promoteEmail, "E2E Guest Promote");
    const keepGuest = await loginApi(keepEmail, "E2E Guest Keep");
    await addWorkspaceMember(workspace.id, promoteEmail, "guest");
    await addWorkspaceMember(workspace.id, keepEmail, "guest");
    await addTenantMembership(tenant.id, promoteEmail, "guest", "restricted");
    await addTenantMembership(tenant.id, keepEmail, "guest", "restricted");

    const reportRes = await admin.request(`/api/tenants/${tenant.id}/migration/reports`);
    const reportBody = await expectStatus(reportRes, 200, "migration report");
    type ConflictItem = { id: string; type: string; user_id?: string; expected_hash: string };
    const report = JSON.parse(reportBody) as { conflicts: ConflictItem[] | { items: ConflictItem[] } };
    const conflictItems = Array.isArray(report.conflicts) ? report.conflicts : report.conflicts.items;
    const promoteConflict = conflictItems.find(
      (item) => item.type === "guest_membership" && item.user_id === promoteGuest.getUserId(),
    );
    const keepConflict = conflictItems.find(
      (item) => item.type === "guest_membership" && item.user_id === keepGuest.getUserId(),
    );
    expect(promoteConflict, "promote conflict exists").toBeTruthy();
    expect(keepConflict, "keep conflict exists").toBeTruthy();

    // The migration page renders the real conflict list.
    await openAuthed(page, admin.getToken()!, `/tenants/${tenant.id}/migration`);
    await expect(page.getByRole("heading", { name: "Migration" })).toBeVisible();
    await expect(page.getByText("E2E Guest Promote").first()).toBeVisible();
    await saveScreenshot(page, "e2e-04c-migration-conflicts");

    const resolveRes = await admin.request(`/api/tenants/${tenant.id}/migration/conflicts/resolve`, {
      method: "POST",
      body: JSON.stringify({
        items: [
          {
            conflict_id: promoteConflict!.id,
            decision: "promote_member",
            expected_hash: promoteConflict!.expected_hash,
          },
          {
            conflict_id: keepConflict!.id,
            decision: "keep_guest",
            expected_hash: keepConflict!.expected_hash,
          },
        ],
      }),
    });
    const resolveBody = await expectStatus(resolveRes, 200, "resolve migration conflicts");
    const resolution = JSON.parse(resolveBody) as { results: Array<{ status: string; conflict_id: string }> };
    expect(resolution.results.every((item) => item.status === "resolved")).toBe(true);

    const rows = await withDb(async (db) => {
      const res = await db.query(
        `SELECT tm.user_id::text, tm.role, tm.status, r.decision
         FROM tenant_membership tm
         LEFT JOIN migration_conflict_resolution r
           ON r.conflict_id = 'guest:' || tm.user_id::text || ':' || $2
         WHERE tm.tenant_id = $1::uuid AND tm.user_id = ANY($3::uuid[])`,
        [tenant.id, workspace.id, [promoteGuest.getUserId(), keepGuest.getUserId()]],
      );
      return res.rows as Array<{ user_id: string; role: string; status: string; decision: string | null }>;
    });
    const promoted = rows.find((row) => row.user_id === promoteGuest.getUserId());
    const kept = rows.find((row) => row.user_id === keepGuest.getUserId());
    expect(promoted).toMatchObject({ role: "member", status: "active", decision: "promote_member" });
    expect(kept).toMatchObject({ role: "guest", status: "restricted", decision: "keep_guest" });
  });

  test("E2E-05 platform content viewer is read-only, audited, and omits credentials", async ({
    page,
  }) => {
    const platform = await platformAdmin();
    const admin = await loginApi(email("tenant-admin-content"), "E2E Content Admin");
    const tenant = await createTenant(platform, uid("E2E Content Tenant"), admin.getEmail(), true);
    const workspace = await createTenantWorkspace(admin, tenant.id, uid("E2E Content WS"), slug("e2e-content-ws"));
    const projectTitle = uid("E2E Content Project");
    await admin.createProject(projectTitle, { visibility: "members" });

    await openAuthed(page, platform.getToken()!, `/platform/content/${tenant.id}`);
    await expect(page.getByText("Read-only content viewer").first()).toBeVisible();
    await expect(
      page.getByText("Read-only view. Every page, search and download is written to the content access log."),
    ).toBeVisible();
    await expect(page.getByText(workspace.name).first()).toBeVisible();
    // No write/credential controls in the content namespace.
    await expect(page.getByRole("button", { name: /delete|edit|save|create/i })).toHaveCount(0);
    await saveScreenshot(page, "e2e-05-content-viewer");

    await page.getByText("Open workspace").first().click();
    await expect(page.getByText(workspace.name).first()).toBeVisible();
    await page.getByRole("tab", { name: "Projects" }).click();
    await expect(page.getByText(projectTitle)).toBeVisible();
    await saveScreenshot(page, "e2e-05-content-workspace-projects");

    // Writes are method-not-allowed on the content namespace.
    const write = await platform.request(
      `/api/platform/tenants/${tenant.id}/content/workspaces/${workspace.id}/issues`,
      { method: "POST", body: JSON.stringify({ title: "Should fail" }) },
    );
    expect(write.status).toBe(405);

    // Every content read writes an access log row; no credentials in payload.
    const logRes = await platform.request(`/api/platform/content-access-log?tenant_id=${tenant.id}`);
    const logBody = await expectStatus(logRes, 200, "content access log");
    const log = JSON.parse(logBody) as { items: Array<{ category?: string }> };
    expect(log.items.length).toBeGreaterThan(0);
    const projectRead = await platform.request(`/api/platform/tenants/${tenant.id}/content/workspaces/${workspace.id}`);
    expect(projectRead.status).toBe(200);
    const projectPayload = (await projectRead.json()) as Record<string, unknown>;
    expect(projectPayload).not.toHaveProperty("custom_env");
    expect(projectPayload).not.toHaveProperty("mcp_config");
  });

  test("E2E-05b platform content viewer exposes read-only issues and comments", async ({ page }) => {
    const platform = await platformAdmin();
    const admin = await loginApi(email("tenant-admin-content-issues"), "E2E Content Issues Admin");
    const tenant = await createTenant(platform, uid("E2E Content Issues Tenant"), admin.getEmail(), true);
    const workspace = await createTenantWorkspace(
      admin,
      tenant.id,
      uid("E2E Content Issues WS"),
      slug("e2e-content-issues-ws"),
    );
    const issueTitle = uid("E2E Content Issue");
    const issue = (await admin.createIssue(issueTitle, { workspace_id: workspace.id })) as {
      id: string;
      title: string;
    };
    await admin.createComment(issue.id, "Synthetic read-only comment");

    await openAuthed(page, platform.getToken()!, `/platform/content/${tenant.id}`);
    await page.getByText("Open workspace").first().click();
    await expect(page.getByText(workspace.name).first()).toBeVisible();
    await page.getByRole("tab", { name: "Issues" }).click();
    await expect(page.getByText(issueTitle)).toBeVisible();
    await page.getByText(issueTitle).click();
    await expect(page.getByText("Synthetic read-only comment")).toBeVisible();
    await saveScreenshot(page, "e2e-05b-content-workspace-issues");
  });

  test("E2E-11 restricted guest keeps original workspace access and limited navigation", async ({
    page,
  }) => {
    const { admin, tenant } = await activeTenantSetup();
    const workspace = await createTenantWorkspace(admin, tenant.id, uid("E2E Guest WS"), slug("e2e-guest-ws"));
    const issueTitle = uid("E2E Guest Visible Issue");
    const sharedProject = await admin.createProject(uid("E2E Guest Shared Project"), { visibility: "members" });
    await admin.createIssue(issueTitle, { workspace_id: workspace.id, project_id: sharedProject.id });

    const guestEmail = email("restricted-guest");
    const guest = await loginApi(guestEmail, "E2E Restricted Guest");
    await addWorkspaceMember(workspace.id, guestEmail, "guest");
    await addTenantMembership(tenant.id, guestEmail, "guest", "restricted");
    // Guests only see issues inside projects shared with them.
    await addProjectMember(sharedProject.id, workspace.id, guest.getUserId());

    guest.setWorkspaceId(workspace.id);
    guest.setWorkspaceSlug(workspace.slug);
    // Restricted guest is not listed as an active tenant member.
    const tenantsRes = await guest.request("/api/tenants");
    expect(tenantsRes.status).toBe(200);
    expect(((await tenantsRes.json()) as { items: unknown[] }).items).toHaveLength(0);

    // Directory is not visible to a restricted guest.
    const dirRes = await guest.request(`/api/tenants/${tenant.id}/directory`);
    expect(dirRes.status).toBe(403);

    // Trying to join a workspace is rejected for a restricted guest (already guest).
    const joinRes = await guest.request(`/api/workspaces/${workspace.id}/join-requests`, {
      method: "POST",
      body: JSON.stringify({ message: "let me in" }),
    });
    expect(joinRes.status).toBe(403);

    // The guest still reaches the original workspace and sees the restricted banner.
    await openAuthed(page, guest.getToken()!, `/${workspace.slug}/issues`);
    await expect(page.getByTestId("restricted-guest-notice")).toBeVisible();
    await expect(page.getByText("You are a restricted guest in this enterprise.")).toBeVisible();
    await expect(page.getByText(issueTitle)).toBeVisible();
    await saveScreenshot(page, "e2e-11-restricted-guest-workspace");
  });

  test("tenant invitation acceptance lists tenant invitations and activates pending_admin tenants", async () => {
    const platform = await platformAdmin();
    const invitedEmail = email("pending-admin-invitee");
    const tenantName = uid("E2E Pending Admin Invite");
    const createdRes = await platform.request("/api/platform/tenants", {
      method: "POST",
      body: JSON.stringify({ name: tenantName, admin_email: invitedEmail, activate: true }),
    });
    const createdBody = await expectStatus(createdRes, 201, "create pending_admin invite tenant");
    const created = JSON.parse(createdBody) as { tenant: { id: string; status: string }; invitation: { id: string } };
    expect(created.tenant.status).toBe("pending_admin");
    expect(created.invitation.id).toBeTruthy();

    const invitee = await loginApi(invitedEmail, "E2E Pending Admin Invitee");
    const invitationsRes = await invitee.request("/api/invitations");
    const invitationsBody = await expectStatus(invitationsRes, 200, "GET /api/invitations");
    const invitations = JSON.parse(invitationsBody) as {
      tenant_invitations?: Array<{ id: string; tenant_id?: string; role?: string }>;
      workspace_invitations?: unknown[];
    };
    expect(Array.isArray(invitations), "invitations payload must be the dual-list envelope").toBe(false);
    expect(
      invitations.tenant_invitations?.some((inv) => inv.id === created.invitation.id),
      "pending admin invitation is listed",
    ).toBe(true);

    const accept = await invitee.request(`/api/invitations/${created.invitation.id}/accept`, {
      method: "POST",
      body: JSON.stringify({}),
    });
    await expectStatus(accept, 200, "accept tenant admin invitation");
    const detailRes = await platform.request(`/api/platform/tenants/${created.tenant.id}`);
    const detail = JSON.parse(await expectStatus(detailRes, 200, "tenant detail after accept")) as {
      tenant: { status: string };
      admins: Array<{ user_id: string; status: string }>;
    };
    expect(detail.tenant.status).toBe("active");
    expect(detail.admins.some((a) => a.user_id === invitee.getUserId() && a.status === "active")).toBe(true);
  });
});
