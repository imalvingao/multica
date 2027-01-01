import { randomUUID } from "node:crypto";
import { expect, type Page } from "@playwright/test";
import { API_BASE, TestApiClient } from "./fixtures";
import { addTenantMembership, seedAgent, withDb } from "./tenant-helpers";

export type SplitLayout = "classic" | "multica_v1";

export interface SplitScope {
  kind: "workspace";
  tenant_id: string;
  workspace_id: string;
}

export interface SeededSplitWorkspace {
  workspace: { id: string; name: string; slug: string };
  tenantId: string;
  scope: SplitScope;
  userId: string;
  email: string;
  token: string;
}

export function unwrap<T = Record<string, unknown>>(body: unknown): T {
  if (body && typeof body === "object" && "data" in (body as Record<string, unknown>)) {
    return (body as Record<string, unknown>).data as T;
  }
  return body as T;
}

export async function collabRequest(
  token: string,
  ctx: Pick<SeededSplitWorkspace, "tenantId" | "workspace">,
  method: string,
  path: string,
  opts: { body?: unknown; ifMatch?: string; idempotencyKey?: string } = {},
): Promise<{ status: number; json: any; text: string }> {
  const headers: Record<string, string> = {
    Authorization: `Bearer ${token}`,
    "X-Tenant-ID": ctx.tenantId,
    "X-Workspace-ID": ctx.workspace.id,
    Accept: "application/json",
  };
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  if (opts.ifMatch !== undefined) headers["If-Match"] = opts.ifMatch;
  if (method !== "GET") headers["Idempotency-Key"] = opts.idempotencyKey ?? randomUUID();
  const res = await fetch(`${API_BASE}${path}`, {
    method,
    headers,
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
  });
  const text = await res.text();
  let json: any = null;
  try {
    json = text ? JSON.parse(text) : null;
  } catch {
    json = null;
  }
  return { status: res.status, json, text };
}

export async function collabOk(
  token: string,
  ctx: Pick<SeededSplitWorkspace, "tenantId" | "workspace">,
  method: string,
  path: string,
  opts: { body?: unknown; ifMatch?: string; idempotencyKey?: string } = {},
): Promise<any> {
  const res = await collabRequest(token, ctx, method, path, opts);
  expect(res.status, `${method} ${path}: ${res.status} ${res.text}`).toBeGreaterThanOrEqual(200);
  expect(res.status, `${method} ${path}: ${res.status} ${res.text}`).toBeLessThan(300);
  return unwrap(res.json);
}

async function seedWorkspace(api: TestApiClient, name: string, slug: string) {
  const userId = api.getUserId();
  const workspace = await withDb(async (db) => {
    const tenant = await db.query(
      `SELECT id::text FROM tenant WHERE source = 'migration' ORDER BY created_at LIMIT 1`,
    );
    expect(tenant.rowCount, "default migration tenant").toBe(1);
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
    return { workspace: row, tenantId };
  });
  api.setWorkspaceId(workspace.workspace.id);
  api.setWorkspaceSlug(workspace.workspace.slug);
  await addTenantMembership(workspace.tenantId, api.getEmail()!, "admin");
  return workspace;
}

export async function seedSplitWorkspace(
  api: TestApiClient,
  name: string,
  slug: string,
): Promise<SeededSplitWorkspace> {
  const { workspace, tenantId } = await seedWorkspace(api, name, slug);
  const scope: SplitScope = { kind: "workspace", tenant_id: tenantId, workspace_id: workspace.id };
  return {
    workspace,
    tenantId,
    scope,
    userId: api.getUserId()!,
    email: api.getEmail()!,
    token: api.getToken()!,
  };
}

/** Install auth token and layout override before the page bootstraps. */
export async function preparePage(page: Page, seeded: SeededSplitWorkspace, layout: SplitLayout) {
  await page.addInitScript(
    ({ token, userId, layout }) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      if (layout === "classic") {
        localStorage.setItem(
          "multica_v1_layout_override",
          JSON.stringify({ state: { classicByUserId: { [userId]: true } }, version: 0 }),
        );
      } else {
        localStorage.removeItem("multica_v1_layout_override");
      }
    },
    { token: seeded.token, userId: seeded.userId, layout },
  );
}

