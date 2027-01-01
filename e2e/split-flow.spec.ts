import { expect, test, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import { addTenantMembership, addWorkspaceMember } from "./tenant-helpers";
import {
  cleanupSplitWorkspace,
  collabOk,
  collabRequest,
  createEligibleRequirement,
  createEpic,
  createRequirementOnly,
  createStory,
  expectLayout,
  getOptions,
  getTrace,
  listEvents,
  preparePage,
  seedIneligibleAgent,
  seedSplitWorkspace,
  unwrap,
  type SeededSplitWorkspace,
  type SplitLayout,
} from "./split-helpers";

test.describe.configure({ mode: "serial" });

const LAYOUTS: SplitLayout[] = ["classic", "multica_v1"];

function artifactPath(name: string): string {
  const dir = process.env.E2E_ARTIFACT_DIR || "../artifacts/split";
  return `${dir}/${name}`;
}

async function shot(page: Page, name: string) {
  await page.screenshot({ path: artifactPath(name), fullPage: false });
}

async function saveDom(page: Page, name: string) {
  const fs = await import("node:fs");
  const path = artifactPath(name);
  fs.writeFileSync(path, await page.content(), "utf8");
}


async function expectIssueLayout(page: Page, layout: SplitLayout) {
  if (layout === "classic") {
    await expect(page.locator('[data-slot="app-rail"]')).toBeVisible({ timeout: 45000 });
    await expect(page.locator('[data-slot="v1-sidebar"]')).toHaveCount(0);
  } else {
    await expect(page.locator('[data-slot="v1-sidebar"]')).toBeVisible({ timeout: 45000 });
    await expect(page.locator('[data-slot="app-rail"]')).toHaveCount(0);
  }
}

async function openEntry(page: Page, testId = "split-entry-button") {
  const button = page.getByTestId(testId);
  await expect(button).toBeVisible({ timeout: 45000 });
  await expect(button).toBeEnabled({ timeout: 30000 });
  await button.click();
  await expect(page.getByTestId("split-sidebar")).toBeVisible({ timeout: 30000 });
  await expect(page.getByTestId("split-start-panel")).toBeVisible({ timeout: 30000 });
}

async function startManual(page: Page) {
  await expect(page.getByTestId("split-start-manual")).toBeEnabled({ timeout: 15000 });
  await page.getByTestId("split-start-manual").click();
  await expect(page.getByTestId("split-tree-editor")).toBeVisible({ timeout: 30000 });
  await expect(page.getByTestId("split-status")).toBeVisible();
}

async function addRootNode(
  page: Page,
  title: string,
  fields: { description?: string; criteria?: string } = {},
) {
  await page.getByTestId("split-add-root").click();
  await expect(page.getByTestId("split-node-editor")).toBeVisible();
  await page.getByTestId("split-title-input").fill(title);
  if (fields.description) {
    await page.locator("#split-description").fill(fields.description);
  }
  if (fields.criteria) {
    await page.locator("#split-criteria").fill(fields.criteria);
  }
  await expect(page.getByTestId("split-tree-editor")).toContainText(title);
}

async function confirmSplit(page: Page) {
  const confirmButton = page.getByTestId("split-confirm");
  await expect(confirmButton).toBeEnabled({ timeout: 20000 });
  const [response] = await Promise.all([
    page.waitForResponse(
      (res) =>
        res.request().method() === "POST" &&
        /\/api\/collab\/v1\/split\/batches\/[^/]+\/confirm$/.test(new URL(res.url()).pathname),
      { timeout: 30000 },
    ),
    confirmButton.click(),
  ]);
  const text = await response.text();
  expect(response.status(), `confirm response: ${text}`).toBe(200);
  let parsed: any = null;
  try {
    parsed = JSON.parse(text);
  } catch {
    parsed = null;
  }
  const batch = unwrap(parsed);
  await expect(page.getByTestId("split-result-list")).toBeVisible({ timeout: 30000 });
  return batch;
}

async function closeSidebar(page: Page) {
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("split-sidebar")).toBeHidden({ timeout: 15000 });
}

