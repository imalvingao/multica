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

test("collab and setup menus stay vertical, setup lives in settings, and notices stays top-level", async ({
  page,
  browser,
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

    // Setup is no longer a first-level entry on the classic rail.
    await page.goto(`/${slug}/issues`, { waitUntil: "domcontentloaded" });
    const rail = page.locator('[data-slot="app-rail"]');
    await expect(rail).toBeVisible({ timeout: 30000 });
    await expect(rail.locator('[data-rail-item="init"]')).toHaveCount(0);
    await expect(rail.locator('a[data-space="init"]')).toHaveCount(0);

    // Legacy /init links redirect into Settings with tab, anchor and extra
    // query parameters preserved; Settings hosts the migrated groups.
    await page.goto(`/${slug}/init?tab=code&section=github&keep=1`, {
      waitUntil: "domcontentloaded",
    });
    await expect(page).toHaveURL(
      new RegExp(`/${slug}/settings\\?(?=.*tab=code)(?=.*section=github)(?=.*keep=1)`),
    );
    const settingsNav = page
      .locator('[data-slot="settings-nav"], [data-slot="v1-settings-sidebar"]')
      .first();
    await expect(settingsNav).toBeVisible({ timeout: 30000 });
    await expect(
      settingsNav.locator('[data-mc="nav-item"][aria-current="page"]'),
    ).toContainText("Code");
    const groups = await settingsNav
      .locator("[data-settings-group]")
      .evaluateAll((nodes) =>
        nodes.map((node) => (node as HTMLElement).dataset.settingsGroup ?? ""),
      );
    expect(groups.indexOf("personal")).toBeLessThan(groups.indexOf("workspace"));
    expect(groups.indexOf("workspace")).toBeLessThan(groups.indexOf("integrations"));
    if (groups.includes("enterprise")) {
      expect(groups.indexOf("workspace")).toBeLessThan(groups.indexOf("enterprise"));
      expect(groups.indexOf("enterprise")).toBeLessThan(groups.indexOf("integrations"));
    }
    if (groups.includes("device")) {
      expect(groups.indexOf("integrations")).toBeLessThan(groups.indexOf("device"));
    }
    await expect(settingsNav.locator('[data-settings-group="integrations"]')).toContainText(
      "Developer access",
    );

    await page.goto(`/${slug}/init`, { waitUntil: "domcontentloaded" });
    await expect(page).toHaveURL(new RegExp(`/${slug}/settings\\?tab=code$`));
    await expect(
      settingsNav.locator('[data-mc="nav-item"][aria-current="page"]'),
    ).toContainText("Code");

    // Invalid or web-invisible legacy tabs fall back to the first migrated
    // Setup tab instead of the personal Profile tab.
    await page.goto(`/${slug}/init?tab=not-a-real-tab`, {
      waitUntil: "domcontentloaded",
    });
    await expect(page).toHaveURL(new RegExp(`/${slug}/settings\\?tab=code$`));
    await expect(
      settingsNav.locator('[data-mc="nav-item"][aria-current="page"]'),
    ).toContainText("Code");
    await page.goto(`/${slug}/init?tab=daemon&keep=1`, {
      waitUntil: "domcontentloaded",
    });
    await expect(page).toHaveURL(
      new RegExp(`/${slug}/settings\\?tab=code&keep=1$`),
    );
    await expect(
      settingsNav.locator('[data-mc="nav-item"][aria-current="page"]'),
    ).toContainText("Code");

    // Guests have no Code tab; bare /init lands on Developer access.
    const guestEmail = `menu-guest-${run}@localhost`;
    const guest = new TestApiClient();
    await guest.login(guestEmail, "Menu guest");
    await guest.markUserOnboarded();
    await api.addMemberByEmail(guestEmail, "guest");
    const guestContext = await browser.newContext({
      baseURL: new URL(page.url()).origin,
      viewport: { width: 1280, height: 900 },
    });
    try {
      await guestContext.addInitScript((token) => {
        localStorage.setItem("multica_token", token);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, guest.getToken()!);
      const guestPage = await guestContext.newPage();
      await guestPage.goto(`/${slug}/init`, { waitUntil: "domcontentloaded" });
      await expect(guestPage).toHaveURL(
        new RegExp(`/${slug}/settings\\?tab=access$`),
      );
      const guestNav = guestPage
        .locator('[data-slot="settings-nav"], [data-slot="v1-settings-sidebar"]')
        .first();
      await expect(guestNav).toBeVisible({ timeout: 30000 });
      await expect(
        guestNav.locator('[data-mc="nav-item"][aria-current="page"]'),
      ).toContainText("Developer access");
    } finally {
      await guestContext.close();
      await guest.cleanup();
    }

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
