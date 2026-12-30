// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "@multica/core/api/errors";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  splitKeys,
} from "@multica/core/collab/split";
import { SplitEntryButton } from "./split-entry-button";
import {
  WORKSPACE_SLUG,
  expectNoSplitWrites,
  renderWithSplit,
  requestsOf,
} from "./test-utils";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

function optionsRequests(server: Parameters<typeof requestsOf>[0]) {
  return requestsOf(server, "GET", "/split/options");
}

describe("SplitEntryButton eligibility and labels", () => {
  it("renders enabled entry labels for requirement, epic, story and append mode", async () => {
    const onOpen = vi.fn();
    const { server } = renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} onOpen={onOpen} />,
    );
    expect(
      await screen.findByRole("button", { name: "Create epics with AI" }),
    ).toBeEnabled();
    expect(screen.queryByTestId("split-entry-reason")).toBeNull();
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
    expectNoSplitWrites(server);
  });

  it("renders the epic label", async () => {
    renderWithSplit(<SplitEntryButton kind="epic" id={SPLIT_FIXTURE_IDS.existingEpic} />);
    expect(
      await screen.findByRole("button", { name: "Create stories with AI" }),
    ).toBeEnabled();
  });

  it("renders the main-issue label for a story without a primary issue", async () => {
    const { server } = renderWithSplit(
      <SplitEntryButton kind="story" id={SPLIT_FIXTURE_IDS.existingEpic} />,
    );
    expect(
      await screen.findByRole("button", { name: "Create main issue with AI" }),
    ).toBeEnabled();
    const [options] = optionsRequests(server);
    expect(options?.path).not.toContain("existing_primary_id");
  });

  it("renders the append label and forwards existing_primary_id for a story", async () => {
    const { server } = renderWithSplit(
      <SplitEntryButton
        kind="story"
        id={SPLIT_FIXTURE_IDS.existingEpic}
        existingPrimary={{ id: SPLIT_FIXTURE_IDS.traceIssue, title: "Main issue" }}
      />,
    );
    expect(
      await screen.findByRole("button", { name: "Add sub-issues with AI" }),
    ).toBeEnabled();
    const [options] = optionsRequests(server);
    expect(options?.path).toContain(
      `existing_primary_id=${SPLIT_FIXTURE_IDS.traceIssue}`,
    );
    expect(options?.path).toContain(`kind=story`);
    expect(options?.path).toContain(`id=${SPLIT_FIXTURE_IDS.existingEpic}`);
    expectNoSplitWrites(server);
  });

  it("opens the panel target on click and performs no writes", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const { server } = renderWithSplit(
      <SplitEntryButton
        kind="requirement"
        id={SPLIT_FIXTURE_IDS.requirement}
        title="Requirement one"
        code="REQ-1"
        projectId={SPLIT_FIXTURE_IDS.project}
        baselineId={SPLIT_FIXTURE_IDS.baseline}
        onOpen={onOpen}
      />,
    );
    await user.click(await screen.findByRole("button", { name: "Create epics with AI" }));
    expect(onOpen).toHaveBeenCalledWith({
      kind: "requirement",
      id: SPLIT_FIXTURE_IDS.requirement,
      title: "Requirement one",
      code: "REQ-1",
      projectId: SPLIT_FIXTURE_IDS.project,
      baselineId: SPLIT_FIXTURE_IDS.baseline,
      existingPrimary: null,
    });
    expectNoSplitWrites(server);
  });

  it("reads options for the active workspace and project context", async () => {
    const { server, queryClient } = renderWithSplit(
      <SplitEntryButton
        kind="requirement"
        id={SPLIT_FIXTURE_IDS.requirement}
        projectId={SPLIT_FIXTURE_IDS.project}
      />,
    );
    await screen.findByRole("button", { name: "Create epics with AI" });
    const [options] = optionsRequests(server);
    expect(options?.path).toContain(`kind=requirement`);
    const queries = queryClient.getQueryCache().findAll({ queryKey: splitKeys.all() });
    expect(queries).toHaveLength(1);
    expect(JSON.stringify(queries[0]?.queryKey)).toContain(SPLIT_FIXTURE_IDS.workspace);
    expect(JSON.stringify(queries[0]?.queryKey)).toContain(SPLIT_FIXTURE_IDS.project);
    expect(queries[0]?.state.status).toBe("success");
  });
});

