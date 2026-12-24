import { expect, test } from "@playwright/test";
import { loginApi, openAuthed, saveScreenshot, seedLegacyWorkspace } from "./tenant-helpers";

/**
 * E2E-06 legacy regression smoke.
 *
 * Runs against a real server with MULTICA_TENANT_MODE=legacy. The existing
 * workspace/issue flow must keep working and the web client must not call the
 * new tenant/platform/onboarding APIs while navigating normal legacy pages.
 */

const RUN = `${process.env.TEST_WORKER_INDEX ?? "0"}-${process.env.E2E_RUN_ID ?? `${Date.now().toString(36)}-${process.pid.toString(36)}`}`;

test("E2E-06 legacy mode keeps workspace/issues working and does not call tenant APIs", async ({
  page,
}) => {
  const cfgRes = await fetch(
    `${process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`}/api/config`,
  );
  expect(cfgRes.ok).toBe(true);
  const cfg = (await cfgRes.json()) as { tenant_mode: string; onboarding_enabled: boolean };
  expect(cfg.tenant_mode).toBe("legacy");
  expect(cfg.onboarding_enabled).toBe(false);

  const api = await loginApi(`e2e-legacy-${RUN}@multica.ai`, "E2E Legacy User");
  const workspace = await seedLegacyWorkspace(
    api,
    `E2E Legacy Workspace ${RUN}`,
    `e2e-legacy-ws-${RUN}`,
  );
  const issueTitle = `E2E Legacy Issue ${RUN}`;
  await api.createIssue(issueTitle, { workspace_id: workspace.id });

  const newApiCalls: string[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (
      path.startsWith("/api/tenants") ||
      path.startsWith("/api/platform") ||
      path.startsWith("/api/onboarding")
    ) {
      newApiCalls.push(path);
    }
  });

  await openAuthed(page, api.getToken()!, `/${workspace.slug}/issues`);
  await expect(page.getByRole("button", { name: "New Issue" }).first()).toBeVisible();
  await expect(page.getByText(issueTitle)).toBeVisible();
  await saveScreenshot(page, "e2e-06-legacy-issues");

  // The legacy switcher keeps its flat list (no enterprise group headings).
  await page.getByRole("button", { name: "Switch workspace" }).click();
  await expect(page.getByRole("menu")).toBeVisible();
  await expect(page.locator('[data-testid^="workspace-group-"]')).toHaveCount(0);
  await page.keyboard.press("Escape");

  // Legacy hides the tenant console and apply flow and does not fetch them.
  await page.goto("/apply", { waitUntil: "domcontentloaded" });
  await expect(
    page.getByText("This action is not available in migration verification mode."),
  ).toBeVisible();
  await saveScreenshot(page, "e2e-06-legacy-apply-unavailable");

  await page.goto("/tenants", { waitUntil: "domcontentloaded" });
  await expect(
    page.getByText("This action is not available in migration verification mode."),
  ).toBeVisible();
  await expect(page.getByRole("heading", { name: "Tenant console" })).toBeVisible();

  expect(newApiCalls, `legacy page requested tenant APIs: ${newApiCalls.join(", ")}`).toEqual([]);
});
