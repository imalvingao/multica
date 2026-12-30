import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

const COLLAB_ORDER = [
  "overview",
  "requirements",
  "epics",
  "stories",
  "reviews",
  "checks",
  "acceptances",
  "changes",
  "baselines",
  "templates",
  "context",
  "history",
  "audit",
  "sync",
  "bindings",
  "orgs",
  "iterations",
  "releases",
];

test("collab and setup first-level menus stay vertical, default to overview, and notices stays a top-level entry", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  const api = new TestApiClient();
  const run = `${Date.now()}-${process.pid}`;
  await api.login(`menu-${run}@localhost`, "Menu test");
  const workspace = await api.ensureWorkspace("Menu test", `menu-${run}`);
  await api.markUserOnboarded();
  await page.addInitScript((token) => {
    localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken()!);
  const slug = workspace.slug;
  try {
    // Collab: exact 18-item order, overview default, single vertical column.
    await page.goto(`/${slug}/collab`, { waitUntil: "domcontentloaded" });
    await expect(page).toHaveURL(new RegExp(`/${slug}/collab/overview$`));
    const panel = page.locator('[data-slot="collab-nav-panel"]');
    await expect(panel).toBeVisible({ timeout: 30000 });
    const keys = await panel
      .locator("[data-collab-destination]")
      .evaluateAll((links) => links.map((link) => link.getAttribute("data-collab-destination")));
    expect(keys).toEqual(COLLAB_ORDER);
    await expect(page.locator('[data-slot="collab-nav"]')).toHaveCount(0);
    await expect(page.locator("[data-collab-destination]")).toHaveCount(18);
    await expect(panel.locator('[data-collab-destination="overview"]')).toHaveAttribute("href", `/${slug}/collab/overview`);
    await expect(panel.locator('[data-collab-destination="overview"]')).toHaveAttribute("aria-current", "page");
    await expect(panel.locator('[data-collab-destination="releases"]')).toHaveAttribute("data-active", "false");
    await expect(panel.locator('[data-collab-destination="releases"]')).not.toHaveAttribute("aria-current", "page");

    // Setup: one vertical Setup column; web has the integrations group only.
    await page.goto(`/${slug}/init`, { waitUntil: "domcontentloaded" });
    const initNav = page.locator('[data-slot="init-nav"]');
    await expect(initNav).toBeVisible({ timeout: 30000 });
    await expect(page.locator('[data-slot="init-nav"]')).toHaveCount(1);
    await expect(page.locator('[data-slot="collab-nav"]')).toHaveCount(0);
    await expect(initNav.locator("[data-init-group]")).toHaveCount(1);
    await expect(initNav.locator('[data-init-group="integrations"] [data-init-tab]')).toHaveCount(4);
    await expect(page.locator('[data-slot="init-reset-order"]')).toBeDisabled();

    // Notices: top-level rail entry, legacy path redirect keeps its query.
    const noticesLink = page.locator('[data-slot="app-rail"] a[data-space="notices"]');
    await expect(noticesLink).toBeVisible({ timeout: 30000 });
    await expect(noticesLink).toHaveAttribute("href", `/${slug}/notices`);
    await noticesLink.click();
    await expect(page).toHaveURL(new RegExp(`/${slug}/notices$`));
    await page.goto(`/${slug}/collab/notices?state=unread`, { waitUntil: "domcontentloaded" });
    await expect(page).toHaveURL(new RegExp(`/${slug}/notices\\?state=unread$`));
  } finally {
    await api.deleteWorkspace();
  }
});