describe("SplitEntryButton disabled reasons and fix links", () => {
  it.each<{
    name: string;
    kind: "requirement" | "epic" | "story";
    blockers: Array<{ code: string; field: string }>;
    reason: string;
    fixTestId: string;
    href: string;
  }>([
    {
      name: "NOT_RD_ALLOWED state on a requirement",
      kind: "requirement",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
      reason: "This source has not completed review and cannot enter R&D yet.",
      fixTestId: "split-entry-fix-review",
      href: `/acme/collab/reviews?requirement_id=${SPLIT_FIXTURE_IDS.requirement}`,
    },
    {
      name: "NOT_RD_ALLOWED state on an epic",
      kind: "epic",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }],
      reason: "This source has not completed review and cannot enter R&D yet.",
      fixTestId: "split-entry-fix-review",
      href: "/acme/collab/reviews",
    },
    {
      name: "NOT_RD_ALLOWED template",
      kind: "requirement",
      blockers: [{ code: "NOT_RD_ALLOWED", field: "template" }],
      reason: "This template is not open for R&D. Enable R&D on the template first.",
      fixTestId: "split-entry-fix-template",
      href: "/acme/collab/templates",
    },
    {
      name: "HANDOVER_PENDING",
      kind: "requirement",
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
      reason: "A handover is still pending. Complete or accept it first.",
      fixTestId: "split-entry-fix-handover",
      href: "/acme/handovers",
    },
    {
      name: "BASELINE_REQUIRED on a requirement",
      kind: "requirement",
      blockers: [{ code: "BASELINE_REQUIRED", field: "baseline" }],
      reason: "Select and confirm a baseline before splitting.",
      fixTestId: "split-entry-fix-baseline",
      href: `/acme/collab/baselines?requirement_id=${SPLIT_FIXTURE_IDS.requirement}`,
    },
    {
      name: "BASELINE_CHANGED on a story",
      kind: "story",
      blockers: [{ code: "BASELINE_CHANGED", field: "baseline" }],
      reason: "The baseline changed. Review the latest baseline and try again.",
      fixTestId: "split-entry-fix-baseline",
      href: "/acme/collab/baselines",
    },
  ])(
    "shows a localized reason and fix link for $name",
    async ({ kind, blockers, reason, fixTestId, href }) => {
      const id = kind === "story" ? SPLIT_FIXTURE_IDS.existingEpic : SPLIT_FIXTURE_IDS.requirement;
      const { server } = renderWithSplit(
        <SplitEntryButton kind={kind} id={id} />,
        { config: { allowed: false, blockers } },
      );
      const button = await screen.findByRole("button");
      expect(button).toBeDisabled();
      const reasonEl = screen.getByTestId("split-entry-reason");
      expect(reasonEl).toHaveTextContent(reason);
      expect(button).toHaveAttribute("aria-describedby", reasonEl.id);
      const link = screen.getByTestId(fixTestId);
      expect(link).toHaveAttribute("href", href.replace("/acme", `/${WORKSPACE_SLUG}`));
      expectNoSplitWrites(server);
    },
  );

  it("renders one reason per distinct blocker and deduplicated fix links in stable order", async () => {
    renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      {
        config: {
          allowed: false,
          blockers: [
            { code: "BASELINE_REQUIRED", field: "baseline" },
            { code: "HANDOVER_PENDING", field: "handover" },
            { code: "NOT_RD_ALLOWED", field: "state" },
            { code: "NOT_RD_ALLOWED", field: "state" },
          ],
        },
      },
    );
    await screen.findByTestId("split-entry-reason");
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "Select and confirm a baseline before splitting. A handover is still pending. Complete or accept it first. This source has not completed review and cannot enter R&D yet.",
    );
    const fixes = screen.getByTestId("split-entry-fixes");
    const links = Array.from(fixes.querySelectorAll("a"));
    expect(links.map((a) => a.getAttribute("data-testid"))).toEqual([
      "split-entry-fix-review",
      "split-entry-fix-handover",
      "split-entry-fix-baseline",
    ]);
    expect(links.map((a) => a.getAttribute("href"))).toEqual([
      `/acme/collab/reviews?requirement_id=${SPLIT_FIXTURE_IDS.requirement}`,
      "/acme/handovers",
      `/acme/collab/baselines?requirement_id=${SPLIT_FIXTURE_IDS.requirement}`,
    ]);
  });

  it("navigates through a fix link without issuing writes", async () => {
    const user = userEvent.setup();
    const { server, navigation } = renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      { config: { allowed: false, blockers: [{ code: "HANDOVER_PENDING", field: "handover" }] } },
    );
    await user.click(await screen.findByTestId("split-entry-fix-handover"));
    expect(navigation.pushed).toEqual(["/acme/handovers"]);
    expectNoSplitWrites(server);
  });

  it.each<{ code: string; field: string; reason: string }>([
    {
      code: "ARCHIVED",
      field: "source",
      reason: "This source is archived and cannot be split.",
    },
    {
      code: "ROLE_UNMAPPED",
      field: "roles.owner",
      reason: "A required role has no assignee. Assign the roles before splitting.",
    },
    {
      code: "SOLUTION_REQUIRED",
      field: "solution",
      reason: "Select a solution before splitting.",
    },
    {
      code: "ALREADY_LINKED",
      field: "existing",
      reason: "This source is already linked to another item.",
    },
    {
      code: "SOME_FUTURE_CODE",
      field: "unknown",
      reason: "This source is not eligible for splitting right now.",
    },
  ])("maps $code to a localized reason without object data", async ({ code, field, reason }) => {
    renderWithSplit(
      <SplitEntryButton
        kind="requirement"
        id={SPLIT_FIXTURE_IDS.requirement}
        title="Secret requirement title"
      />,
      { config: { allowed: false, blockers: [{ code, field }] } },
    );
    await screen.findByTestId("split-entry-reason");
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(reason);
    expect(screen.getByRole("button")).toBeDisabled();
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
    expect(screen.getByTestId("split-entry").textContent).not.toContain(
      "Secret requirement title",
    );
  });

  it("treats allowed=false without blockers as blocked with a generic reason", async () => {
    renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      { config: { allowed: false, blockers: [] } },
    );
    expect(await screen.findByRole("button")).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "This source is not eligible for splitting right now.",
    );
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
  });

  it("renders localized blocker and fix copy in zh-Hans", async () => {
    renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      {
        config: { allowed: false, blockers: [{ code: "NOT_RD_ALLOWED", field: "state" }] },
        locale: "zh-Hans",
      },
    );
    expect(
      await screen.findByRole("button", { name: "用 AI 创建史诗" }),
    ).toBeDisabled();
    expect(screen.getByTestId("split-entry-reason")).toHaveTextContent(
      "该来源尚未完成评审，暂不能进入研发。",
    );
    expect(screen.getByTestId("split-entry-fix-review")).toHaveTextContent("前往评审");
  });
});

