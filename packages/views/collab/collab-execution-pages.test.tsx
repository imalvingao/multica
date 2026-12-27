// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { Release } from "@multica/core/collab";
import {
  MOCK_COLLAB_IDS as IDS,
  createCollabMockServer,
  createSeedIterations,
  createSeedReleases,
  type MockCollabServer,
} from "@multica/core/collab/mock";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { IterationDetailPage } from "./iteration-detail-page";
import { ReleaseDetailPage } from "./release-detail-page";
import { workspaceCollabPaths, type CollabPaths } from "./paths";
import { paths } from "@multica/core/paths";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

function wsPaths(): CollabPaths {
  return workspaceCollabPaths(paths.workspace("acme"));
}

const WORKSPACE = {
  id: IDS.workspace,
  slug: "acme",
  name: "Acme",
  tenant_id: IDS.tenant,
  issue_prefix: "COLL",
};

function install(server: MockCollabServer) {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
    listWorkspaces: async () => [WORKSPACE],
    listMembers: async () => [],
    listAgents: async () => [],
  } as unknown as ApiClient);
}

function makeAdapter(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/releases",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    openInNewTab: vi.fn(),
  };
}

function renderPage(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={makeAdapter()}>{ui}</NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
}

const VALID_PR = "99999999-9999-4999-8999-999999999912";

async function fillMergeForm(
  user: ReturnType<typeof userEvent.setup>,
  values: { status: string; commit: string; pr: string; proofRef: string },
) {
  await user.click(screen.getByTestId("merge-back-status-select"));
  await user.click(await screen.findByRole("option", { name: values.status }));
  if (values.commit) await user.type(screen.getByTestId("merge-back-commit-input"), values.commit);
  if (values.pr) await user.type(screen.getByTestId("merge-back-pr-input"), values.pr);
  if (values.proofRef) await user.type(screen.getByTestId("merge-back-proof-ref-input"), values.proofRef);
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("iteration execution view (T-07-C02, T-07-C03)", () => {
  it("renders period, progress, attributed stories, related versions and the master read-only marker", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<IterationDetailPage id={IDS.iteration1} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByRole("heading", { name: "Sprint 1" })).toBeInTheDocument();
    expect(await screen.findByTestId("iteration-execution-period")).toHaveTextContent("2026");
    expect(screen.getByTestId("iteration-master-readonly-badge")).toHaveTextContent(
      "Demand master (read only)",
    );
    expect(screen.getByTestId("iteration-master-readonly-hint")).toHaveTextContent(
      "Master fields come from demand management and are read only here.",
    );
    expect(screen.getByTestId("iteration-execution-progress")).toHaveTextContent("0 / 1");
    expect(screen.getByTestId(`iteration-execution-story-${IDS.story101}`)).toHaveTextContent(
      IDS.story101,
    );
    const releaseLink = within(
      screen.getByTestId(`iteration-execution-release-${IDS.release1}`),
    ).getByRole("link");
    expect(releaseLink).toHaveAttribute("href", `/acme/collab/releases/${IDS.release1}`);
    expect(releaseLink).toHaveTextContent("1.0.0");
    // The demand master overview remains visible alongside the execution view.
    expect(screen.getAllByText("Ship the execution planning projection").length).toBeGreaterThan(0);
    expect(screen.getByTestId(`iteration-requirement-${IDS.requirement1}`)).toBeInTheDocument();
  });

  it("shows execution-local attribution overlays and an empty versions state", async () => {
    const server = createCollabMockServer({
      releases: [createSeedReleases()[1]!],
      execution: {
        iterations: {
          [IDS.iteration1]: {
            story_ids: [IDS.story101, IDS.story102],
            progress: { total: 2, done: 1 },
          },
        },
      },
    });
    install(server);
    renderPage(<IterationDetailPage id={IDS.iteration1} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("iteration-execution-progress")).toHaveTextContent("1 / 2");
    expect(screen.getByTestId(`iteration-execution-story-${IDS.story101}`)).toBeInTheDocument();
    expect(screen.getByTestId(`iteration-execution-story-${IDS.story102}`)).toBeInTheDocument();
    expect(screen.getByTestId("iteration-execution-releases-empty")).toBeInTheDocument();
  });

  it("recovers from an execution projection load error via retry", async () => {
    const server = createCollabMockServer();
    let fail = true;
    setApiInstance({
      request: async (path: string, init?: RequestInit) => {
        if (fail && path.includes("/execution/")) throw new Error("offline");
        return server.client.request(path, init);
      },
      listWorkspaces: async () => [WORKSPACE],
      listMembers: async () => [],
      listAgents: async () => [],
    } as unknown as ApiClient);
    renderPage(<IterationDetailPage id={IDS.iteration1} tenantId={IDS.tenant} paths={wsPaths()} />);

    const alert = await screen.findByTestId("iteration-execution-error");
    expect(alert).toHaveTextContent("Could not load execution fields.");
    fail = false;
    await userEvent.setup().click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("iteration-execution-progress")).toHaveTextContent("0 / 1");
  });

  it("flags a stale iteration projection without hiding the last known values", async () => {
    const server = createCollabMockServer();
    server.setStaleIteration(IDS.iteration1);
    install(server);
    renderPage(<IterationDetailPage id={IDS.iteration1} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("iteration-stale-alert")).toHaveTextContent(
      "Execution projection is stale",
    );
    expect(screen.getByTestId("iteration-execution-progress")).toHaveTextContent("0 / 1");
  });

  it("keeps iteration and release states independent in the execution views", async () => {
    const iteration = { ...createSeedIterations()[0]!, state: "completed" as const };
    const releases = createSeedReleases();
    const server = createCollabMockServer({ iterations: [iteration], releases });
    install(server);

    const first = renderPage(
      <IterationDetailPage id={IDS.iteration1} tenantId={IDS.tenant} paths={wsPaths()} />,
    );
    expect(await screen.findByTestId("iteration-execution-progress")).toBeInTheDocument();
    expect(screen.getAllByText("Completed").length).toBeGreaterThan(0);
    first.unmount();
    cleanup();

    const releaseWrapper = renderPage(
      <ReleaseDetailPage id={IDS.release1} tenantId={IDS.tenant} paths={wsPaths()} />,
    );
    expect(await screen.findByTestId("release-execution-section")).toBeInTheDocument();
    expect(await screen.findByTestId("release-local-fields")).toBeInTheDocument();
    expect(screen.getAllByText("Published").length).toBeGreaterThan(0);
    expect(screen.getByTestId("acceptance-result-badge")).toHaveTextContent("Pending");
    releaseWrapper.unmount();
  });
});

