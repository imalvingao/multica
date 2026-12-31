// @vitest-environment jsdom

import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import {
  SPLIT_FIXTURE_IDS,
  splitFixtureNodes,
} from "@multica/core/collab/split";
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

function fixtureJson<T = Record<string, unknown>>(name: string): T {
  return JSON.parse(readFileSync(`${TESTDATA_DIR}${name}`, "utf8")) as T;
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

const BATCH_ID = "a0000000-0000-4000-8000-000000000001";
const CALL_EPIC = "c0000000-0000-4000-8000-000000000001";
const CALL_STORY_FAILED = "c0000000-0000-4000-8000-000000000002";
const CALL_STORY_RETRY = "c0000000-0000-4000-8000-000000000004";

interface RecordedCall {
  method: string;
  url: string;
  body?: unknown;
  headers: Record<string, string>;
}

function callDetailPayload(
  step: "epic" | "story" | "issue",
  attempt: number,
  overrides: Record<string, unknown> = {},
): Record<string, unknown> {
  const stepMeta = {
    epic: {
      call_id: CALL_EPIC,
      attempt_id: "d0000000-0000-4000-8000-000000010001",
      agent_id: "30000000-0000-4000-8000-000000000001",
      profile_id: "p1",
      model: "model-epic",
      template_digest: "digest-epic-2",
      status: "succeeded",
      error_code: "",
      disposition: "saved",
      reason_code: "",
      rejection_reason: "",
      events: [
        {
          event: "layer_dispatched",
          result: "success",
          occurred_at: "2026-12-31T08:00:01Z",
        },
        {
          event: "layer_saved",
          result: "success",
          disposition: "saved",
          occurred_at: "2026-12-31T08:00:02Z",
        },
      ],
    },
    story: {
      call_id: CALL_STORY_FAILED,
      attempt_id: "d0000000-0000-4000-8000-000000020001",
      agent_id: "30000000-0000-4000-8000-000000000002",
      profile_id: "p2",
      model: "model-story",
      template_digest: "digest-story-3",
      status: "failed",
      error_code: "AGENT_FAILED",
      disposition: "failed",
      reason_code: "AGENT_FAILED",
      rejection_reason: "AGENT_FAILED",
      events: [
        {
          event: "layer_dispatched",
          result: "success",
          occurred_at: "2026-12-31T08:00:03Z",
        },
        {
          event: "layer_failed",
          result: "failed",
          disposition: "failed",
          reason_code: "AGENT_FAILED",
          occurred_at: "2026-12-31T08:00:05Z",
        },
      ],
    },
    issue: {
      call_id: "c0000000-0000-4000-8000-000000000003",
      attempt_id: "d0000000-0000-4000-8000-000000030001",
      agent_id: "30000000-0000-4000-8000-000000000003",
      profile_id: "p3",
      model: "model-issue",
      template_digest: "digest-issue-2",
      status: "pending",
      error_code: "",
      disposition: "",
      reason_code: "",
      rejection_reason: "",
      events: [],
    },
  }[step];
  return {
    batch_id: BATCH_ID,
    step,
    attempt,
    ...stepMeta,
    executor: "external",
    policy_rev: 4,
    generation: 3,
    last_event: stepMeta.events.at(-1)?.event ?? "",
    last_event_at: stepMeta.events.at(-1)?.occurred_at ?? null,
    template_digest: stepMeta.template_digest,
    duration_ms: step === "story" ? 1500 : 700,
    input_tokens: 120,
    output_tokens: 30,
    cost_micros: 400,
    usage_known: true,
    deadline: "2026-12-31T09:00:00Z",
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
});

describe.each(LAYOUTS)("D7 C-F integration with C-S3 call responses ($name layout)", (layout) => {
  it("loads call details, refreshes one call, retries with saved reviewed edits and restores after remount", async () => {
    const user = userEvent.setup();
    const optionsResponse = fixtureJson("options_response_external_profiles.json");
    const batchTemplate = fixtureJson("batch_response_external.json") as Record<string, unknown>;
    const initialBatch = {
      ...clone(batchTemplate),
      id: BATCH_ID,
      rev: 3,
      status: "failed",
      generation: 3,
      nodes: [clone(splitFixtureNodes()[0]!)],
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: CALL_EPIC,
          status: "succeeded",
          error_code: "",
        },
        {
          step: "story",
          attempt: 1,
          run_id: null,
          call_id: CALL_STORY_FAILED,
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    };
    let batchState = clone(initialBatch);
    const calls: RecordedCall[] = [];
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
      if (method === "GET" && url.includes(`/split/batches/${BATCH_ID}/calls/`)) {
        const ref = url.split("/calls/")[1]!.split("?")[0]!;
        const story = callDetailPayload("story", 1, { duration_ms: 2400 });
        if (ref === CALL_STORY_FAILED) return story;
        if (ref === CALL_EPIC) return callDetailPayload("epic", 1, { duration_ms: 2400 });
        if (ref === CALL_STORY_RETRY) {
          return callDetailPayload("story", 2, {
            call_id: CALL_STORY_RETRY,
            attempt_id: "d0000000-0000-4000-8000-000000020002",
            status: "succeeded",
            error_code: "",
            disposition: "saved",
            reason_code: "",
            rejection_reason: "",
            events: [
              {
                event: "layer_saved",
                result: "success",
                disposition: "saved",
                occurred_at: "2026-12-31T08:01:02Z",
              },
            ],
          });
        }
        throw new Error(`Unexpected call detail ref: ${ref}`);
      }
      if (method === "GET" && url.endsWith(`/split/batches/${BATCH_ID}/calls`)) {
        const attemptCalls = [
          callDetailPayload("epic", 1),
          callDetailPayload("story", 1),
          ...(batchState.attempts as Array<{ step: string; attempt: number; call_id: string }>)
            .filter((attempt) => attempt.call_id === CALL_STORY_RETRY)
            .map(() =>
              callDetailPayload("story", 2, {
                call_id: CALL_STORY_RETRY,
                attempt_id: "d0000000-0000-4000-8000-000000020002",
                status: "succeeded",
                error_code: "",
                disposition: "saved",
                reason_code: "",
                rejection_reason: "",
                events: [
                  {
                    event: "layer_saved",
                    result: "success",
                    disposition: "saved",
                    occurred_at: "2026-12-31T08:01:02Z",
                  },
                ],
              }),
            ),
        ];
        return { batch_id: BATCH_ID, calls: attemptCalls };
      }
      if (method === "GET" && url.endsWith(`/split/batches/${BATCH_ID}`)) {
        return clone(batchState);
      }
      if (method === "PUT" && url.endsWith(`/split/batches/${BATCH_ID}/tree`)) {
        const putBody = body as { nodes: Array<{ fields: { title: string } }> };
        batchState = {
          ...batchState,
          rev: 4,
          status: "review",
          nodes: clone(putBody.nodes).map((node) => ({
            local_id: "e1",
            parent_local_id: null,
            kind: "epic",
            reason: "Deliver project filtering",
            fields: node.fields,
          })),
        } as typeof batchState;
        return clone(batchState);
      }
      if (method === "POST" && url.endsWith(`/split/batches/${BATCH_ID}/generate`)) {
        batchState = {
          ...batchState,
          rev: 5,
          status: "generating",
          attempts: [
            ...(batchState.attempts as Array<Record<string, unknown>>),
            {
              step: "story",
              attempt: 2,
              run_id: null,
              call_id: CALL_STORY_RETRY,
              status: "pending",
              error_code: "",
            },
          ],
        } as typeof batchState;
        return clone(batchState);
      }
      throw new Error(`Unexpected split request: ${method} ${url}`);
    });
    setApiInstance({
      request,
      listWorkspaces: async () => [makeWorkspace({ feature_flags: { ...layout.flags } })],
      listMembers: async () => DEFAULT_MEMBERS,
      listAgents: async () => DEFAULT_AGENTS,
    } as unknown as ApiClient);

    const mount = () => {
      const queryClient = createSplitQueryClient();
      queryClient.setQueryData(workspaceKeys.list(), [
        makeWorkspace({ feature_flags: { ...layout.flags } }),
      ]);
      return renderWithI18n(
        <QueryClientProvider client={queryClient}>
          <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
            <SplitSidebarPanel
              open
              onOpenChange={() => {}}
              source={SOURCE}
              context={CONTEXT}
              batchId={BATCH_ID}
              retry={{ maxAttempts: 1 }}
            />
          </WorkspaceSlugProvider>
        </QueryClientProvider>,
      );
    };

    const view = mount();
    const failed = await screen.findByTestId("split-generate-failed");
    expect(failed.textContent).toContain("AGENT_FAILED");
    expect(failed.textContent).toContain("The agent failed to run");
    expect(screen.queryByTestId("split-failed-run-link")).toBeNull();
    expect(screen.getByTestId("split-batch-profile-locked-epic")).toBeTruthy();
    expect(screen.queryByTestId("split-batch-profile-epic")).toBeNull();
    expect(screen.getByTestId("split-batch-profile-story")).toBeTruthy();
    expect(screen.getByTestId("split-batch-profile-issue")).toBeTruthy();

    await screen.findByTestId("split-call-event-1");
    expect(screen.getByTestId("split-call-id").textContent).toBe(CALL_STORY_FAILED);
    expect(screen.getByTestId("split-call-model").textContent).toContain("model-story");
    expect(screen.getByTestId("split-call-template-version").textContent).toContain("3");
    expect(screen.getByTestId("split-call-agent").textContent).toContain("Story Bot");
    expect(screen.getByTestId("split-call-template-digest").textContent).toBe("digest-story-3");
    expect(screen.getByTestId("split-call-policy-rev").textContent).toBe("4");
    expect(screen.getByTestId("split-call-duration").textContent).toContain("1500 ms");
    expect(screen.getByTestId("split-call-error").textContent).toContain(
      "The agent failed to run",
    );
    expect(screen.getByTestId("split-sidebar-panel").textContent).not.toMatch(
      /api[_ -]?key|secret|https?:\/\//i,
    );

    const countCalls = (predicate: (call: RecordedCall) => boolean) =>
      calls.filter(predicate).length;
    expect(
      countCalls(
        (call) =>
          call.method === "GET" && call.url.endsWith(`/split/batches/${BATCH_ID}/calls`),
      ),
    ).toBe(1);
    expect(countCalls((call) => call.method === "PUT")).toBe(0);
    expect(countCalls((call) => call.method === "POST")).toBe(0);

    // Refresh one call detail via GET /calls/{callID} without re-listing calls.
    await user.click(screen.getByTestId("split-call-refresh"));
    await waitFor(() => {
      expect(screen.getByTestId("split-call-duration").textContent).toContain("2400 ms");
    });
    expect(
      countCalls(
        (call) =>
          call.method === "GET" &&
          call.url.endsWith(`/split/batches/${BATCH_ID}/calls/${CALL_STORY_FAILED}`),
      ),
    ).toBe(1);
    expect(
      countCalls(
        (call) =>
          call.method === "GET" && call.url.endsWith(`/split/batches/${BATCH_ID}/calls`),
      ),
    ).toBe(1);

    // Reviewed edits are saved before requesting the retry with an explicit binding.
    fireEvent.change(screen.getByTestId("split-title-input"), {
      target: { value: "Reviewed integration edit" },
    });
    await user.click(screen.getByTestId("split-batch-profile-story"));
    await user.click(await screen.findByRole("option", { name: /Epic drafting/ }));
    await user.click(screen.getByTestId("split-generate-story"));
    await waitFor(() => {
      expect(countCalls((call) => call.method === "POST")).toBe(1);
    });
    expect(countCalls((call) => call.method === "PUT")).toBe(1);
    const put = calls.find((call) => call.method === "PUT")!;
    expect((put.body as { nodes: Array<{ fields: { title: string } }> }).nodes[0]?.fields.title).toBe(
      "Reviewed integration edit",
    );
    const post = calls.find((call) => call.method === "POST")!;
    expect(post.body).toEqual({
      step: "story",
      retry_of: 1,
      binding: {
        profile_id: "p1",
        agent_id: "30000000-0000-4000-8000-000000000001",
        generation: 3,
      },
    });
    expect(countCalls((call) => call.method === "POST")).toBe(1);
    expect(countCalls((call) => call.url.includes("/confirm"))).toBe(0);
    expect(countCalls((call) => call.url.includes("/cancel"))).toBe(0);

    // Simulate the retry completing server-side and remounting: the reviewed tree
    // is restored from the batch response without any write.
    batchState = {
      ...batchState,
      rev: 6,
      status: "review",
    } as typeof batchState;
    view.unmount();
    mount();
    await screen.findByTestId("split-node-e1");
    expect((screen.getByTestId("split-title-input") as HTMLInputElement).value).toBe(
      "Reviewed integration edit",
    );
    expect(screen.getByTestId("split-batch-profile-model-story").textContent).toContain(
      "model-story",
    );
    const writesBefore = {
      put: countCalls((call) => call.method === "PUT"),
      post: countCalls((call) => call.method === "POST"),
    };
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(countCalls((call) => call.method === "PUT")).toBe(writesBefore.put);
    expect(countCalls((call) => call.method === "POST")).toBe(writesBefore.post);
  });
});
