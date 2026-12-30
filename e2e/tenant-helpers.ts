import { mkdirSync } from "node:fs";
import { join } from "node:path";
import pg from "pg";
import { expect, type Page } from "@playwright/test";
import {
  DATABASE_URL,
  TestApiClient,
  hashVerificationCodeForChannelForTest,
} from "./fixtures";

/** Isolated E2E database helpers. Every call opens and closes its own client. */
export async function withDb<T>(fn: (client: pg.Client) => Promise<T>): Promise<T> {
  const client = new pg.Client(DATABASE_URL);
  await client.connect();
  try {
    return await fn(client);
  } finally {
    await client.end();
  }
}

/** Login through the real verification-code API and mark the user onboarded. */
export async function loginApi(email: string, name: string): Promise<TestApiClient> {
  const api = new TestApiClient();
  await api.login(email, name);
  await api.markUserOnboarded();
  return api;
}

/**
 * Inject the real API token into localStorage before navigating. Mirrors the
 * login the web client performs, without driving the passwordless form.
 */
export async function openAuthed(page: Page, token: string, path: string) {
  await page.addInitScript((t) => {
    localStorage.setItem("multica_token", t);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  await page.goto(path, { waitUntil: "domcontentloaded" });
}

/** Stamp a valid channel/purpose-bound code for the latest onboarding send. */
export async function stampOnboardingCode(
  channel: "email" | "phone",
  target: string,
  code: string,
): Promise<void> {
  const purpose = channel === "email" ? "tenant_apply_email" : "tenant_apply_phone";
  const normalizedTarget = channel === "email" ? target.trim().toLowerCase() : target.trim();
  const hash = hashVerificationCodeForChannelForTest(channel, purpose, normalizedTarget, code);
  await withDb(async (db) => {
    const res = await db.query(
      `UPDATE tenant_verification_code SET code_hash = $1
       WHERE id = (
         SELECT id FROM tenant_verification_code
         WHERE channel = $2 AND purpose = $3 AND target = $4 AND used = FALSE
         ORDER BY created_at DESC LIMIT 1
       )`,
      [hash, channel, purpose, normalizedTarget],
    );
    if (res.rowCount !== 1) {
      throw new Error(`No active ${channel}/${purpose} verification code for ${normalizedTarget}`);
    }
  });
}

export async function createTenant(
  platform: TestApiClient,
  name: string,
  adminEmail: string,
  activate = true,
): Promise<{ id: string; name: string; status: string }> {
  const res = await platform.request("/api/platform/tenants", {
    method: "POST",
    body: JSON.stringify({ name, admin_email: adminEmail, activate }),
  });
  const body = await res.text();
  expect(res.status, `POST /api/platform/tenants: ${body}`).toBe(201);
  const parsed = JSON.parse(body) as { tenant: { id: string; name: string; status: string } };
  expect(parsed.tenant.id).toBeTruthy();
  return parsed.tenant;
}

export async function assignTenantAdmin(
  platform: TestApiClient,
  tenantId: string,
  email: string,
  activate = false,
): Promise<void> {
  const res = await platform.request(`/api/platform/tenants/${tenantId}/admins`, {
    method: "POST",
    body: JSON.stringify({ email, activate }),
  });
  const body = await res.text();
  expect(res.status, `POST admin ${email}: ${body}`).toBe(200);
}

export async function createTenantWorkspace(
  admin: TestApiClient,
  tenantId: string,
  name: string,
  slug: string,
): Promise<{ id: string; name: string; slug: string; tenant_id: string }> {
  const res = await admin.request(`/api/tenants/${tenantId}/workspaces`, {
    method: "POST",
    body: JSON.stringify({ name, slug }),
  });
  const body = await res.text();
  expect(res.status, `POST tenant workspace: ${body}`).toBe(201);
  const workspace = JSON.parse(body) as { id: string; name: string; slug: string; tenant_id: string };
  admin.setWorkspaceId(workspace.id);
  admin.setWorkspaceSlug(workspace.slug);
  return workspace;
}

export async function addTenantMembership(
  tenantId: string,
  email: string,
  role: "admin" | "member" | "guest" = "member",
  status: "active" | "restricted" | "left" | "removed" = "active",
): Promise<string> {
  return withDb(async (db) => {
    const res = await db.query(
      `INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
       SELECT $1::uuid, id, $3, $4, now() FROM "user" WHERE lower(email) = lower($2)
       ON CONFLICT (tenant_id, user_id) DO UPDATE
         SET role = EXCLUDED.role, status = EXCLUDED.status, left_at = NULL, updated_at = now()
       RETURNING user_id::text`,
      [tenantId, email, role, status],
    );
    if (res.rowCount !== 1) throw new Error(`No user with email ${email}`);
    return res.rows[0].user_id as string;
  });
}

export async function addWorkspaceMember(
  workspaceId: string,
  email: string,
  role: "owner" | "admin" | "member" | "guest" = "member",
): Promise<string> {
  return withDb(async (db) => {
    const res = await db.query(
      `INSERT INTO member (workspace_id, user_id, role)
       SELECT $1::uuid, id, $3 FROM "user" WHERE lower(email) = lower($2)
       ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = EXCLUDED.role
       RETURNING user_id::text`,
      [workspaceId, email, role],
    );
    if (res.rowCount !== 1) throw new Error(`No user with email ${email}`);
    return res.rows[0].user_id as string;
  });
}

/**
 * Seed a migrated-legacy workspace directly (as production data would look):
 * workspace belongs to the default tenant and the caller is its owner. Used by
 * the legacy smoke only; it does not bypass any tenant-mode behavior.
 */
export async function seedLegacyWorkspace(
  api: TestApiClient,
  name: string,
  slug: string,
): Promise<{ id: string; name: string; slug: string }> {
  const userId = api.getUserId();
  const workspace = await withDb(async (db) => {
    const tenant = await db.query(
      `SELECT id::text FROM tenant WHERE source = 'migration' ORDER BY created_at LIMIT 1`,
    );
    if (tenant.rowCount !== 1) throw new Error("No default migration tenant exists");
    const tenantId = tenant.rows[0].id as string;
    const res = await db.query(
      `INSERT INTO workspace (name, slug, issue_prefix, tenant_id)
       VALUES ($1, $2, 'E2E', $3::uuid) RETURNING id::text, name, slug`,
      [name, slug, tenantId],
    );
    const row = res.rows[0] as { id: string; name: string; slug: string };
    await db.query(
      `INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'owner')`,
      [row.id, userId],
    );
    return row;
  });
  api.setWorkspaceId(workspace.id);
  api.setWorkspaceSlug(workspace.slug);
  return workspace;
}

export async function setWorkspaceTenant(workspaceId: string, tenantId: string): Promise<void> {
  await withDb(async (db) => {
    await db.query(`UPDATE workspace SET tenant_id = $1::uuid WHERE id = $2::uuid`, [tenantId, workspaceId]);
  });
}

export interface SeedAgentInput {
  workspaceId: string;
  tenantId: string;
  name: string;
  ownerEmail: string;
  scopeType?: "tenant" | "workspace" | "project" | "personal";
  scopeId?: string;
  lifecycleStatus?: "active" | "paused_pending_transfer" | "suspended" | "archived";
}

/** Seed a real runtime + agent row for governance tests (no agent process runs). */
export async function seedAgent(
  api: TestApiClient,
  input: SeedAgentInput,
): Promise<{ id: string; runtimeId: string; ownerId: string }> {
  const runtimeId = await api.seedRuntime(`${input.name} runtime`);
  const ownerId = api.getUserId();
  const scopeType = input.scopeType ?? "workspace";
  const scopeId = input.scopeId ?? (scopeType === "tenant" ? input.tenantId : input.workspaceId);
  return withDb(async (db) => {
    const res = await db.query(
      `INSERT INTO agent (
         workspace_id, name, description, runtime_mode, runtime_config, visibility, status,
         max_concurrent_tasks, owner_id, runtime_id, instructions, custom_env, custom_args,
         permission_mode, kind, disabled_runtime_skills, conversation_starters,
         tool_details_visibility, tenant_id, scope_type, scope_id, lifecycle_status,
         manager_user_id, created_by, legacy_invocation, model
       )
       VALUES (
         $1::uuid, $2, '', 'local', '{}'::jsonb, 'private', 'offline',
         1, $3::uuid, $4::uuid, '', '{}'::jsonb, '[]'::jsonb,
         'private', 'user', '[]'::jsonb, '[]'::jsonb,
         'everyone', $5::uuid, $6, $7::uuid, $8,
         $3::uuid, $3::uuid, false, 'claude-sonnet-4'
       )
       RETURNING id::text`,
      [
        input.workspaceId,
        input.name,
        ownerId,
        runtimeId,
        input.tenantId,
        scopeType,
        scopeId,
        input.lifecycleStatus ?? "active",
      ],
    );
    return { id: res.rows[0].id as string, runtimeId, ownerId };
  });
}

export async function markProjectLegacy(
  projectId: string,
  options: { legacy: boolean; visibility?: string } = { legacy: true },
): Promise<void> {
  await withDb(async (db) => {
    await db.query(
      `UPDATE project SET legacy_access = $2, visibility = COALESCE($3::text, visibility) WHERE id = $1::uuid`,
      [projectId, options.legacy, options.visibility ?? null],
    );
  });
}

export async function removeProjectMember(projectId: string, userId: string): Promise<void> {
  await withDb(async (db) => {
    await db.query(`DELETE FROM project_member WHERE project_id = $1::uuid AND user_id = $2::uuid`, [
      projectId,
      userId,
    ]);
  });
}

export async function addProjectMember(projectId: string, workspaceId: string, userId: string): Promise<void> {
  await withDb(async (db) => {
    await db.query(
      `INSERT INTO project_member (workspace_id, project_id, user_id)
       VALUES ($1::uuid, $2::uuid, $3::uuid)
       ON CONFLICT (project_id, user_id) DO NOTHING`,
      [workspaceId, projectId, userId],
    );
  });
}

export async function stampTenantInvitationAccepted(
  tenantId: string,
  email: string,
  role: "admin" | "member",
): Promise<{ id: string }> {
  // Insert an invitation row directly when platform create already returned an
  // invitation we cannot recover by id. Used only to test accept/decline.
  return withDb(async (db) => {
    const res = await db.query(
      `INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
       SELECT $1::uuid, (SELECT id FROM "user" WHERE lower(email) = lower($2)), lower($2), $3, 'pending', now() + interval '7 days'
       RETURNING id::text`,
      [tenantId, email, role],
    );
    return { id: res.rows[0].id as string };
  });
}

export async function saveScreenshot(page: Page, name: string): Promise<string> {
  const dir = process.env.E2E_ARTIFACT_DIR || join("artifacts", "tenant-saas");
  mkdirSync(dir, { recursive: true });
  const path = join(dir, `${name}.png`);
  await page.screenshot({ path, fullPage: true });
  return path;
}

export async function expectStatus(
  res: Response,
  expected: number,
  label: string,
): Promise<string> {
  const body = await res.text();
  expect(res.status, `${label}: ${body}`).toBe(expected);
  return body;
}
