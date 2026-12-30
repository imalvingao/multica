import * as React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { Agent, Workspace } from "@multica/core/types";
import {
  createMockSplitClient,
  type MockSplitClient,
} from "@multica/core/collab/split";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "./context";

export const WORKSPACE_ID = "22222222-2222-4222-8222-222222222222";
export const TENANT_ID = "11111111-1111-4111-8111-111111111111";
export const WORKSPACE_SLUG = "acme";
export const AGENT_A_ID = "agent-analyst";
export const AGENT_B_ID = "agent-builder";

export function makeWorkspace(overrides: Partial<Workspace> = {}): Workspace {
  return {
    id: WORKSPACE_ID,
    name: "Acme",
    slug: WORKSPACE_SLUG,
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "ACM",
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
  makeAgent(AGENT_A_ID, "Analyst agent"),
  makeAgent(AGENT_B_ID, "Builder agent"),
];

export function makeNavigationAdapter(
  pathname = `/acme/collab/requirements/req-1`,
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

export function createSplitQueryClient(agents: Agent[] = DEFAULT_AGENTS) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient.setQueryDefaults(["workspaces"], { staleTime: Infinity });
  queryClient.setQueryData(workspaceKeys.list(), [makeWorkspace()]);
  queryClient.setQueryData(workspaceKeys.agents(WORKSPACE_ID), agents);
  queryClient.setQueryData(workspaceKeys.members(WORKSPACE_ID), []);
  return queryClient;
}

export interface SplitHarnessOptions {
  client?: MockSplitClient;
  queryClient?: QueryClient;
  slug?: string | null;
  pathname?: string;
  locale?: "en" | "zh-Hans";
}

export function renderWithSplit(
  ui: React.ReactElement,
  options: SplitHarnessOptions = {},
): ReturnType<typeof renderWithI18n> & {
  client: MockSplitClient;
  queryClient: QueryClient;
  navigation: ReturnType<typeof makeNavigationAdapter>;
} {
  const client = options.client ?? createMockSplitClient();
  const queryClient = options.queryClient ?? createSplitQueryClient();
  const navigation = makeNavigationAdapter(options.pathname);
  const slug = options.slug === undefined ? WORKSPACE_SLUG : options.slug;
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <SplitClientProvider client={client}>
        <WorkspaceSlugProvider slug={slug}>
          <NavigationProvider value={navigation}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </SplitClientProvider>
    </QueryClientProvider>,
    { locale: options.locale ?? "en" },
  );
  return { ...result, client, queryClient, navigation };
}