describe("release execution view and merge-back evidence (T-07-C01, T-07-C02, T-07-C03)", () => {
  it("shows read-only master fields, publish state, content, relations, local fields and acceptance summary", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release1} tenantId={IDS.tenant} paths={wsPaths()} />);

    const masterBlock = await screen.findByTestId("release-master-block");
    await within(masterBlock).findByTestId("release-execution-published-at");
    expect(within(masterBlock).getByTestId("release-master-readonly-badge")).toHaveTextContent(
      "Demand master (read only)",
    );
    expect(within(masterBlock).getByTestId("release-master-readonly-hint")).toBeInTheDocument();
    expect(within(masterBlock).getByTestId("release-execution-published-at")).not.toBeEmptyDOMElement();
    expect(
      within(masterBlock).getByTestId(`release-execution-content-iteration-${IDS.iteration1}`),
    ).toHaveTextContent(`iteration: ${IDS.iteration1}`);
    expect(within(masterBlock).getByTestId("release-execution-parent-none")).toBeInTheDocument();
    const childLink = within(
      within(masterBlock).getByTestId(`release-execution-child-${IDS.release2}`),
    ).getByRole("link");
    expect(childLink).toHaveAttribute("href", `/acme/collab/releases/${IDS.release2}`);
    // Master fields are rendered as text, never as editable controls.
    expect(within(masterBlock).queryAllByRole("textbox")).toHaveLength(0);
    expect(within(masterBlock).queryAllByRole("combobox")).toHaveLength(0);

    const local = await screen.findByTestId("release-local-fields");
    expect(within(local).getByTestId("release-execution-progress")).toHaveTextContent("0 / 1");
    expect(within(local).getByTestId(`release-execution-story-${IDS.story101}`)).toHaveTextContent(
      IDS.story101,
    );
    const acceptance = within(local).getByTestId("acceptance-summary");
    expect(within(acceptance).getByTestId("acceptance-result-badge")).toHaveTextContent("Pending");
    expect(within(acceptance).getByTestId("acceptance-round")).toHaveTextContent("0");
    expect(within(local).getByTestId("acceptance-hint")).toHaveTextContent(
      "Acceptance results are maintained by the acceptance flow and shown read only here.",
    );
    // Acceptance summary is read-only (S-3: no write route in this slice).
    expect(within(acceptance).queryAllByRole("textbox")).toHaveLength(0);
    expect(within(acceptance).queryAllByRole("combobox")).toHaveLength(0);

    const mergeSection = within(local).getByTestId("merge-back-section");
    expect(within(mergeSection).getByTestId("merge-back-status-badge")).toHaveTextContent("Pending");
    expect(within(mergeSection).getByTestId("merge-back-commit-value")).toHaveTextContent(
      "Not recorded",
    );
    expect(within(mergeSection).getByTestId("merge-back-pr-value")).toHaveTextContent("Not recorded");
    expect(within(mergeSection).getByTestId("merge-back-proof-value")).toHaveTextContent(
      "Not recorded",
    );
    expect(within(mergeSection).getByTestId("merge-back-audit-note")).toHaveTextContent(
      "Merge-back records do not store an operator",
    );
    expect(within(mergeSection).getByTestId("merge-back-gate-state")).toHaveTextContent(
      "not yet satisfied",
    );
    expect(within(local).queryByTestId("merge-back-not-applicable")).not.toBeInTheDocument();
  });

  it("resolves parent/child relations and marks optional merge-back as not applicable (S-5)", async () => {
    const server = createCollabMockServer();
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release2} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("release-execution-section")).toBeInTheDocument();
    const parentLink = await screen.findByTestId("release-execution-parent-link");
    expect(parentLink).toHaveTextContent("1.0.0");
    expect(parentLink).toHaveAttribute("href", `/acme/collab/releases/${IDS.release1}`);
    expect(screen.getByTestId("release-execution-children-empty")).toBeInTheDocument();
    expect(screen.getByTestId("merge-back-not-applicable")).toHaveTextContent(
      "Not applicable: this release does not require merge-back.",
    );
    expect(screen.getByTestId("merge-back-gate-state")).toHaveTextContent("not yet satisfied");
  });

  it("never renders a raw unresolved parent id", async () => {
    const missingParent = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    const release2: Release = { ...createSeedReleases()[1]!, parent: missingParent };
    const server = createCollabMockServer({ releases: [createSeedReleases()[0]!, release2] });
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release2} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("release-execution-parent-unresolved")).toHaveTextContent(
      "Parent version is not listed in this scope.",
    );
    expect(screen.queryByText(missingParent)).not.toBeInTheDocument();
  });

  it("blocks closing a published must-merge release until evidence is complete, then allows close", async () => {
    const user = userEvent.setup();
    const server = createCollabMockServer();
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release1} tenantId={IDS.tenant} paths={wsPaths()} />);

    // Incomplete merge-back: prompt shown and the close action is disabled.
    const blocked = await screen.findByTestId("close-gate-blocked");
    expect(blocked).toHaveTextContent(
      "Merge-back is incomplete. Record merged or verified evidence before closing this release.",
    );
    expect(screen.getByTestId("transition-submit")).toBeDisabled();
    await user.click(screen.getByTestId("transition-submit"));
    expect(
      server.requests.filter((item) => item.path.endsWith(`/releases/${IDS.release1}/transition`)),
    ).toHaveLength(0);

    // Empty evidence fields fail client validation before calling the server.
    await fillMergeForm(user, { status: "Merged", commit: "", pr: "", proofRef: "" });
    await user.click(screen.getByTestId("save-merge-back"));
    expect(await screen.findByTestId("error-merge-back-commit")).toBeInTheDocument();
    expect(screen.getByTestId("error-merge-back-pr")).toBeInTheDocument();
    expect(screen.getByTestId("error-merge-back-proof-ref")).toBeInTheDocument();
    expect(
      server.requests.filter((item) => item.path.endsWith(`/execution/releases/${IDS.release1}/merge`)),
    ).toHaveLength(0);

    // Fill valid evidence and save.
    const masterBefore = { ...server.releases.find((item) => item.id === IDS.release1)! };
    await user.type(screen.getByTestId("merge-back-commit-input"), "abcdef1");
    await user.type(screen.getByTestId("merge-back-pr-input"), VALID_PR);
    await user.type(screen.getByTestId("merge-back-proof-ref-input"), "abcdef1");
    await user.click(screen.getByTestId("save-merge-back"));

    await waitFor(() =>
      expect(screen.getByTestId("merge-back-commit-value")).toHaveTextContent("abcdef1"),
    );
    expect(screen.getByTestId("merge-back-pr-value")).toHaveTextContent(VALID_PR);
    expect(screen.getByTestId("merge-back-proof-value")).toHaveTextContent("Commit: abcdef1");
    expect(screen.getByTestId("merge-back-status-badge")).toHaveTextContent("Merged");
    expect(screen.getByTestId("merge-back-gate-state")).toHaveTextContent("satisfied");
    expect(screen.getByTestId("close-gate-satisfied")).toHaveTextContent(
      "The required merge-back is satisfied.",
    );
    expect(screen.getByTestId("transition-submit")).toBeEnabled();

    const mergeReq = server.requests.find((item) =>
      item.path.endsWith(`/execution/releases/${IDS.release1}/merge`),
    );
    expect(mergeReq).toMatchObject({
      method: "POST",
      status: 200,
      ifMatch: String(masterBefore.rev),
      body: {
        source: "release/1.0.0",
        target: "main",
        status: "merged",
        commit: "abcdef1",
        pr: VALID_PR,
        proof: { type: "commit", ref: "abcdef1" },
      },
    });
    expect(mergeReq?.idempotencyKey).toBeTruthy();

    // Local merge-back persistence never modifies the demand master fields.
    const masterAfterMerge = server.releases.find((item) => item.id === IDS.release1)!;
    expect(masterAfterMerge).toEqual(masterBefore);

    // Close now proceeds through the contract endpoint.
    await user.click(screen.getByTestId("transition-submit"));
    await waitFor(() =>
      expect(server.releases.find((item) => item.id === IDS.release1)?.state).toBe("closed"),
    );
    expect(server.releases.find((item) => item.id === IDS.release1)?.closed_at).toBeTruthy();
    expect(await screen.findByTestId("transition-none")).toBeInTheDocument();
  });

  it("blocks close when the release projection is stale", async () => {
    const server = createCollabMockServer();
    server.setStaleRelease(IDS.release1);
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release1} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("release-stale-alert")).toHaveTextContent(
      "Execution projection is stale",
    );
    expect(screen.getByTestId("close-gate-blocked")).toHaveTextContent(
      "The execution projection is stale. Refresh and retry after sync before closing.",
    );
    expect(screen.getByTestId("transition-submit")).toBeDisabled();
  });

  it("maps a DENIED merge response to the form error alert", async () => {
    const user = userEvent.setup();
    const server = createCollabMockServer();
    server.setPlanningActions(["iteration.read", "release.read", "release.update"]);
    install(server);
    renderPage(<ReleaseDetailPage id={IDS.release1} tenantId={IDS.tenant} paths={wsPaths()} />);

    expect(await screen.findByTestId("merge-back-form")).toBeInTheDocument();
    await fillMergeForm(user, {
      status: "Merged",
      commit: "abcdef1",
      pr: VALID_PR,
      proofRef: "abcdef1",
    });
    await user.click(screen.getByTestId("save-merge-back"));
    expect(await screen.findByTestId("collab-error")).toBeInTheDocument();
    expect(server.requests.find((item) => item.path.endsWith("/merge"))?.status).toBe(403);
  });
});
