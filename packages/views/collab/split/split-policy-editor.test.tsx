import type { ReactElement } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { ApiError } from "@multica/core/api/errors";
import {
  createMockSplitClient,
  createSplitClient,
  defaultSplitPolicyConfig,
  splitKeys,
  type SplitClient,
  type SplitPolicyConfig,
} from "@multica/core/collab/split";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "./context";
import { SplitPolicyEditor } from "./split-policy-editor";
import {
  createSplitQueryClient,
  makeNavigationAdapter,
  makeWorkspace,
  renderWithSplit,
  TENANT_ID,
  WORKSPACE_ID,
  WORKSPACE_SLUG,
} from "./test-utils";

function seededPolicy(): SplitPolicyConfig {
  const config = defaultSplitPolicyConfig();
  config.agents = {
    epic: "agent-epic",
    story: "agent-story",
    issue: "agent-issue",
  };
  return config;
}

function renderWithRealClient(ui: ReactElement, client: SplitClient, locale: "en" | "zh-Hans" = "en") {
  const queryClient = createSplitQueryClient();
  const navigation = makeNavigationAdapter();
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <SplitClientProvider client={client}>
        <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
          <NavigationProvider value={navigation}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </SplitClientProvider>
    </QueryClientProvider>,
    { locale },
  );
  return { ...result, queryClient, navigation };
}