export async function expectLayout(page: Page, layout: SplitLayout) {
  await expect(page.locator('[data-testid="collab-shell"]')).toBeVisible({ timeout: 45000 });
  if (layout === "classic") {
    await expect(page.locator('[data-slot="app-rail"]')).toBeVisible({ timeout: 30000 });
    await expect(page.locator('[data-slot="v1-sidebar"]')).toHaveCount(0);
  } else {
    await expect(page.locator('[data-slot="v1-sidebar"]')).toBeVisible({ timeout: 30000 });
    await expect(page.locator('[data-slot="app-rail"]')).toHaveCount(0);
  }
}

export async function seedDefaultTemplate(seeded: SeededSplitWorkspace) {
  return collabOk(seeded.token, seeded, "POST", "/api/collab/v1/templates/default", {
    body: { scope: seeded.scope },
  });
}

export async function createRequirementOnly(
  seeded: SeededSplitWorkspace,
  title: string,
): Promise<{ requirement: any; refresh: () => Promise<any> }> {
  await seedDefaultTemplate(seeded);
  const created = unwrap(
    (
      await collabRequest(seeded.token, seeded, "POST", "/api/collab/v1/requirements", {
        body: {
          scope: seeded.scope,
          type: "requirement",
          title,
          owner: seeded.userId,
          values: { goal: `Goal for ${title}` },
        },
      })
    ).json,
  );
  let req = created;
  const refresh = async () => {
    const latest = unwrap(
      await collabOk(seeded.token, seeded, "GET", `/api/collab/v1/requirements/${req.id}`),
    );
    req = latest;
    return latest;
  };
  await refresh();
  return { requirement: req, refresh };
}

export async function createEligibleRequirement(
  seeded: SeededSplitWorkspace,
  title: string,
): Promise<{ requirement: any; baselineId: string }> {
  const { refresh } = await createRequirementOnly(seeded, title);
  let req = await refresh();
  for (const to of ["clarifying", "reviewing", "to_baseline_confirm"]) {
    const res = await collabRequest(
      seeded.token,
      seeded,
      "POST",
      `/api/collab/v1/requirements/${req.id}/transition`,
      { body: { to }, ifMatch: `"${req.rev}"` },
    );
    expect(res.status, `transition ${to}: ${res.text}`).toBeGreaterThanOrEqual(200);
    expect(res.status, `transition ${to}: ${res.text}`).toBeLessThan(300);
    req = await refresh();
  }
  const review = await collabRequest(
    seeded.token,
    seeded,
    "POST",
    `/api/collab/v1/requirements/${req.id}/reviews`,
    { body: { result: "passed", opinion: "E2E review passed" }, ifMatch: `"${req.rev}"` },
  );
  expect(review.status, `review: ${review.text}`).toBeGreaterThanOrEqual(200);
  expect(review.status, `review: ${review.text}`).toBeLessThan(300);
  req = await refresh();
  const baseline = unwrap(
    await collabOk(seeded.token, seeded, "POST", "/api/collab/v1/baselines", {
      body: {
        scope: seeded.scope,
        requirement_id: req.id,
        target: "baseline_confirmed",
        title: `${title} baseline`,
        snapshot: {
          title,
          goal: `Goal for ${title}`,
          target: "target",
          scope_boundary: "workspace",
          acceptance_criteria: ["criterion one"],
          priority: "high",
          constraints: ["none"],
          roles: [{ role: "reviewer", users: [seeded.userId] }],
          dependency_risks: ["none"],
          expected_at: "2027-01-15",
        },
      },
    }),
  );
  const confirm = await collabRequest(
    seeded.token,
    seeded,
    "POST",
    `/api/collab/v1/baselines/${baseline.id}/confirm`,
    { body: { proof: { type: "text", ref: "E2E proof" } }, ifMatch: `"${baseline.rev}"` },
  );
  expect(confirm.status, `confirm baseline: ${confirm.text}`).toBeGreaterThanOrEqual(200);
  expect(confirm.status, `confirm baseline: ${confirm.text}`).toBeLessThan(300);
  req = await refresh();
  for (const to of ["baselined", "handing_over", "in_development"]) {
    const res = await collabRequest(
      seeded.token,
      seeded,
      "POST",
      `/api/collab/v1/requirements/${req.id}/transition`,
      { body: { to }, ifMatch: `"${req.rev}"` },
    );
    expect(res.status, `transition ${to}: ${res.text}`).toBeGreaterThanOrEqual(200);
    expect(res.status, `transition ${to}: ${res.text}`).toBeLessThan(300);
    req = await refresh();
  }
  return { requirement: req, baselineId: baseline.id };
}