for (const layout of LAYOUTS) {
  test(`manual split chain requirement → epics → stories → main issue and sub-issue (${layout})`, async ({
    page,
  }) => {
    test.setTimeout(240_000);
    await page.setViewportSize({ width: 1440, height: 1000 });
    const api = new TestApiClient();
    const run = `${Date.now()}-${process.pid}-${layout}`;
    await api.login(`split-flow-${run}@localhost`, "Split Flow");
    await api.markUserOnboarded();
    let seeded: SeededSplitWorkspace | null = null;
    try {
      seeded = await seedSplitWorkspace(api, `Split Flow ${layout}`, `split-flow-${run}`);
      const { requirement } = await createEligibleRequirement(seeded, `Traceable requirement ${layout}`);
      const ineligibleAgent = await seedIneligibleAgent(api, seeded, `Ineligible ${layout}`);
      await preparePage(page, seeded, layout);
      const slug = seeded.workspace.slug;

      // Requirement detail: eligibility, restricted-runtime degradation, and manual path.
      const reqOptions = await getOptions(seeded, "requirement", requirement.id);
      expect(reqOptions.allowed, JSON.stringify(reqOptions)).toBe(true);
      expect(reqOptions.steps.map((s: any) => s.kind)).toEqual(
        expect.arrayContaining(["epic", "story", "issue"]),
      );
      for (const step of reqOptions.steps) {
        expect(step.manual_allowed).toBe(true);
        expect(step.agent_available).toBe(false);
        expect(step.agent_unavailable_reason).toBe("NO_ELIGIBLE_AGENT");
      }
      // The seeded agent has no restricted runtime capability; the backend rejects
      // selecting it for split generation instead of simulating a candidate run.
      const rejectedAgent = await collabRequest(seeded.token, seeded, "POST", "/api/collab/v1/split/batches", {
        body: {
          source: { kind: "requirement", id: requirement.id, rev: reqOptions.source_rev },
          snapshot_hash: reqOptions.snapshot_hash,
          steps: [{ kind: "epic", agent_id: ineligibleAgent.id }],
          include_children: false,
        },
      });
      expect(rejectedAgent.status, `ineligible agent create: ${rejectedAgent.text}`).toBe(422);
      expect(rejectedAgent.json?.code).toBe("ROLE_FORBIDDEN");

      await page.goto(`/${slug}/collab/requirements/${requirement.id}`, {
        waitUntil: "domcontentloaded",
      });
      await expectLayout(page, layout);
      await openEntry(page);
      await expect(page.getByTestId("split-baseline")).toContainText(reqOptions.baseline_id);
      await expect(page.getByTestId("split-start-agent")).toBeDisabled();
      await expect(page.getByTestId("split-start-panel")).toContainText(
        "No agent is configured; continue manually.",
      );
      await expect(page.getByTestId("split-step-agent-epic")).toContainText(/Manual prefill/i);
      await shot(page, `${layout}-01-requirement-start-panel.png`);
      await saveDom(page, `${layout}-01-requirement-start-panel.html`);
      await startManual(page);
      await addRootNode(page, `Epic Alpha ${layout}`, {
        description: `Description for Epic Alpha ${layout}`,
        criteria: "Criterion A\nCriterion B",
      });
      await addRootNode(page, `Epic Beta ${layout}`);
      // Add and delete a third node to cover candidate-tree delete before confirming.
      await addRootNode(page, `Epic Temp ${layout}`);
      await page.getByTestId("split-delete").click();
      await expect(page.getByTestId("split-tree-editor")).not.toContainText(`Epic Temp ${layout}`);
      await expect(page.getByTestId("split-validation-ok")).toBeVisible();
      await shot(page, `${layout}-02-requirement-manual-tree.png`);
      await saveDom(page, `${layout}-02-requirement-manual-tree.html`);

      const reqBatch = await confirmSplit(page);
      expect(reqBatch.status).toBe("committed");
      const epicResults = (reqBatch.result ?? []).filter((item: any) => item.kind === "epic");
      expect(epicResults).toHaveLength(2);
      await shot(page, `${layout}-03-requirement-confirmed.png`);
      await saveDom(page, `${layout}-03-requirement-confirmed.html`);
      await closeSidebar(page);

      // Requirement section reflects 1:N linked epics.
      const epicList = page.getByTestId("requirement-epic-list");
      await expect(epicList).toBeVisible({ timeout: 30000 });
      await expect(page.getByTestId(`requirement-epic-${epicResults[0].id}`)).toContainText(
        `Epic Alpha ${layout}`,
      );
      await expect(page.getByTestId(`requirement-epic-${epicResults[1].id}`)).toContainText(
        `Epic Beta ${layout}`,
      );
      await shot(page, `${layout}-04-requirement-linked-epics.png`);
      await saveDom(page, `${layout}-04-requirement-linked-epics.html`);

      // Bidirectional trace: requirement ↔ epics (1:N).
      const reqTrace = await getTrace(seeded, "requirement", requirement.id);
      const traceEpicNodes = reqTrace.nodes.filter((n: any) => n.kind === "epic");
      expect(traceEpicNodes.map((n: any) => n.id).sort()).toEqual(
        epicResults.map((item: any) => item.id).sort(),
      );
      const reqEdges = reqTrace.edges.filter((e: any) => e.type === "requirement_epic");
      expect(reqEdges).toHaveLength(2);

      // Epic detail: manual split creates 1:N stories.
      const epicId = epicResults[0].id;
      await page.goto(`/${slug}/collab/epics/${epicId}`, { waitUntil: "domcontentloaded" });
      await expectLayout(page, layout);
      await expect(page.getByTestId("epic-split-entry")).toBeVisible({ timeout: 45000 });
      await openEntry(page, "epic-split-entry");
      await startManual(page);
      await addRootNode(page, `Story One ${layout}`, {
        description: `Description for Story One ${layout}`,
      });
      await addRootNode(page, `Story Two ${layout}`);
      await expect(page.getByTestId("split-validation-ok")).toBeVisible();
      await shot(page, `${layout}-05-epic-manual-tree.png`);
      const storyBatch = await confirmSplit(page);
      const storyResults = (storyBatch.result ?? []).filter((item: any) => item.kind === "story");
      expect(storyResults).toHaveLength(2);
      await shot(page, `${layout}-06-epic-confirmed.png`);
      await saveDom(page, `${layout}-06-epic-confirmed.html`);
      await closeSidebar(page);

      // Epic page displays requirement/baseline and the linked stories.
      await expect(page.getByText(`Story One ${layout}`).first()).toBeVisible({ timeout: 30000 });
      await expect(page.getByText(`Story Two ${layout}`).first()).toBeVisible({ timeout: 30000 });
      await expect(page.getByText(`Traceable requirement ${layout}`).first()).toBeVisible();
      await expect(page.getByText(reqOptions.baseline_id).first()).toBeVisible();
      await shot(page, `${layout}-06b-epic-linked-stories.png`);
      await saveDom(page, `${layout}-06b-epic-linked-stories.html`);

      const epicTrace = await getTrace(seeded, "epic", epicId);
      expect(epicTrace.nodes.filter((n: any) => n.kind === "story")).toHaveLength(2);
      const epicStoryEdges = epicTrace.edges.filter((e: any) => e.type === "epic_story");
      expect(epicStoryEdges).toHaveLength(2);
      expect(epicStoryEdges.every((e: any) => e.to === `epic/${epicId}`)).toBe(true);
      expect(
        epicTrace.edges.some(
          (e: any) =>
            e.type === "requirement_epic" &&
            e.from === `epic/${epicId}` &&
            e.to === `requirement/${requirement.id}`,
        ),
      ).toBe(true);

      // Story detail: create main issue through manual split.
      const storyId = storyResults[0].id;
      await page.goto(`/${slug}/collab/stories/${storyId}`, { waitUntil: "domcontentloaded" });
      await expectLayout(page, layout);
      await openEntry(page);
      await startManual(page);
      await addRootNode(page, `Main issue for ${layout}`, {
        description: `Main issue description ${layout}`,
        criteria: "Main issue criterion",
      });
      await expect(page.getByTestId("split-validation-ok")).toBeVisible();
      await shot(page, `${layout}-07-story-manual-tree.png`);
      const issueBatch = await confirmSplit(page);
      const issueResults = (issueBatch.result ?? []).filter((item: any) =>
        ["issue", "sub_issue"].includes(item.kind),
      );
      expect(issueResults).toHaveLength(1);
      expect(issueResults[0].kind).toBe("issue");
      await shot(page, `${layout}-08-story-issue-confirmed.png`);
      await saveDom(page, `${layout}-08-story-issue-confirmed.html`);
      await closeSidebar(page);

      // Story ↔ main issue bidirectional UI: open primary link.
      const primaryLink = page.getByTestId("split-open-primary");
      await expect(primaryLink).toBeVisible({ timeout: 30000 });
      await expect(page.getByTestId("split-entry-button")).toContainText(/sub-issue/i);
      await expect(page.getByText(`Traceable requirement ${layout}`).first()).toBeVisible();
      await expect(page.getByText(epicId).first()).toBeVisible();
      await expect(page.getByText(issueResults[0].code).first()).toBeVisible({ timeout: 30000 });
      await shot(page, `${layout}-09-story-primary-link.png`);
      await saveDom(page, `${layout}-09-story-primary-link.html`);

      // Optional execution sub-issue append on the same story.
      await openEntry(page);
      await startManual(page);
      await addRootNode(page, `Execution sub-issue ${layout}`);
      await expect(page.getByTestId("split-validation-ok")).toBeVisible();
      const subBatch = await confirmSplit(page);
      const subResults = (subBatch.result ?? []).filter((item: any) => item.kind === "sub_issue");
      expect(subResults).toHaveLength(1);
      await shot(page, `${layout}-10-story-subissue-confirmed.png`);
      await closeSidebar(page);

      // Open primary issue detail and verify trace source card.
      await page.goto(`/${slug}/issues/${issueResults[0].code}`, { waitUntil: "domcontentloaded" });
      await expectIssueLayout(page, layout);
      const sourceCard = page.getByTestId("issue-source-card");
      await expect(sourceCard).toBeVisible({ timeout: 45000 });
      await expect(page.getByTestId("issue-source-node-requirement")).toBeVisible();
      await expect(page.getByTestId("issue-source-node-epic")).toBeVisible();
      await expect(
        page.getByTestId("issue-source-node-story").filter({ hasText: `Story One ${layout}` }),
      ).toBeVisible();
      await expect(page.getByTestId("issue-source-primary")).toBeVisible();
      await expect(page.getByTestId("issue-source-card").locator(`a[data-testid="issue-source-link-story"][href$="/collab/stories/${storyId}"]`)).toBeVisible();
      await shot(page, `${layout}-11-issue-source-card.png`);
      await saveDom(page, `${layout}-11-issue-source-card.html`);

      // Status mapping default-on + process event echo: story done → epic done → requirement done.
      const completeStory = async (id: string, label: string) => {
        const current = await collabOk(seeded!.token, seeded!, "GET", `/api/collab/v1/stories/${id}`);
        const rev = current.rev ?? current.story?.rev;
        expect(rev, `${label} rev`).toBeTruthy();
        const res = await collabRequest(
          seeded!.token,
          seeded!,
          "PATCH",
          `/api/collab/v1/stories/${id}`,
          { body: { state: "done" }, ifMatch: `"${rev}"` },
        );
        expect(res.status, `patch ${label}: ${res.text}`).toBeGreaterThanOrEqual(200);
        expect(res.status, `patch ${label}: ${res.text}`).toBeLessThan(300);
      };
      const betaStory = await createStory(seeded, epicResults[1].id, `Beta closure story ${layout}`);
      for (const story of storyResults) {
        await completeStory(story.id, `story ${story.code}`);
      }
      const epicAfter = await collabOk(seeded.token, seeded, "GET", `/api/collab/v1/epics/${epicId}`);
      expect(epicAfter.state ?? epicAfter.epic?.state).toBe("done");
      await completeStory(betaStory.id, "beta story");
      const epicBetaAfter = await collabOk(
        seeded.token,
        seeded,
        "GET",
        `/api/collab/v1/epics/${epicResults[1].id}`,
      );
      expect(epicBetaAfter.state ?? epicBetaAfter.epic?.state).toBe("done");
      const reqAfter = await collabOk(seeded.token, seeded, "GET", `/api/collab/v1/requirements/${requirement.id}`);
      const reqState = reqAfter.state ?? reqAfter.requirement?.state;
      expect(["done", "in_development"]).toContain(reqState);
      const traceAfter = await getTrace(seeded, "requirement", requirement.id);
      expect(traceAfter.progress?.value).toBe("done");
      const reqEvents = await listEvents(seeded, `requirement:${requirement.id}`);
      expect(reqEvents.some((e: any) => e.type === "split.progress.changed")).toBe(true);
      const batchEvents = await listEvents(seeded, `split_batch:${reqBatch.id}`);
      expect(batchEvents.some((e: any) => e.type === "split.confirmed")).toBe(true);
      await page.goto(`/${slug}/collab/requirements/${requirement.id}`, {
        waitUntil: "domcontentloaded",
      });
      await expectLayout(page, layout);
      await expect(page.getByTestId("split-dev-status")).toBeVisible({ timeout: 45000 });
      await expect(page.getByTestId("split-dev-status-value")).toContainText(/done/i, {
        timeout: 15000,
      });
      await expect(page.getByTestId("split-flow-state")).toBeVisible();
      await shot(page, `${layout}-12-requirement-status-mapping.png`);
      await saveDom(page, `${layout}-12-requirement-status-mapping.html`);
    } finally {
      await cleanupSplitWorkspace(api, seeded);
    }
  });

  test(`baseline gate, guest read-only, unreadable source, and old-page regression (${layout})`, async ({
    page,
  }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1440, height: 1000 });
    const api = new TestApiClient();
    const run = `${Date.now()}-${process.pid}-gate-${layout}`;
    await api.login(`split-gate-${run}@localhost`, "Split Gate");
    await api.markUserOnboarded();
    let seeded: SeededSplitWorkspace | null = null;
    const extraUserIds: string[] = [];
    try {
      seeded = await seedSplitWorkspace(api, `Split Gate ${layout}`, `split-gate-${run}`);
      const { requirement } = await createRequirementOnly(seeded, `Draft requirement ${layout}`);
      const slug = seeded.workspace.slug;

      // Draft requirement without review/baseline: entry is disabled with fix links.
      const blockedOptions = await getOptions(seeded, "requirement", requirement.id);
      expect(blockedOptions.allowed).toBe(false);
      const blockerCodes = (blockedOptions.blockers ?? []).map((b: any) => b.code);
      expect(blockerCodes).toEqual(expect.arrayContaining(["GATE_PENDING", "BASELINE_REQUIRED"]));

      const blockedCreate = await collabRequest(seeded.token, seeded, "POST", "/api/collab/v1/split/batches", {
        body: {
          source: { kind: "requirement", id: requirement.id, rev: blockedOptions.source_rev ?? requirement.rev },
          snapshot_hash: blockedOptions.snapshot_hash ?? "",
          steps: [{ kind: "epic", agent_id: null }],
          include_children: false,
        },
      });
      expect(blockedCreate.status, `blocked create: ${blockedCreate.text}`).toBeGreaterThanOrEqual(400);
      expect(["DENIED", "GATE_PENDING", "BASELINE_REQUIRED", "NOT_RD_ALLOWED"]).toContain(
        blockedCreate.json?.code,
      );

      await preparePage(page, seeded, layout);
      await page.goto(`/${slug}/collab/requirements/${requirement.id}`, {
        waitUntil: "domcontentloaded",
      });
      await expectLayout(page, layout);
      await expect(page.getByTestId("requirement-split-section")).toBeVisible({ timeout: 45000 });
      const entry = page.getByTestId("split-entry-button");
      await expect(entry).toBeDisabled();
      await expect(page.getByTestId("split-entry-reason")).toBeVisible();
      await expect(page.getByTestId("split-entry-reason")).not.toBeEmpty();
      const reviewFix = page.getByTestId("split-entry-fix-review");
      const baselineFix = page.getByTestId("split-entry-fix-baseline");
      await expect(reviewFix).toBeVisible();
      await expect(reviewFix).toHaveAttribute("href", /reviews/);
      await expect(baselineFix).toBeVisible();
      await expect(baselineFix).toHaveAttribute("href", /baselines/);
      await shot(page, `${layout}-20-baseline-gate.png`);
      await saveDom(page, `${layout}-20-baseline-gate.html`);

      // Guest (read-only role): can read options/trace by default, but every
      // split write is rejected by the backend and surfaced in the UI.
      const { requirement: eligibleRequirement, baselineId: eligibleBaselineId } =
        await createEligibleRequirement(seeded, `Guest eligible requirement ${layout}`);
      const guest = new TestApiClient();
      await guest.login(`split-guest-${run}@localhost`, "Split Guest");
      const guestId = await addWorkspaceMember(seeded.workspace.id, guest.getEmail()!, "guest");
      await addTenantMembership(seeded.tenantId, guest.getEmail()!, "guest");
      extraUserIds.push(guestId);
      const guestDraftOptions = await collabRequest(
        guest.getToken()!,
        seeded,
        "GET",
        `/api/collab/v1/split/options?kind=requirement&id=${requirement.id}`,
      );
      expect(guestDraftOptions.status).toBe(200);
      expect(guestDraftOptions.json?.data?.allowed).toBe(false);
      const guestEligibleOptions = await collabOk(
        guest.getToken()!,
        seeded,
        "GET",
        `/api/collab/v1/split/options?kind=requirement&id=${eligibleRequirement.id}`,
      );
      expect(guestEligibleOptions.allowed, JSON.stringify(guestEligibleOptions)).toBe(true);
      const guestCreate = await collabRequest(
        guest.getToken()!,
        seeded,
        "POST",
        "/api/collab/v1/split/batches",
        {
          body: {
            source: {
              kind: "requirement",
              id: eligibleRequirement.id,
              rev: guestEligibleOptions.source_rev ?? eligibleRequirement.rev,
            },
            snapshot_hash: guestEligibleOptions.snapshot_hash ?? "",
            steps: [{ kind: "epic", agent_id: null }],
            include_children: false,
          },
        },
      );
      expect(guestCreate.status, `guest create: ${guestCreate.text}`).toBe(403);
      expect(guestCreate.json?.code).toBe("DENIED");

      const guestView: SeededSplitWorkspace = {
        ...seeded,
        token: guest.getToken()!,
        userId: guestId,
        email: guest.getEmail()!,
      };
      await preparePage(page, guestView, layout);
      await page.goto(`/${slug}/collab/requirements/${eligibleRequirement.id}`, {
        waitUntil: "domcontentloaded",
      });
      // Restricted guests are redirected out of collaboration routes by the
      // dashboard guard: no collab shell, source section, entry or sidebar.
      await expect(page).not.toHaveURL(/\/collab\/requirements\//, { timeout: 45000 });
      await expect(page.getByTestId("collab-shell")).toHaveCount(0);
      await expect(page.getByTestId("requirement-split-section")).toHaveCount(0);
      await expect(page.getByTestId("split-entry-button")).toHaveCount(0);
      await expect(page.getByTestId("split-sidebar")).toHaveCount(0);
      await shot(page, `${layout}-21-guest-readonly.png`);
      await saveDom(page, `${layout}-21-guest-readonly.html`);

      // A user outside the workspace has no read permission: split options
      // answer hidden/denied and expose no object details.
      const outsider = new TestApiClient();
      await outsider.login(`split-outsider-${run}@localhost`, "Split Outsider");
      const outsiderOptions = await collabRequest(
        outsider.getToken()!,
        seeded,
        "GET",
        `/api/collab/v1/split/options?kind=requirement&id=${requirement.id}`,
      );
      expect([401, 403, 404]).toContain(outsiderOptions.status);
      expect(outsiderOptions.json?.data?.allowed).toBeUndefined();

      // Old issue pages still work under both layouts (manual create + detail).
      await preparePage(page, seeded, layout);
      await page.goto(`/${slug}/issues`, { waitUntil: "domcontentloaded" });
      await expectIssueLayout(page, layout);
      const newIssueButton = page.getByRole("button", { name: /New Issue/i }).first();
      await expect(newIssueButton).toBeVisible({ timeout: 45000 });
      await newIssueButton.click();
      const issueTitle = `Old page regression ${layout} ${run}`;
      const titleInput = page.getByRole("textbox", { name: /^Title\b|Issue title/i });
      await expect(titleInput).toBeVisible({ timeout: 15000 });
      await titleInput.fill(issueTitle);
      await page.getByRole("button", { name: "Create issue" }).click();
      await expect(page.getByText("Issue created", { exact: true })).toBeVisible({ timeout: 15000 });
      await page.getByRole("button", { name: "View issue" }).click();
      await expect(page).toHaveURL(/\/issues\/[\w-]+/);
      await expect(page.getByText(issueTitle).first()).toBeVisible({ timeout: 30000 });
      await expect(page.getByTestId("issue-source-card")).toHaveCount(0);
      await shot(page, `${layout}-22-old-issue-page.png`);
      await saveDom(page, `${layout}-22-old-issue-page.html`);

      // Existing manual epic creation/link path still works and links to the
      // confirmed baseline/requirement under both layouts.
      const manualEpicTitle = `Manual epic ${layout} ${run}`;
      await page.goto(`/${slug}/collab/epics`, { waitUntil: "domcontentloaded" });
      await expectLayout(page, layout);
      const newEpicButton = page.getByRole("button", { name: "New epic" }).first();
      await expect(newEpicButton).toBeVisible({ timeout: 45000 });
      await newEpicButton.click();
      const epicDialog = page.getByRole("dialog");
      await expect(epicDialog).toBeVisible();
      await epicDialog.locator("#collab-create-title").fill(manualEpicTitle);
      const baselineField = epicDialog.locator("#collab-create-baseline");
      await expect(baselineField).toBeVisible({ timeout: 15000 });
      if ((await baselineField.evaluate((el) => el.tagName)) === "SELECT") {
        await baselineField.selectOption(eligibleBaselineId);
      } else {
        await baselineField.fill(eligibleBaselineId);
      }
      await epicDialog.getByRole("button", { name: "Create", exact: true }).click();
      await expect(page.getByText("Epic created", { exact: true }).first()).toBeVisible({ timeout: 15000 });
      await expect(page.getByText(manualEpicTitle).first()).toBeVisible({ timeout: 30000 });
      await page.goto(`/${slug}/collab/requirements/${eligibleRequirement.id}`, {
        waitUntil: "domcontentloaded",
      });
      await expectLayout(page, layout);
      const linkedManualEpic = page
        .getByTestId("requirement-epic-list")
        .getByText(manualEpicTitle, { exact: true });
      await expect(linkedManualEpic).toBeVisible({ timeout: 30000 });
      const manualTrace = await getTrace(seeded, "requirement", eligibleRequirement.id);
      expect(
        manualTrace.nodes.some(
          (node: any) => node.kind === "epic" && node.title === manualEpicTitle,
        ),
      ).toBe(true);
      await shot(page, `${layout}-23-manual-epic-link.png`);
      await saveDom(page, `${layout}-23-manual-epic-link.html`);
    } finally {
      await cleanupSplitWorkspace(api, seeded, extraUserIds);
    }
  });

  test(`confirm failure retry reuses one idempotency key without duplicate stories (${layout})`, async ({
    page,
  }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width: 1440, height: 1000 });
    const api = new TestApiClient();
    const run = `${Date.now()}-${process.pid}-retry-${layout}`;
    await api.login(`split-retry-${run}@localhost`, "Split Retry");
    await api.markUserOnboarded();
    let seeded: SeededSplitWorkspace | null = null;
    try {
      seeded = await seedSplitWorkspace(api, `Split Retry ${layout}`, `split-retry-${run}`);
      const { baselineId } = await createEligibleRequirement(seeded, `Retry requirement ${layout}`);
      const epic = await createEpic(seeded, baselineId, `Retry epic ${layout}`);
      const epicId = epic.id ?? epic.epic?.id;
      expect(epicId).toBeTruthy();
      const epicOptions = await getOptions(seeded, "epic", epicId);
      expect(epicOptions.allowed, JSON.stringify(epicOptions)).toBe(true);
      const slug = seeded.workspace.slug;

      await preparePage(page, seeded, layout);
      await page.goto(`/${slug}/collab/epics/${epicId}`, { waitUntil: "domcontentloaded" });
      await expectLayout(page, layout);
      await expect(page.getByTestId("epic-split-entry")).toBeVisible({ timeout: 45000 });
      await openEntry(page, "epic-split-entry");
      await startManual(page);
      await addRootNode(page, `Retry story ${layout}`);

      const confirmKeys: string[] = [];
      let firstResponseStatus = 0;
      let firstCommitted: any = null;
      await page.route("**/api/collab/v1/split/batches/*/confirm", async (route) => {
        confirmKeys.push(route.request().headers()["idempotency-key"] ?? "");
        if (confirmKeys.length === 1) {
          // Let the real backend commit the confirm, then drop the browser
          // response so the user sees a retryable failure and submits again.
          const response = await route.fetch();
          firstResponseStatus = response.status();
          const text = await response.text();
          try {
            firstCommitted = unwrap(JSON.parse(text));
          } catch {
            firstCommitted = null;
          }
          await route.abort("failed");
          return;
        }
        await route.continue();
      });

      const confirmButton = page.getByTestId("split-confirm");
      await expect(confirmButton).toBeEnabled({ timeout: 20000 });
      await confirmButton.click();
      const sidebar = page.getByTestId("split-sidebar");
      await expect(sidebar.getByRole("alert").first()).toBeVisible({ timeout: 15000 });
      expect(firstResponseStatus).toBe(200);
      expect(confirmKeys[0]).toBeTruthy();
      await shot(page, `${layout}-30-confirm-failure.png`);
      await saveDom(page, `${layout}-30-confirm-failure.html`);

      await expect(confirmButton).toBeEnabled({ timeout: 15000 });
      const [secondResponse] = await Promise.all([
        page.waitForResponse(
          (res) =>
            res.request().method() === "POST" &&
            /\/api\/collab\/v1\/split\/batches\/[^/]+\/confirm$/.test(new URL(res.url()).pathname),
          { timeout: 30000 },
        ),
        confirmButton.click(),
      ]);
      const secondText = await secondResponse.text();
      expect(secondResponse.status(), `retry confirm: ${secondText}`).toBe(200);
      const secondCommitted = unwrap(JSON.parse(secondText));
      expect(confirmKeys).toHaveLength(2);
      expect(confirmKeys[1]).toBe(confirmKeys[0]);
      expect(firstCommitted?.status).toBe("committed");
      const firstStoryIds = (firstCommitted?.result ?? [])
        .filter((item: any) => item.kind === "story")
        .map((item: any) => item.id);
      const secondStoryIds = (secondCommitted.result ?? [])
        .filter((item: any) => item.kind === "story")
        .map((item: any) => item.id);
      expect(firstStoryIds).toHaveLength(1);
      expect(secondStoryIds).toEqual(firstStoryIds);
      await expect(page.getByTestId("split-result-list")).toBeVisible({ timeout: 30000 });
      await shot(page, `${layout}-31-confirm-retry-result.png`);
      await saveDom(page, `${layout}-31-confirm-retry-result.html`);
      await closeSidebar(page);

      const trace = await getTrace(seeded, "epic", epicId);
      expect(trace.nodes.filter((n: any) => n.kind === "story")).toHaveLength(1);
      await page.unroute("**/api/collab/v1/split/batches/*/confirm");
    } finally {
      await cleanupSplitWorkspace(api, seeded);
    }
  });
}