describe("SplitPolicyEditor configuration", () => {
  it("loads the policy, toggles sync off and saves with rev, idempotency key and agents preserved", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setPolicy("tpl-1", seededPolicy(), 3);
    renderWithSplit(
      <SplitPolicyEditor
        templateId="tpl-1"
        storyStateSlugs={[]}
        canUpdate
        projectId="proj-1"
      />,
      { client },
    );

    const editor = await screen.findByTestId("split-policy-editor");
    expect(editor).toBeInTheDocument();
    const storyDone = screen.getByTestId(
      "split-policy-target-story_to_epic-done",
    ) as HTMLSelectElement;
    expect(storyDone.value).toBe("done");
    expect(
      (screen.getByTestId("split-policy-target-epic_to_requirement-draft") as HTMLSelectElement)
        .value,
    ).toBe("pending");
    const save = screen.getByTestId("split-policy-save");
    expect(save).toBeDisabled();

    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    expect(save).toBeEnabled();
    await user.click(save);

    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(true);
    });
    const call = client.mock.calls.find((entry) => entry.method === "putPolicy")!;
    expect(call.args[0]).toBe("tpl-1");
    const config = call.args[1] as SplitPolicyConfig;
    expect(config.enabled).toBe(false);
    expect(config.agents).toEqual({
      epic: "agent-epic",
      story: "agent-story",
      issue: "agent-issue",
    });
    const options = call.args[2] as { rev: number; idempotencyKey: string };
    expect(options.rev).toBe(3);
    expect(options.idempotencyKey).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );
    expect(await screen.findByTestId("split-policy-saved")).toBeInTheDocument();
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();
  });

  it("shows legacy agents separately from the read-only workspace profile mapping and preserves both on save", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setPolicy("tpl-1", seededPolicy(), 3);
    const splitConfig = {
      enabled: true,
      default_profiles: { epic: "p1", story: "p2", issue: "p3" },
      default_agents: {
        epic: "agent-epic",
        story: "agent-story",
        issue: "agent-issue",
      },
      bindings: {
        epic: { p1: "agent-epic" },
        story: { p2: "agent-story" },
      },
      banned_agents: ["agent-bad"],
      banned_groups: ["group-x"],
    };
    const queryClient = createSplitQueryClient();
    queryClient.setQueryData(workspaceKeys.list(), [
      makeWorkspace({ settings: { split_config: splitConfig } }),
    ]);
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client, queryClient },
    );

    await screen.findByTestId("split-policy-editor");
    expect(screen.getByTestId("split-policy-legacy-agent-epic").textContent).toContain(
      "agent-epic",
    );
    expect(screen.getByTestId("split-policy-legacy-agent-story").textContent).toContain(
      "agent-story",
    );
    const mapping = screen.getByTestId("split-policy-profile-mapping");
    expect(mapping.textContent).toContain("External model profile mapping (read only)");
    expect(mapping.textContent).toContain("Workspace external execution is enabled.");
    expect(screen.getByTestId("split-policy-default-profile-epic").textContent).toContain("p1");
    expect(screen.getByTestId("split-policy-default-profile-issue").textContent).toContain("p3");
    expect(screen.getByTestId("split-policy-profile-binding-story-p2").textContent).toContain(
      "agent-story",
    );
    expect(screen.getByTestId("split-policy-profile-bans").textContent).toContain(
      "Banned agents: 1; banned groups: 1.",
    );
    expect(within(mapping).queryByRole("switch")).toBeNull();
    expect(within(mapping).queryByRole("combobox")).toBeNull();
    expect(within(mapping).queryByRole("textbox")).toBeNull();

    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    await user.click(screen.getByTestId("split-policy-save"));
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(true);
    });
    const call = client.mock.calls.find((entry) => entry.method === "putPolicy")!;
    const config = call.args[1] as SplitPolicyConfig;
    expect(config.agents).toEqual({
      epic: "agent-epic",
      story: "agent-story",
      issue: "agent-issue",
    });
    expect(config).not.toHaveProperty("split_config");
    expect(config).not.toHaveProperty("bindings");
    expect(config).not.toHaveProperty("default_profiles");
    const stored = queryClient.getQueryData(workspaceKeys.list()) as Array<{
      settings: { split_config: unknown };
    }>;
    expect(stored[0]?.settings.split_config).toEqual(splitConfig);
  });

  it("flags a missing mapping and blocks saving until every source has a target", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client },
    );
    const select = (await screen.findByTestId(
      "split-policy-target-story_to_epic-done",
    )) as HTMLSelectElement;

    await user.selectOptions(select, "");
    expect(await screen.findByTestId("split-policy-issues")).toHaveTextContent(
      "Done has no target selected.",
    );
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();
    expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(false);

    await user.selectOptions(select, "active");
    expect(screen.queryByTestId("split-policy-issues")).toBeNull();
    expect(screen.getByTestId("split-policy-save")).toBeEnabled();
  });

  it("requires template custom story slugs to be mapped and offers them as sources", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    renderWithSplit(
      <SplitPolicyEditor
        templateId="tpl-1"
        storyStateSlugs={["ready_for_review"]}
        canUpdate
      />,
      { client },
    );
    const issues = await screen.findByTestId("split-policy-issues");
    expect(issues).toHaveTextContent(
      "ready_for_review has no target selected.",
    );
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();
    const custom = screen.getByTestId(
      "split-policy-target-story_to_epic-ready_for_review",
    ) as HTMLSelectElement;
    expect(Array.from(custom.options).map((option) => option.value)).toContain("active");

    await user.selectOptions(custom, "active");
    expect(screen.queryByTestId("split-policy-issues")).toBeNull();
    await user.click(screen.getByTestId("split-policy-save"));
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(true);
    });
    const config = client.mock.calls.find((entry) => entry.method === "putPolicy")!
      .args[1] as SplitPolicyConfig;
    expect(config.story_to_epic.ready_for_review).toBe("active");
  });

  it("shows an existing unsupported target as an issue and keeps it visible until fixed", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    const config = defaultSplitPolicyConfig();
    config.story_to_epic.done = "closed";
    client.mock.setPolicy("tpl-1", config, 1);
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client },
    );
    const issues = await screen.findByTestId("split-policy-issues");
    expect(issues).toHaveTextContent(
      "Done maps to an unsupported target: closed.",
    );
    const select = screen.getByTestId(
      "split-policy-target-story_to_epic-done",
    ) as HTMLSelectElement;
    expect(select.value).toBe("closed");
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();

    await user.selectOptions(select, "done");
    expect(screen.queryByTestId("split-policy-issues")).toBeNull();
    expect(screen.getByTestId("split-policy-save")).toBeEnabled();
  });

  it("shows a conflict on a stale revision and reloads the latest policy", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setPolicy("tpl-1", defaultSplitPolicyConfig(), 1);
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client },
    );
    await screen.findByTestId("split-policy-editor");

    const latest = defaultSplitPolicyConfig();
    latest.enabled = false;
    client.mock.setPolicy("tpl-1", latest, 2);

    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    await user.click(screen.getByTestId("split-policy-save"));
    const conflict = await screen.findByTestId("split-policy-conflict");
    expect(conflict).toHaveTextContent(
      "The split policy changed elsewhere. Reload the latest version before saving again.",
    );
    expect(screen.queryByTestId("split-policy-saved")).toBeNull();

    await user.click(screen.getByRole("button", { name: "Reload" }));
    await waitFor(() => {
      expect(screen.queryByTestId("split-policy-conflict")).toBeNull();
    });
    await waitFor(() => {
      expect(
        screen.getByRole("switch", { name: "Enable split status sync" }),
      ).toHaveAttribute("aria-checked", "false");
    });
    expect(screen.getByTestId("split-policy-save")).toBeDisabled();
  });

  it("renders read-only without save or mutation controls when the caller cannot update", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate={false} />,
      { client },
    );
    await screen.findByTestId("split-policy-editor");
    expect(screen.getByTestId("split-policy-read-only")).toHaveTextContent(
      "Read only",
    );
    expect(screen.queryByTestId("split-policy-save")).toBeNull();
    const toggle = screen.getByRole("switch", { name: "Enable split status sync" });
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    const select = screen.getByTestId(
      "split-policy-target-story_to_epic-done",
    ) as HTMLSelectElement;
    expect(select).toBeDisabled();
    await user.click(toggle);
    expect(client.mock.calls.some((call) => call.method === "putPolicy")).toBe(false);
  });

  it("shows a save error without corrupting the edited draft", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.failNext("putPolicy", {
      code: "NETWORK",
      message: "Connection lost",
      retryable: true,
      status: 0,
    });
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client },
    );
    await screen.findByTestId("split-policy-editor");
    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    await user.click(screen.getByTestId("split-policy-save"));
    expect(await screen.findByTestId("split-policy-error")).toHaveTextContent(
      "Could not save the split policy",
    );
    expect(screen.getByTestId("split-policy-save")).toBeEnabled();
    expect(
      screen.getByRole("switch", { name: "Enable split status sync" }),
    ).toHaveAttribute("aria-checked", "false");
  });

  it("hides the editor when the policy cannot be read and leaks no details", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getPolicy", {
      code: "FORBIDDEN",
      message: "Secret template tpl-secret is not visible",
      status: 403,
    });
    const { container, queryClient } = renderWithSplit(
      <SplitPolicyEditor templateId="tpl-secret" storyStateSlugs={[]} canUpdate />,
      { client },
    );
    await waitFor(() => {
      const policyQuery = queryClient
        .getQueryCache()
        .find({
          queryKey: splitKeys.policy(
            {
              userId: null,
              tenantId: TENANT_ID,
              workspaceId: WORKSPACE_ID,
              projectId: null,
              permissionVersion: 0,
            },
            "tpl-secret",
          ),
        });
      expect(policyQuery?.state.status).toBe("error");
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.queryByTestId("split-policy-editor")).toBeNull();
    expect(container.textContent).not.toContain("Secret");
  });

  it("localizes the editor and state labels in zh-Hans", async () => {
    const client = createMockSplitClient();
    renderWithSplit(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      { client, locale: "zh-Hans" },
    );
    expect(await screen.findByTestId("split-policy-editor")).toBeInTheDocument();
    expect(screen.getByText("拆分策略")).toBeInTheDocument();
    expect(screen.getByText("启用拆分状态同步")).toBeInTheDocument();
    expect(screen.getByTestId("split-policy-save")).toHaveTextContent("保存策略");
    const select = screen.getByTestId(
      "split-policy-target-story_to_epic-done",
    ) as HTMLSelectElement;
    expect(select.options[select.selectedIndex]?.textContent).toBe("已完成");
  });
});