export async function createEpic(
  seeded: SeededSplitWorkspace,
  baselineId: string,
  title: string,
): Promise<any> {
  return collabOk(seeded.token, seeded, "POST", "/api/collab/v1/epics", {
    body: { scope: seeded.scope, title, baseline: baselineId, owner: seeded.userId },
  });
}

export async function createStory(
  seeded: SeededSplitWorkspace,
  epicId: string,
  title: string,
): Promise<any> {
  return collabOk(seeded.token, seeded, "POST", "/api/collab/v1/stories", {
    body: {
      scope: seeded.scope,
      epic: epicId,
      type: "user_story",
      title,
      description: `Description for ${title}`,
      owner: seeded.userId,
    },
  });
}

export async function getOptions(
  seeded: SeededSplitWorkspace,
  kind: string,
  id: string,
  extra = "",
): Promise<any> {
  return collabOk(
    seeded.token,
    seeded,
    "GET",
    `/api/collab/v1/split/options?kind=${kind}&id=${id}${extra}`,
  );
}

export async function getTrace(
  seeded: SeededSplitWorkspace,
  kind: string,
  id: string,
): Promise<any> {
  return collabOk(
    seeded.token,
    seeded,
    "GET",
    `/api/collab/v1/split/trace?kind=${kind}&id=${id}`,
  );
}

export async function listEvents(
  seeded: SeededSplitWorkspace,
  entity: string,
): Promise<any[]> {
  const res = await collabOk(
    seeded.token,
    seeded,
    "GET",
    `/api/collab/v1/events?entity=${encodeURIComponent(entity)}&limit=100`,
  );
  if (Array.isArray(res)) return res;
  return (res?.items ?? res?.events ?? []) as any[];
}

export async function seedIneligibleAgent(
  api: TestApiClient,
  seeded: SeededSplitWorkspace,
  name: string,
): Promise<{ id: string; runtimeId: string; ownerId: string }> {
  return seedAgent(api, {
    workspaceId: seeded.workspace.id,
    tenantId: seeded.tenantId,
    name,
    ownerEmail: seeded.email,
  });
}

/** Clean up a seeded split workspace and its tenant membership rows. */
export async function cleanupSplitWorkspace(
  api: TestApiClient,
  seeded: SeededSplitWorkspace | null,
  extraUserIds: string[] = [],
) {
  try {
    await api.deleteWorkspace();
  } catch {
    // Fall through to direct cleanup so repeated runs do not leak workspaces.
  }
  await withDb(async (db) => {
    await db.query(`DELETE FROM workspace WHERE id = $1::uuid`, [seeded?.workspace.id ?? ""]).catch(() => {});
    if (seeded) {
      for (const userId of [seeded.userId, ...extraUserIds]) {
        await db
          .query(
            `DELETE FROM tenant_membership WHERE tenant_id = $1::uuid AND user_id = $2::uuid`,
            [seeded.tenantId, userId],
          )
          .catch(() => {});
      }
    }
  });
}
