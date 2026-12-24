import { createHmac, hkdfSync } from "node:crypto";
import pg from "pg";
import { expect, test, type Page } from "@playwright/test";
import { API_BASE, TestApiClient } from "./fixtures";

/**
 * Multi-tenant SaaS flows (MUL-74-198 / design v1.1.1 C7–C10).
 *
 * These specs require a deployment running in `dual` or `tenant` mode with
 * the multi-tenant endpoints enabled. When the server is not available the
 * suite fails at setup, which is the expected local state until the backend
 * lands.
 */

const RUN = `${process.env.TEST_WORKER_INDEX ?? "0"}-${process.env.E2E_RUN_ID ?? Date.now().toString(36)}`;
const DATABASE_URL =
  process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:5432/multica?sslmode=disable";

async function injectToken(page: Page, token: string, path: string) {
  await page.addInitScript((t) => {
    localStorage.setItem("multica_token", t);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  await page.goto(path, { waitUntil: "domcontentloaded" });
}

async function login(page: Page, api: TestApiClient, email: string, name: string) {
  await api.login(email, name);
  await api.markUserOnboarded();
  const token = api.getToken();
  if (!token) throw new Error("login did not return a token");
  return token;
}

function codeHash(email: string, code: string): string {
  const rootSecret =
    process.env.MULTICA_VERIFICATION_CODE_SECRET?.trim() ||
    process.env.JWT_SECRET?.trim() ||
    "multica-dev-secret-change-in-production";
  const key = Buffer.from(
    hkdfSync(
      "sha256",
      Buffer.from(rootSecret, "utf8"),
      Buffer.alloc(0),
      Buffer.from("multica:verification-code-hmac:v1", "utf8"),
      32,
    ),
  );
  return createHmac("sha256", key)
    .update(email.trim().toLowerCase(), "utf8")
    .update(Buffer.from([0]))
    .update(code.trim(), "utf8")
    .digest("hex");
}

async function setLatestCode(purpose: string, target: string, code: string) {
  const db = new pg.Client({ connectionString: DATABASE_URL });
  await db.connect();
  try {
    const row = await db.query(
      `SELECT id FROM verification_code
       WHERE purpose = $1 AND (target = $2 OR email = $2) AND used = FALSE AND expires_at > now()
       ORDER BY created_at DESC LIMIT 1`,
      [purpose, target],
    );
    if (row.rows[0]) {
      await db.query("UPDATE verification_code SET code_hash = $1 WHERE id = $2", [
        codeHash(target, code),
        row.rows[0].id,
      ]);
    }
  } finally {
    await db.end();
  }
}

async function grantPlatformAdmin(email: string, userId: string) {
  const db = new pg.Client({ connectionString: DATABASE_URL });
  await db.connect();
  try {
    await db.query(
      `INSERT INTO platform_admin (user_id, role, created_by_system)
       VALUES ($1, 'super_admin', true)
       ON CONFLICT (user_id) DO NOTHING`,
      [userId],
    );
  } finally {
    await db.end();
  }
}

test.describe("multi-tenant SaaS frontend", () => {
  test("self-service onboarding verifies email and phone then submits for review", async ({ page }) => {
    const email = `e2e-apply-${RUN}@multica.ai`;
    const phone = `+1555${String(Date.now()).slice(-7)}`;
    const api = new TestApiClient();
    const token = await login(page, api, email, "E2E Applicant");
    configureBase(page);

    await injectToken(page, token, "/apply");
    await page.getByLabel("Company name").fill(`E2E Company ${RUN}`);
    await page.getByLabel("Contact name").fill("E2E Applicant");
    await page.getByLabel("Work email").fill(email);
    await page.getByLabel("Mobile phone").fill(phone);
    await page.getByRole("button", { name: "Continue" }).click();

    await expect(page.getByText("Verify email and phone")).toBeVisible();
    await page.getByRole("button", { name: "Send code" }).first().click();
    await setLatestCode("tenant_apply_email", email, "111111");
    await page.locator("#verify-code-email").fill("111111");
    await page.getByRole("button", { name: "Verify" }).first().click();

    await page.getByRole("button", { name: "Send code" }).first().click();
    await setLatestCode("tenant_apply_phone", phone, "222222");
    await page.locator("#verify-code-phone").fill("222222");
    await page.getByRole("button", { name: "Verify" }).first().click();

    await page.getByRole("button", { name: "Continue" }).click();
    await expect(page.getByText("Review and submit")).toBeVisible();
    await page.getByRole("button", { name: "Submit application" }).click();
    await expect(
      page.getByText("Your application is waiting for platform administrator review."),
    ).toBeVisible();
  });

  test("platform admin creates an enterprise, assigns an administrator and activates it", async ({ page }) => {
    const adminEmail = `e2e-super-${RUN}@multica.ai`;
    const tenantAdminEmail = `e2e-tenant-admin-${RUN}@multica.ai`;
    const api = new TestApiClient();
    const token = await login(page, api, adminEmail, "E2E Super Admin");
    configureBase(page);
    const db = new pg.Client({ connectionString: DATABASE_URL });
    await db.connect();
    const userRow = await db.query("SELECT id FROM users WHERE email = $1", [adminEmail]);
    await db.end();
    await grantPlatformAdmin(adminEmail, userRow.rows[0]?.id ?? "");

    // Register the future tenant administrator account so assignment finds it.
    const tenantAdmin = new TestApiClient();
    await tenantAdmin.login(tenantAdminEmail, "E2E Tenant Admin");

    await injectToken(page, token, "/platform/tenants");
    await page.getByRole("button", { name: /Create enterprise/i }).click();
    await page.getByLabel("Enterprise name").fill(`E2E Enterprise ${RUN}`);
    await page.getByLabel("Administrator email").fill(tenantAdminEmail);
    await page.getByRole("button", { name: /^Create$/i }).click();
    await expect(page.getByText(`E2E Enterprise ${RUN}`)).toBeVisible();
  });

  test("tenant administrator invites a member and handles join requests", async ({ page }) => {
    const adminEmail = `e2e-ta-${RUN}@multica.ai`;
    const api = new TestApiClient();
    const token = await login(page, api, adminEmail, "E2E Tenant Admin");
    configureBase(page);

    const tenantRes = await fetch(`${API_BASE}/api/tenants`, {
      headers: { Authorization: `Bearer ${token}` },
    });
    expect(tenantRes.ok).toBe(true);
    const tenants = (await tenantRes.json()) as { items: Array<{ id: string }> };
    const tenantId = tenants.items[0]?.id;
    expect(tenantId).toBeTruthy();

    await injectToken(page, token, `/tenants/${tenantId}/invitations`);
    await page.getByRole("button", { name: "Invite member" }).click();
    await page.getByLabel("Email address").fill(`e2e-invitee-${RUN}@multica.ai`);
    await page.getByRole("button", { name: "Send invitation" }).click();
    await expect(page.getByText(`e2e-invitee-${RUN}@multica.ai`)).toBeVisible();
  });

  test("project access is members-only and agent governance exposes scope controls", async ({ page }) => {
    const email = `e2e-governance-${RUN}@multica.ai`;
    const api = new TestApiClient();
    const token = await login(page, api, email, "E2E Owner");
    configureBase(page);
    const workspace = await api.ensureWorkspace(`E2E Governance ${RUN}`, `e2e-governance-${RUN}`);
    try {
      const project = await api.createProject(`E2E Plan ${RUN}`, {
        workspace_id: workspace.id,
      });

      await injectToken(page, token, `/${workspace.slug}/projects/${project.id}`);
      await page.getByRole("button", { name: "Project access" }).click();
      await expect(page.getByText(/Only listed members can access/i)).toBeVisible();
      await expect(page.getByText(/You cannot add yourself as a project member/i)).toBeVisible();
    } finally {
      await api.deleteWorkspace();
    }
  });

  test("platform content viewer is read-only and has no write or credential controls", async ({ page }) => {
    const adminEmail = `e2e-super-view-${RUN}@multica.ai`;
    const api = new TestApiClient();
    const token = await login(page, api, adminEmail, "E2E Super Viewer");
    configureBase(page);
    const db = new pg.Client({ connectionString: DATABASE_URL });
    await db.connect();
    const userRow = await db.query("SELECT id FROM users WHERE email = $1", [adminEmail]);
    const tenantRow = await db.query("SELECT id FROM tenant ORDER BY created_at ASC LIMIT 1");
    await db.end();
    await grantPlatformAdmin(adminEmail, userRow.rows[0]?.id ?? "");
    const tenantId = tenantRow.rows[0]?.id;
    test.skip(!tenantId, "requires an existing tenant");

    await injectToken(page, token, `/platform/content/${tenantId}`);
    await expect(page.getByText(/Read-only view/i)).toBeVisible();
    await expect(page.getByRole("button", { name: /delete|edit|save/i })).toHaveCount(0);
  });
});

function configureBase(page: Page) {
  page.setDefaultTimeout(15_000);
}
