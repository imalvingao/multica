import { expect, test } from "@playwright/test";
import {
  createTenant,
  expectStatus,
  loginApi,
  openAuthed,
  saveScreenshot,
} from "./tenant-helpers";

/**
 * dual-mode regression: tenant APIs and workspace enforcement are live, while
 * self-service onboarding stays unavailable until the deployment flips to
 * `tenant`.
 */

const RUN = `${process.env.TEST_WORKER_INDEX ?? "0"}-${process.env.E2E_RUN_ID ?? `${Date.now().toString(36)}-${process.pid.toString(36)}`}`;
let seq = 0;
function uid(prefix: string) {
  seq += 1;
  return `${prefix}-${RUN}-${seq}-${Date.now().toString(36)}`;
}
function email(prefix: string) {
  return `${prefix}-${RUN}-${seq++}-${Date.now().toString(36)}@multica.ai`;
}
function slug(prefix: string) {
  return `${prefix}-${RUN}-${Date.now().toString(36)}`.toLowerCase().replace(/[^a-z0-9-]/g, "-");
}

test("dual mode has tenant APIs live and onboarding disabled", async ({ page }) => {
  const cfgRes = await fetch(
    `${process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`}/api/config`,
  );
  expect(cfgRes.ok).toBe(true);
  const cfg = (await cfgRes.json()) as { tenant_mode: string; onboarding_enabled: boolean };
  expect(cfg.tenant_mode).toBe("dual");
  expect(cfg.onboarding_enabled).toBe(false);

  const platform = await loginApi(email("dual-platform-admin"), "E2E Dual Platform Admin");
  await platform.grantPlatformAdmin();
  const admin = await loginApi(email("dual-tenant-admin"), "E2E Dual Tenant Admin");
  const tenant = await createTenant(platform, uid("E2E Dual Enterprise"), admin.getEmail(), true);
  expect(tenant.status).toBe("active");

  // New tenant-console writes stay closed during the dual verification window.
  const newWrite = await admin.request(`/api/tenants/${tenant.id}/workspaces`, {
    method: "POST",
    body: JSON.stringify({ name: uid("E2E Dual New WS"), slug: slug("e2e-dual-new-ws") }),
  });
  const newWriteBody = await expectStatus(newWrite, 403, "dual tenant workspace create");
  expect(newWriteBody).toContain("tenant_mode_unavailable");

  // Existing workspace APIs keep working in dual mode, deriving the tenant
  // from the caller's active tenant admin membership.
  const workspace = await admin.ensureWorkspace(uid("E2E Dual WS"), slug("e2e-dual-ws"));
  const project = await admin.createProject(uid("E2E Dual Project"), { visibility: "members" });

  await openAuthed(page, admin.getToken()!, `/tenants/${tenant.id}`);
  await expect(page.getByText(tenant.name).first()).toBeVisible();
  await expect(page.getByRole("heading", { name: "Enterprise overview" })).toBeVisible();
  await saveScreenshot(page, "dual-01-tenant-overview");

  await page.goto("/apply", { waitUntil: "domcontentloaded" });
  await expect(
    page.getByText("This action is not available in migration verification mode."),
  ).toBeVisible();
  await saveScreenshot(page, "dual-02-apply-unavailable");

  // Project defaults to members-only in dual mode as well.
  const projectRes = await admin.request(`/api/projects/${project.id}`);
  expect(projectRes.status).toBe(200);
  const projectBody = (await projectRes.json()) as { visibility: string; workspace_id: string };
  expect(projectBody.visibility).toBe("members");
  expect(projectBody.workspace_id).toBe(workspace.id);

  // Platform read-only content namespace is available in dual mode.
  await openAuthed(page, platform.getToken()!, `/platform/content/${tenant.id}`);
  await expect(page.getByText("Read-only view. Every page, search and download is written to the content access log.")).toBeVisible();
  await expect(page.getByText(workspace.name).first()).toBeVisible();
  await saveScreenshot(page, "dual-03-content-readonly");
});
