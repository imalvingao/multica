// Scenario for scripts/motion/capture.mjs: reordering Setup page menu tabs
// (horizontal drag and drop) and resetting the order.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/init-menu.mjs --out ../motion/init-menu"
//
// Works against any default `make up` workspace without extra fixtures.
// Covers normal motion, OS `prefers-reduced-motion: reduce`, and records a 2x
// GIF of dragging a tab and resetting the order.

const viewport = { width: 1240, height: 800 };
const NAV = '[data-slot="init-nav"]';
const SORTABLE = '[aria-roledescription="sortable"]';
const PAST_SLOT = 8;

async function openSetup(open, options = {}) {
  const page = await open("/init", { viewport, ...options });
  await page.waitForSelector(`${NAV} li[data-init-tab]`, { timeout: 30000 });
  await page.waitForTimeout(1000); // fonts and entry transitions
  const count = await page.evaluate(() => {
    const rows = [...document.querySelectorAll('[data-init-group="integrations"] li[data-init-tab]')];
    rows.forEach((row, i) => row.setAttribute("data-probe", String(i)));
    return rows.length;
  });
  if (count < 3) throw new Error(`init menu needs 3 integration tabs, found ${count}`);
  return page;
}

async function dragPastThirdSlot(page) {
  const handle = page.locator('[data-probe="0"] ' + SORTABLE).first();
  const from = await handle.boundingBox();
  const first = await page.locator('[data-probe="0"]').boundingBox();
  const third = await page.locator('[data-probe="2"]').boundingBox();
  const x = from.x + from.width / 2;
  const y = from.y + from.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 8, y, { steps: 3 });
  await page.mouse.move(x + third.x - first.x + PAST_SLOT, y + 6, { steps: 14 });
  await page.waitForTimeout(350); // the tabs that make room finish moving
}

export default async function initMenu({ open, sample, record, check, checks }) {
  const { track, monotonic, animated, instant } = checks;

  for (const reducedMotion of [false, true]) {
    const label = reducedMotion ? "reduced motion" : "motion";
    const page = await openSetup(open, { reducedMotion });
    await dragPastThirdSlot(page);
    const frames = await sample(
      page,
      label,
      {
        dragged: '[data-probe="0"]',
        second: '[data-probe="1"]',
        third: '[data-probe="2"]',
      },
      () => page.mouse.up(),
    );
    const x = track(frames, "dragged", "x");
    check(`${label}: dragged tab glides to its slot`, monotonic(x));
    check(`${label}: ${reducedMotion ? "lands at once" : "glides"}`, reducedMotion ? instant(x) : animated(x));
    for (const row of ["second", "third"]) {
      check(`${label}: ${row} tab stays still`, monotonic(track(frames, row, "x")));
    }
    await page.close();
  }

  const page = await openSetup(open);
  const nav = await page.locator(NAV).boundingBox();
  await record(page, "init-menu-reorder", { x: nav.x - 8, y: nav.y - 8, width: nav.width + 16, height: nav.height + 16 }, async () => {
    await dragPastThirdSlot(page);
    await page.mouse.up();
    await page.waitForTimeout(450);
    await page.locator('[data-slot="init-reset-order"]').click();
    await page.waitForTimeout(450);
  });
}