describe("SplitPolicyEditor over the split.v1 contract", () => {
  it("reads and saves the template split-policy with If-Match and Idempotency-Key headers", async () => {
    const user = userEvent.setup();
    const initial = seededPolicy();
    const request = vi.fn(async (url: string, init?: RequestInit) => {
      if ((init?.method ?? "GET") === "PUT") {
        const body = JSON.parse(String(init?.body)) as { config: SplitPolicyConfig };
        return { rev: 4, config: body.config };
      }
      expect(url).toMatch(/\/templates\/tpl-1\/split-policy/);
      return { rev: 3, config: initial };
    });
    const client = createSplitClient({ request });
    renderWithRealClient(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      client,
    );
    await screen.findByTestId("split-policy-editor");
    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    await user.click(screen.getByTestId("split-policy-save"));
    expect(await screen.findByTestId("split-policy-saved")).toBeInTheDocument();

    expect(request).toHaveBeenCalledTimes(2);
    const [getUrl, getInit] = request.mock.calls[0] as [string, RequestInit | undefined];
    expect(getUrl).toMatch(/\/api\/collab\/v1\/templates\/tpl-1\/split-policy/);
    expect(getInit?.method).toBeUndefined();

    const [putUrl, putInit] = request.mock.calls[1] as [string, RequestInit];
    expect(putUrl).toMatch(/\/api\/collab\/v1\/templates\/tpl-1\/split-policy/);
    expect(putInit.method).toBe("PUT");
    const headers = putInit.headers as Record<string, string>;
    expect(headers["If-Match"]).toBe('"3"');
    expect(headers["Idempotency-Key"]).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );
    const body = JSON.parse(String(putInit.body)) as { config: SplitPolicyConfig };
    expect(body.config.enabled).toBe(false);
    expect(body.config.agents).toEqual(initial.agents);
  });

  it("maps a 409 response onto the conflict alert through the real client", async () => {
    const user = userEvent.setup();
    const request = vi.fn(async (_url: string, init?: RequestInit) => {
      if ((init?.method ?? "GET") === "PUT") {
        throw new ApiError("Conflict", 409, "Conflict", {
          code: "REV_CONFLICT",
          message: "Policy rev changed",
        });
      }
      return { rev: 1, config: defaultSplitPolicyConfig() };
    });
    const client = createSplitClient({ request });
    renderWithRealClient(
      <SplitPolicyEditor templateId="tpl-1" storyStateSlugs={[]} canUpdate />,
      client,
    );
    await screen.findByTestId("split-policy-editor");
    await user.click(screen.getByRole("switch", { name: "Enable split status sync" }));
    await user.click(screen.getByTestId("split-policy-save"));
    expect(await screen.findByTestId("split-policy-conflict")).toBeInTheDocument();
  });
});
