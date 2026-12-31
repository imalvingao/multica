import * as React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { Agent, MemberWithUser, Workspace } from "@multica/core/types";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  type SplitMockOptions,
  type MockSplitServer,
  type SplitClient,
} from "@multica/core/collab/split";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { SplitClientProvider } from "./context";
import { renderWithI18n } from "../../test/i18n";

export const WORKSPACE_ID = SPLIT_FIXTURE_IDS.workspace;
export const TENANT_ID = SPLIT_FIXTURE_IDS.tenant;
export const WORKSPACE_SLUG = "acme";
export const AGENT_EPIC_ID = SPLIT_FIXTURE_IDS.agentEpic;
export const AGENT_STORY_ID = SPLIT_FIXTURE_IDS.agentStory;
export const AGENT_ISSUE_ID = SPLIT_FIXTURE_IDS.agentIssue;

export function makeWorkspace(overrides: Partial<Workspace> = {}): Workspace {
  return {
    id: WORKSPACE_ID,
    name: "Acme",
    slug: WORKSPACE_SLUG,
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "MUL",
    avatar_url: null,
    tenant_id: TENANT_ID,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

export function makeAgent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: WORKSPACE_ID,
    name,
    description: "",
    avatar_url: null,
    runtime_id: "runtime-1",
    runtime_bound: true,
    runtime_availability: "online",
    archived_at: null,
    lifecycle_status: "active",
  } as unknown as Agent;
}

export const DEFAULT_AGENTS = [
  makeAgent(AGENT_EPIC_ID, "Epic Bot"),
  makeAgent(AGENT_STORY_ID, "Story Bot"),
  makeAgent(AGENT_ISSUE_ID, "Issue Bot"),
];

export const DEFAULT_MEMBERS: MemberWithUser[] = [
  {
    id: "member-1",
    workspace_id: WORKSPACE_ID,
    user_id: SPLIT_FIXTURE_IDS.user,
    role: "member",
    created_at: "2026-01-01T00:00:00Z",
    name: "Ada Lovelace",
    email: "ada@example.test",
    avatar_url: null,
  },
];

export function makeNavigationAdapter(
  pathname = `/acme/collab/stories/${SPLIT_FIXTURE_IDS.existingEpic}`,
): NavigationAdapter & { pushed: string[] } {
  const pushed: string[] = [];
  return {
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    push: (path) => {
      pushed.push(path);
    },
    replace: () => {},
    back: () => {},
    getShareableUrl: (path) => `https://app.test${path}`,
    pushed,
  };
}

export function installSplitApi(server: MockSplitServer) {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
    listWorkspaces: async () => [makeWorkspace()],
    listMembers: async () => DEFAULT_MEMBERS,
    listAgents: async () => DEFAULT_AGENTS,
  } as unknown as ApiClient);
}

export function createSplitQueryClient(
  agents: Agent[] = DEFAULT_AGENTS,
): QueryClient {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient.setQueryDefaults(["workspaces"], { staleTime: Infinity });
  queryClient.setQueryData(workspaceKeys.list(), [makeWorkspace()]);
  queryClient.setQueryData(workspaceKeys.agents(WORKSPACE_ID), agents);
  queryClient.setQueryData(workspaceKeys.members(WORKSPACE_ID), DEFAULT_MEMBERS);
  return queryClient;
}

export interface SplitHarnessOptions {
  server?: MockSplitServer;
  config?: SplitMockOptions;
  queryClient?: QueryClient;
  slug?: string | null;
  pathname?: string;
  locale?: "en" | "zh-Hans";
  client?: SplitClient;
}

export function renderWithSplit(
  ui: React.ReactElement,
  options: SplitHarnessOptions = {},
): ReturnType<typeof renderWithI18n> & {
  server: MockSplitServer;
  queryClient: QueryClient;
  navigation: ReturnType<typeof makeNavigationAdapter>;
} {
  const server = options.server ?? createSplitMockServer(options.config);
  installSplitApi(server);
  const queryClient = options.queryClient ?? createSplitQueryClient();
  const navigation = makeNavigationAdapter(options.pathname);
  const slug = options.slug === undefined ? WORKSPACE_SLUG : options.slug;
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <SplitClientProvider client={options.client}>
        <WorkspaceSlugProvider slug={slug}>
          <NavigationProvider value={navigation}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </SplitClientProvider>
    </QueryClientProvider>,
    { locale: options.locale ?? "en" },
  );
  return { ...result, server, queryClient, navigation };
}

export function requestsOf(
  server: MockSplitServer,
  method: string,
  pathPart: string,
) {
  return server.requests.filter(
    (request) =>
      request.method === method && request.path.includes(pathPart),
  );
}

export const SPLIT_WRITE_METHODS = ["POST", "PUT", "PATCH", "DELETE"] as const;

export function expectNoSplitWrites(server: MockSplitServer) {
  const writes = server.requests.filter((request) =>
    (SPLIT_WRITE_METHODS as readonly string[]).includes(request.method),
  );
  if (writes.length > 0) {
    throw new Error(`Expected no split writes, received: ${writes.map((w) => `${w.method} ${w.path}`).join(", ")}`);
  }
}