describe("SplitEntryButton hides unreadable sources without leaking", () => {
  it.each(["FORBIDDEN", "NOT_FOUND", "ROLE_FORBIDDEN"])(
    "renders nothing for a %s blocker even when the payload carries object data",
    async (code) => {
      const { container, server } = renderWithSplit(
        <SplitEntryButton
          kind="requirement"
          id={SPLIT_FIXTURE_IDS.requirement}
          title="Secret requirement title"
          onOpen={vi.fn()}
        />,
        { config: { allowed: false, blockers: [{ code, field: "source" }] } },
      );
      await waitFor(() => {
        expect(optionsRequests(server)).toHaveLength(1);
      });
      await waitFor(() => {
        expect(container.textContent).toBe("");
      });
      expect(screen.queryByTestId("split-entry")).toBeNull();
      expectNoSplitWrites(server);
    },
  );

  it("renders nothing when the options read fails and never shows server error text", async () => {
    const server = createSplitMockServer();
    const originalRequest = server.client.request;
    server.client.request = async (path, init) => {
      if (path.includes("/split/options")) {
        throw new ApiError(
          "Secret object MUL-9997 is not visible to you",
          403,
          "FORBIDDEN",
          { code: "FORBIDDEN", message: "Secret object MUL-9997 is not visible to you" },
        );
      }
      return originalRequest(path, init);
    };
    const { container, queryClient } = renderWithSplit(
      <SplitEntryButton
        kind="requirement"
        id={SPLIT_FIXTURE_IDS.requirement}
        title="Secret title"
      />,
      { server },
    );
    await waitFor(() => {
      const splitQuery = queryClient
        .getQueryCache()
        .findAll({ queryKey: splitKeys.all() })
        .find((query) => query.queryKey.includes("options"));
      expect(splitQuery?.state.status).toBe("error");
    });
    expect(screen.queryByTestId("split-entry")).toBeNull();
    expect(container.textContent).not.toContain("Secret");
    expect(container.textContent).not.toContain("MUL-9997");
    expectNoSplitWrites(server);
  });

  it("renders nothing and reads nothing outside a workspace", async () => {
    const server = createSplitMockServer();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      { server, slug: null },
    );
    await waitFor(() => {
      expect(container.textContent).toBe("");
    });
    expect(server.requests).toHaveLength(0);
  });

  it("renders nothing and reads nothing for an unknown workspace slug", async () => {
    const server = createSplitMockServer();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id={SPLIT_FIXTURE_IDS.requirement} />,
      { server, slug: "missing-workspace" },
    );
    await waitFor(() => {
      expect(container.textContent).toBe("");
    });
    expect(server.requests).toHaveLength(0);
  });

  it("renders nothing for an empty id", async () => {
    const server = createSplitMockServer();
    const { container } = renderWithSplit(
      <SplitEntryButton kind="requirement" id="" />,
      { server },
    );
    await waitFor(() => {
      expect(container.textContent).toBe("");
    });
    expect(server.requests).toHaveLength(0);
  });
});
