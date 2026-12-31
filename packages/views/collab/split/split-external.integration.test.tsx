// @vitest-environment jsdom

import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { SPLIT_FIXTURE_IDS } from "@multica/core/collab/split";
import { renderWithI18n } from "../../test/i18n";
import { SplitSidebarPanel, type SplitSidebarProps } from "./split-sidebar";
import {
  createSplitQueryClient,
  DEFAULT_AGENTS,
  DEFAULT_MEMBERS,
  makeWorkspace,
  WORKSPACE_SLUG,
} from "./test-utils";

function findTestdataDir(): string {
  let dir = process.cwd();
  for (let i = 0; i < 6; i += 1) {
    const candidate = path.join(dir, "server/internal/collabv1/testdata/split_v1");
    if (existsSync(candidate)) return `${candidate}${path.sep}`;
    dir = path.dirname(dir);
  }
  throw new Error("Cannot locate server split testdata directory");
}

const TESTDATA_DIR = findTestdataDir();

function fixtureJson(name: string): Record<string, unknown> {
  return JSON.parse(readFileSync(`${TESTDATA_DIR}${name}`, "utf8")) as Record<string, unknown>;
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

const CONTEXT = {
  tenantId: SPLIT_FIXTURE_IDS.tenant,
  workspaceId: SPLIT_FIXTURE_IDS.workspace,
  projectId: SPLIT_FIXTURE_IDS.project,
  userId: SPLIT_FIXTURE_IDS.user,
};

const SOURCE: SplitSidebarProps["source"] = {
  kind: "requirement",
  id: SPLIT_FIXTURE_IDS.requirement,
  title: "Project filtering requirement",
  code: "REQ-1",
};

const LAYOUTS = [
  { name: "classic", flags: {} },
  { name: "multica_v1", flags: { multica_v1: true } },
] as const;

afterEach(() => {
  cleanup();
});

describe.each(LAYOUTS)("D7 external split integration with A-S responses ($name layout)", (layout) => {
  it("renders the frozen options, submits the frozen create request once and displays call details without run links", async () => {
    const user = userEvent.setup();
    const optionsResponse = fixtureJson("options_response_external_profiles.json");
    const createResponse = fixtureJson("batch_response_external.json");
    const generateResponse = fixtureJson("batch_generate_response_external.json");
    const expectedCreateBody = fixtureJson("batch_create_external_request.json");

    const calls: Array<{ method: string; url: string; body?: unknown; headers: Record<string, string> }> = [];
    const request = vi.fn(async (url: string, init?: RequestInit) => {
      const method = (init?.method ?? "GET").toUpperCase();
      const headers = (init?.headers ?? {}) as Record<string, string>;
      let body: unknown;
      if (typeof init?.body === "string" && init.body.length > 0) {
        body = JSON.parse(init.body);
      }
      calls.push({ method, url, body, headers });
      if (method === "GET" && url.includes("/split/options")) {
        return clone(optionsResponse);
      }
      if (method === "POST" && /\/split\/batches$/.test(url.split("?")[0] ?? "")) {
        return clone(createResponse);
      }
      if (method === "GET" && url.includes("/split/batches/")) {
        return clone(generateResponse);
      }
      throw new Error(`Unexpected split request: ${method} ${url}`);
    });
    setApiInstance({
      request,
      listWorkspaces: async () => [
        makeWorkspace({ feature_flags: { ...layout.flags } }),
      ],
      listMembers: async () => DEFAULT_MEMBERS,
      listAgents: async () => DEFAULT_AGENTS,
    } as unknown as ApiClient);
    const queryClient = createSplitQueryClient();
    queryClient.setQueryData(workspaceKeys.list(), [
      makeWorkspace({ feature_flags: { ...layout.flags } }),
    ]);
    renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
          <SplitSidebarPanel
            open
            onOpenChange={() => {}}
            source={SOURCE}
            context={CONTEXT}
            retry={{ maxAttempts: 1 }}
          />
        </WorkspaceSlugProvider>
      </QueryClientProvider>,
    );

    await screen.findByTestId("split-step-profile-epic");
    await user.click(screen.getByTestId("split-endpoint"));
    await user.click(await screen.findByRole("option", { name: /^Issue$/ }));
    expect(screen.getByTestId("split-step-profile-model-story").textContent).toContain(
      "model-story",
    );
    await user.click(screen.getByTestId("split-start-agent"));

    await waitFor(() => {
      expect(calls.some((call) => call.method === "POST" && call.url.includes("/split/batches"))).toBe(true);
    });
    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(1);
    expect(posts[0]?.body).toEqual(expectedCreateBody);
    expect(posts[0]?.headers["Idempotency-Key"]).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );
    expect(calls.filter((call) => call.method === "PUT")).toHaveLength(0);
    expect(calls.some((call) => call.url.includes("/generate"))).toBe(false);
    expect(calls.some((call) => call.url.includes("/cancel"))).toBe(false);

    await screen.findByTestId("split-batch-steps");
    expect(screen.getByTestId("split-batch-profile-model-epic").textContent).toContain(
      "model-epic",
    );
    expect(screen.getByTestId("split-batch-profile-template-story").textContent).toContain(
      "3",
    );
    expect(screen.getByTestId("split-batch-profile-agent-issue").textContent).toContain(
      "Issue Bot",
    );
    expect(await screen.findByTestId("split-attempts")).toBeTruthy();
    // The latest external attempt is selected by default: story attempt 2 pending.
    expect(screen.getByTestId("split-call-id").textContent).toBe(
      "c0000000-0000-4000-8000-000000000003",
    );
    expect(screen.getByTestId("split-call-model").textContent).toContain("model-story");
    expect(screen.getByTestId("split-call-template-version").textContent).toContain("3");
    expect(screen.getByTestId("split-call-agent").textContent).toContain("Story Bot");
    expect(screen.getByTestId("split-call-generation").textContent).toContain("4");

    await user.click(screen.getByTestId("split-call-link-story-1"));
    expect(screen.getByTestId("split-call-id").textContent).toBe(
      "c0000000-0000-4000-8000-000000000002",
    );
    expect(screen.getByTestId("split-call-error").textContent).toContain(
      "The agent failed to run",
    );
    expect(screen.getByTestId("split-call-status").textContent).toContain("AGENT_FAILED");
    expect(document.querySelector('[data-testid^="split-run-link-"]')).toBeNull();
    expect(document.querySelector('[data-testid^="split-failed-run-link"]')).toBeNull();
    expect(screen.getByTestId("split-sidebar-panel").textContent).not.toMatch(
      /api[_ -]?key|secret|https?:\/\//i,
    );
    // All split traffic went through the frozen A-S response handler.
    expect(request).toHaveBeenCalled();
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(1);
  });
});
