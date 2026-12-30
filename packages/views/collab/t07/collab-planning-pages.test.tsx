import type { ReactElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { collabKeys } from "@multica/core/collab/t07";
import { paths } from "@multica/core/paths";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { IterationCreatePage } from "./iteration-create-page";
import { IterationDetailPage } from "./iteration-detail-page";
import { IterationsPage } from "./iterations-page";
import { ReleaseCreatePage } from "./release-create-page";
import { ReleaseDetailPage } from "./release-detail-page";
import { ReleasesPage } from "./releases-page";
import { tenantCollabPaths, workspaceCollabPaths, type CollabPaths } from "./paths";

const IDS = vi.hoisted(() => ({
  T: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  W: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  P: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
  ITER: "44444444-4444-4444-8444-444444444444",
  REL: "55555555-5555-4555-8555-555555555555",
  PARENT: "55555555-5555-4555-8555-555555555551",
  CONTENT: "22222222-2222-4222-8222-222222222222",
  CONTENT2: "22222222-2222-4222-8222-222222222223",
  REQ: "11111111-1111-4111-8111-111111111111",
  REQ2: "11111111-1111-4111-8111-111111111112",
  USER: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
  SYNC: "66666666-6666-4666-8666-666666666673",
}));

const pickerFixtures = vi.hoisted(() => ({
  options: [
    {
      kind: "requirement",
      id: "11111111-1111-4111-8111-111111111111",
      label: "Requirement One",
    },
    {
      kind: "requirement",
      id: "11111111-1111-4111-8111-111111111112",
      label: "Requirement Two",
    },
    {
      kind: "baseline",
      id: "22222222-2222-4222-8222-222222222222",
      label: "Baseline One",
    },
    {
      kind: "change",
      id: "22222222-2222-4222-8222-222222222222",
      label: "Change One",
    },
    {
      kind: "change",
      id: "22222222-2222-4222-8222-222222222223",
      label: "Change Two",
    },
    {
      kind: "iteration",
      id: "44444444-4444-4444-8444-444444444444",
      label: "Sprint 12",
    },
  ] as Array<{ kind: string; id: string; label: string }>,
}));

const FIXTURE_KINDS = new Set(["requirement", "baseline", "change", "iteration"]);

vi.mock("@multica/core/collab/pickers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/pickers")>();
  return {
    ...actual,
    loadPickerPage: async (
      kind: string,
      input: { q?: string | null; filters?: { excludeIds?: string[] } },
    ) => {
      if (!FIXTURE_KINDS.has(kind)) {
        return actual.loadPickerPage(kind as never, input);
      }
      const q = (input.q ?? "").trim().toLowerCase();
      const excluded = new Set((input.filters?.excludeIds ?? []).map((id) => id.toLowerCase()));
      return {
        items: pickerFixtures.options.filter(
          (item) =>
            item.kind === kind &&
            !excluded.has(item.id.toLowerCase()) &&
            (!q ||
              item.label.toLowerCase().includes(q) ||
              item.id.toLowerCase().includes(q)),
        ),
        nextCursor: null,
      };
    },
    resolvePickerOption: async (
      kind: string,
      id: string,
      input?: Parameters<typeof actual.resolvePickerOption>[2],
    ) => {
      if (!FIXTURE_KINDS.has(kind)) {
        return actual.resolvePickerOption(kind as never, id, input);
      }
      return (
        pickerFixtures.options.find(
          (item) => item.kind === kind && item.id.toLowerCase() === id.toLowerCase(),
        ) ?? null
      );
    },
  };
});

vi.mock("@multica/core/paths", async (original) => {
  const actual = await original<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({
      id: IDS.W,
      tenant_id: IDS.T,
      slug: "acme",
      name: "Acme",
    }),
    useWorkspaceSlug: () => "acme",
  };
});

vi.mock("@multica/core/tenant/store", async (original) => {
  const actual = await original<typeof import("@multica/core/tenant/store")>();
  return {
    ...actual,
    useCurrentTenantId: () => IDS.T,
  };
});

interface CapturedRequest {
  url: URL;
  method: string;
  headers: Record<string, string>;
  body: unknown;
  rawBody: string;
}

type CollabHandler = (req: CapturedRequest) => Response | Promise<Response>;

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errorResponse(code: string, status: number, field?: string): Response {
  return jsonResponse(
    {
      code,
      message: `${code} from contract simulation`,
      ...(field ? { field } : {}),
      trace_id: "trace-err-1",
      retryable: false,
    },
    status,
  );
}

const WORKSPACE = {
  id: IDS.W,
  name: "Acme",
  slug: "acme",
  tenant_id: IDS.T,
  description: null,
  context: null,
  settings: {},
  repos: [],
  issue_prefix: "COL",
  avatar_url: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const PROJECT = {
  id: IDS.P,
  workspace_id: IDS.W,
  title: "Billing",
  description: null,
  icon: null,
  status: "in_progress",
  priority: "medium",
  lead_type: null,
  lead_id: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const WORKSPACE_SCOPE = { kind: "workspace", tenant_id: IDS.T, workspace_id: IDS.W };
const PROJECT_SCOPE = {
  kind: "project",
  tenant_id: IDS.T,
  workspace_id: IDS.W,
  project_id: IDS.P,
};

function iteration(overrides: Record<string, unknown> = {}) {
  return {
    id: IDS.ITER,
    scope: PROJECT_SCOPE,
    rev: 1,
    name: "Sprint 12",
    goal: "Deliver the planning increment",
    requirement_ids: [IDS.REQ],
    start_at: "2027-01-04T00:00:00Z",
    end_at: "2027-01-25T00:00:00Z",
    state: "plan",
    source_version: 1,
    sync_status: "pending",
    sync_event_id: IDS.SYNC,
    synced_at: null,
    source: "demand",
    created_by: IDS.USER,
    created_at: "2026-12-27T10:30:00Z",
    updated_at: "2026-12-27T10:30:00Z",
    ...overrides,
  };
}

function iterationEnvelope(overrides: Record<string, unknown> = {}) {
  return {
    data: iteration(overrides),
    allowed_actions: ["update", "transition"],
    trace_id: "trace-1",
  };
}

function release(overrides: Record<string, unknown> = {}) {
  return {
    id: IDS.REL,
    scope: PROJECT_SCOPE,
    rev: 1,
    number: "1.2.0",
    name: "Payments patch",
    kind: "patch",
    parent: IDS.PARENT,
    main: "main",
    target: "release/1.2.0",
    must_merge: true,
    content: [{ kind: "baseline", id: IDS.CONTENT }],
    state: "plan",
    published_at: null,
    closed_at: null,
    source_version: 1,
    sync_status: "pending",
    sync_event_id: IDS.SYNC,
    synced_at: null,
    source: "demand",
    created_by: IDS.USER,
    created_at: "2026-12-27T10:40:00Z",
    updated_at: "2026-12-27T10:40:00Z",
    ...overrides,
  };
}

function releaseEnvelope(overrides: Record<string, unknown> = {}) {
  return {
    data: release(overrides),
    allowed_actions: ["update", "transition"],
    trace_id: "trace-1",
  };
}

let collabHandler: CollabHandler;
let collabRequests: CapturedRequest[];
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  collabRequests = [];
  collabHandler = () => errorResponse("INTERNAL", 500);
  fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl);
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = (init?.headers ?? {}) as Record<string, string>;
    const rawBody = typeof init?.body === "string" ? init.body : "";
    let body: unknown = null;
    if (rawBody) {
      try {
        body = JSON.parse(rawBody);
      } catch {
        body = rawBody;
      }
    }
    if (method === "GET" && url.pathname === "/api/workspaces") {
      return jsonResponse([WORKSPACE]);
    }
    if (method === "GET" && url.pathname === "/api/projects") {
      return jsonResponse({ projects: [PROJECT], total: 1 });
    }
    if (method === "GET" && url.pathname === "/api/tenants") {
      return jsonResponse({
        items: [
          {
            id: IDS.T,
            name: "Acme tenant",
            status: "active",
            role: "admin",
            workspace_ids: [IDS.W],
            pending: false,
          },
        ],
      });
    }
    if (url.pathname.startsWith("/api/collab/v1/")) {
      const req: CapturedRequest = { url, method, headers, body, rawBody };
      collabRequests.push(req);
      return collabHandler(req);
    }
    return errorResponse("NOT_FOUND", 404);
  });
  vi.stubGlobal("fetch", fetchMock);
  setApiInstance(new ApiClient("http://collab.test"));
});

afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

function makeNav(): { nav: NavigationAdapter; pushes: string[] } {
  const pushes: string[] = [];
  return {
    pushes,
    nav: {
      push: (path: string) => pushes.push(path),
      replace: () => {},
      back: () => {},
      pathname: "/acme/collab/iterations",
      searchParams: new URLSearchParams(),
      hash: "",
      getShareableUrl: (path: string) => `http://collab.test${path}`,
    },
  };
}

function renderPage(ui: ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0 },
      mutations: { retry: false },
    },
  });
  const { nav, pushes } = makeNav();
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <NavigationProvider value={nav}>{ui}</NavigationProvider>
    </QueryClientProvider>,
  );
  return { ...result, pushes, queryClient };
}

async function chooseWorkspace(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByTestId("scope-workspace-select"));
  await user.click(await screen.findByRole("option", { name: /Acme/ }));
  await waitFor(() =>
    expect(screen.queryByRole("option", { name: /Acme/ })).not.toBeInTheDocument(),
  );
  // Let any pending focus restoration from the closed popup settle before the
  // caller focuses its next field.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

async function pickRequirement(
  user: ReturnType<typeof userEvent.setup>,
  optionName: RegExp | string,
) {
  if (!screen.queryByRole("listbox", { name: "Related requirements" })) {
    await user.click(screen.getByTestId("requirement-ids-picker"));
  }
  await user.click(await screen.findByRole("option", { name: optionName }));
}

async function closePicker(user: ReturnType<typeof userEvent.setup>) {
  await user.keyboard("{Escape}");
}

async function pickContent(
  user: ReturnType<typeof userEvent.setup>,
  index: number,
  optionName: RegExp | string,
) {
  await user.click(screen.getByTestId(`content-id-${index}`));
  await user.click(await screen.findByRole("option", { name: optionName }));
}

function wsPaths(): CollabPaths {
  return workspaceCollabPaths(paths.workspace("acme"));
}

function collabRequestsMatching(method: string, pathname: string): CapturedRequest[] {
  return collabRequests.filter((req) => req.method === method && req.url.pathname === pathname);
}

function bodyOf(req: CapturedRequest | undefined): Record<string, unknown> {
  if (!req) throw new Error("expected a captured request");
  return req.body as Record<string, unknown>;
}

function matchesScope(
  req: CapturedRequest,
  scope: { kind: string; tenant_id: string; workspace_id?: string; project_id?: string },
): boolean {
  const params = req.url.searchParams;
  if (params.get("scope_kind") !== scope.kind) return false;
  if (params.get("tenant_id") !== scope.tenant_id) return false;
  if (scope.kind !== "tenant" && params.get("workspace_id") !== scope.workspace_id) return false;
  if (scope.kind === "project" && params.get("project_id") !== scope.project_id) return false;
  return true;
}

function parentOptionRequests(): CapturedRequest[] {
  return collabRequestsMatching("GET", "/api/collab/v1/releases").filter(
    (req) => req.url.searchParams.get("limit") === "200",
  );
}

function releasePage(options: Array<Record<string, unknown>> = []) {
  return jsonResponse({ items: options, next_cursor: null });
}

describe("iterations list page", () => {
  it("lists iterations for the selected scope through the contract endpoint", async () => {
    collabHandler = () =>
      jsonResponse({
        items: [
          iteration(),
          iteration({ id: "44444444-4444-4444-8444-444444444499", name: "Sprint 13", state: "in_progress" }),
        ],
        next_cursor: null,
        trace_id: "trace-list",
      });
    const { container } = renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);

    expect(await screen.findByText("Sprint 12")).toBeInTheDocument();
    expect(screen.getByTestId(`iteration-row-${IDS.ITER}`)).toBeInTheDocument();
    expect(screen.getByText("Sprint 13")).toBeInTheDocument();
    expect(screen.getByText("In progress")).toBeInTheDocument();

    const listReq = collabRequestsMatching("GET", "/api/collab/v1/iterations")[0];
    expect(listReq).toBeDefined();
    expect(listReq!.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(listReq!.url.searchParams.get("tenant_id")).toBe(IDS.T);
    expect(listReq!.url.searchParams.get("workspace_id")).toBe(IDS.W);
    expect(listReq!.url.searchParams.get("limit")).toBe("50");

    expect(screen.getByTestId("permission-hint")).toBeInTheDocument();
    expect(screen.getByText(/only be created from the demand side/i)).toBeInTheDocument();
    expect(screen.getByTestId("new-iteration-button")).toBeEnabled();
    expect(container.querySelector("h1")).toHaveTextContent("Iterations");
  });

  it("renders goal and the readable requirement count from the list payload", async () => {
    collabHandler = () => jsonResponse({ items: [iteration()], next_cursor: null });
    renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);

    expect(await screen.findByText("Sprint 12")).toBeInTheDocument();
    expect(screen.getByText("Deliver the planning increment")).toBeInTheDocument();
    expect(screen.getByTestId(`iteration-requirement-count-${IDS.ITER}`)).toHaveTextContent("1");
  });

  it("loads the next page with the returned cursor and filters by state", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      const cursor = req.url.searchParams.get("cursor");
      const state = req.url.searchParams.get("state");
      if (cursor === "cursor-2") {
        return jsonResponse({
          items: [iteration({ id: "44444444-4444-4444-8444-444444444498", name: "Sprint 13" })],
          next_cursor: null,
        });
      }
      if (state === "in_progress") {
        return jsonResponse({
          items: [iteration({ id: "44444444-4444-4444-8444-444444444497", name: "Running sprint", state: "in_progress" })],
          next_cursor: null,
        });
      }
      return jsonResponse({ items: [iteration()], next_cursor: "cursor-2" });
    };
    renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByText("Sprint 12");

    await user.click(screen.getByTestId("load-more-iterations"));
    expect(await screen.findByText("Sprint 13")).toBeInTheDocument();
    const pageTwo = collabRequestsMatching("GET", "/api/collab/v1/iterations").at(-1);
    expect(pageTwo!.url.searchParams.get("cursor")).toBe("cursor-2");

    await user.click(screen.getByTestId("iteration-state-filter"));
    await user.click(await screen.findByRole("option", { name: "In progress" }));
    expect(await screen.findByText("Running sprint")).toBeInTheDocument();
    const filtered = collabRequestsMatching("GET", "/api/collab/v1/iterations").at(-1);
    expect(filtered!.url.searchParams.get("state")).toBe("in_progress");
  });

  it("shows empty state, error state, and deep-links the create route with the selected scope", async () => {
    collabHandler = () => jsonResponse({ items: [], next_cursor: null });
    const { pushes } = renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);
    expect(await screen.findByText("No iterations yet")).toBeInTheDocument();

    await userEvent.setup().click(screen.getByTestId("new-iteration-button"));
    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(pushes[0]).toBe(
      `${wsPaths().iterationNew()}?scope_kind=workspace&tenant_id=${IDS.T}&workspace_id=${IDS.W}`,
    );
  });

  it("surfaces permission errors and retries through the contract error envelope", async () => {
    const user = userEvent.setup();
    let calls = 0;
    collabHandler = () => {
      calls += 1;
      if (calls === 1) return errorResponse("DENIED", 403);
      return jsonResponse({ items: [iteration()], next_cursor: null });
    };
    renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);

    const alert = await screen.findByTestId("collab-error");
    expect(alert).toHaveTextContent("You do not have permission to perform this action.");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Sprint 12")).toBeInTheDocument();
  });

  it("reads a deep-linked project scope from the URL on list pages", async () => {
    window.history.replaceState(
      {},
      "",
      `/?scope_kind=project&tenant_id=${IDS.T}&workspace_id=${IDS.W}&project_id=${IDS.P}`,
    );
    collabHandler = () => jsonResponse({ items: [iteration()], next_cursor: null });
    renderPage(<IterationsPage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByText("Sprint 12");
    const listReq = collabRequestsMatching("GET", "/api/collab/v1/iterations")[0];
    expect(listReq!.url.searchParams.get("scope_kind")).toBe("project");
    expect(listReq!.url.searchParams.get("project_id")).toBe(IDS.P);
  });
});

describe("iteration create page", () => {
  it("requires an explicit scope, validates fields, and posts the contract payload with an idempotency key", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/iterations") {
        return jsonResponse(iterationEnvelope({ rev: 1 }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    // No scope chosen yet: scope + required fields fail without a POST.
    await user.click(screen.getByTestId("submit-iteration"));
    expect(await screen.findByTestId("error-scope")).toBeInTheDocument();
    expect(screen.getByTestId("error-iteration-name")).toBeInTheDocument();
    expect(screen.getByTestId("error-iteration-start-at")).toBeInTheDocument();
    expect(collabRequestsMatching("POST", "/api/collab/v1/iterations")).toHaveLength(0);

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await user.click(screen.getByTestId("submit-iteration"));

    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(pushes[0]).toBe(wsPaths().iterationDetail(IDS.ITER));

    const post = collabRequestsMatching("POST", "/api/collab/v1/iterations")[0];
    expect(post).toBeDefined();
    expect(post!.headers["Idempotency-Key"]).toBeTruthy();
    expect(post!.headers["If-Match"]).toBeUndefined();
    expect(bodyOf(post)).toEqual({
      scope: WORKSPACE_SCOPE,
      name: "Sprint 12",
      start_at: new Date("2027-01-04T09:00").toISOString(),
    });
  });

  it("posts goal and ordered requirement_ids with the create payload", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/iterations") {
        return jsonResponse(
          iterationEnvelope({
            goal: "Ship planning increment",
            requirement_ids: [IDS.REQ, IDS.REQ2],
          }),
          201,
        );
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    await user.type(screen.getByLabelText("Goal"), "Ship planning increment");
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await pickRequirement(user, /Requirement One/);
    await pickRequirement(user, /Requirement Two/);
    await closePicker(user);
    await user.click(screen.getByTestId("submit-iteration"));

    await waitFor(() => expect(pushes).toHaveLength(1));
    const post = collabRequestsMatching("POST", "/api/collab/v1/iterations")[0]!;
    expect(bodyOf(post)).toEqual({
      scope: WORKSPACE_SCOPE,
      name: "Sprint 12",
      goal: "Ship planning increment",
      requirement_ids: [IDS.REQ, IDS.REQ2],
      start_at: new Date("2027-01-04T09:00").toISOString(),
    });
  });

  it("selects requirement IDs without duplicates and allows removing them", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/iterations") {
        return jsonResponse(iterationEnvelope({ requirement_ids: [IDS.REQ] }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await pickRequirement(user, /Requirement One/);
    // Selecting the same option again toggles it off instead of duplicating.
    await pickRequirement(user, /Requirement One/);
    expect(
      screen.queryByRole("button", { name: "Remove Requirement One" }),
    ).not.toBeInTheDocument();
    await pickRequirement(user, /Requirement One/);
    await closePicker(user);
    await user.click(screen.getByTestId("submit-iteration"));

    await waitFor(() => expect(pushes).toHaveLength(1));
    const post = collabRequestsMatching("POST", "/api/collab/v1/iterations")[0]!;
    expect(bodyOf(post)).toMatchObject({ requirement_ids: [IDS.REQ] });
  });

  it("rejects a goal over 2000 characters before submitting", async () => {
    const user = userEvent.setup();
    renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    fireEvent.change(screen.getByLabelText("Goal"), { target: { value: "g".repeat(2001) } });
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await user.click(screen.getByTestId("submit-iteration"));

    expect(await screen.findByTestId("error-iteration-goal")).toHaveTextContent(
      "This value is too long.",
    );
    expect(collabRequestsMatching("POST", "/api/collab/v1/iterations")).toHaveLength(0);
  });

  it("keeps the form when the server denies creation and shows the localized error", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "POST") return errorResponse("DENIED", 403);
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await user.click(screen.getByTestId("submit-iteration"));

    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "You do not have permission to perform this action.",
    );
    expect(pushes).toHaveLength(0);
  });

  it("rejects an end time that is not after the start without calling the server", async () => {
    const user = userEvent.setup();
    renderPage(<IterationCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-iteration");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Name"), "Sprint 12");
    await user.type(screen.getByLabelText("Start"), "2027-01-04T09:00");
    await user.type(screen.getByLabelText("End"), "2027-01-04T09:00");
    await user.click(screen.getByTestId("submit-iteration"));

    expect(await screen.findByTestId("error-iteration-end-at")).toHaveTextContent(
      "The end must be after the start.",
    );
    expect(collabRequestsMatching("POST", "/api/collab/v1/iterations")).toHaveLength(0);
  });
});

describe("iteration detail page", () => {
  it("renders overview, updates a changed field with If-Match, and sends transitions", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse(iterationEnvelope({ rev: 2 }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse(iterationEnvelope({ ...bodyOf(req), rev: 3 }));
      }
      if (
        req.method === "POST" &&
        req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}/transition`
      ) {
        return jsonResponse(iterationEnvelope({ state: "in_progress", rev: 4 }));
      }
      return errorResponse("INTERNAL", 500);
    };
    const { queryClient } = renderPage(
      <IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />,
    );

    expect(await screen.findByRole("heading", { name: "Sprint 12" })).toBeInTheDocument();
    expect(screen.getByTestId("iteration-goal-value")).toHaveTextContent("Deliver the planning increment");
    expect(screen.getByTestId(`iteration-requirement-${IDS.REQ}`)).toBeInTheDocument();
    expect(
      await within(screen.getByTestId(`iteration-requirement-${IDS.REQ}`)).findByText("Requirement One"),
    ).toBeInTheDocument();
    expect(screen.getByTestId(`iteration-requirement-${IDS.REQ}`)).not.toHaveTextContent(IDS.REQ);
    expect(screen.getByText("21 days")).toBeInTheDocument();
    expect(screen.getByTestId("permission-hint")).toBeInTheDocument();
    expect(screen.queryByTestId("new-iteration-button")).not.toBeInTheDocument();
    expect(
      screen.getAllByText("Changing the scope requires both the scope change and update permissions."),
    ).toHaveLength(1);

    // No-op save reports no_changes instead of sending an empty patch.
    await user.click(screen.getByTestId("save-iteration"));
    expect(await screen.findByText("Change at least one field before saving.")).toBeInTheDocument();
    expect(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)).toHaveLength(0);

    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Sprint 12b");
    await user.click(screen.getByTestId("save-iteration"));

    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)).toHaveLength(1),
    );
    const patch = collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)[0]!;
    expect(patch.headers["If-Match"]).toBe("2");
    expect(patch.headers["Idempotency-Key"]).toBeTruthy();
    expect(bodyOf(patch)).toEqual({ name: "Sprint 12b" });
    await waitFor(() =>
      expect(
        (queryClient.getQueryData(collabKeys.iterationDetail(IDS.T, IDS.ITER)) as { data?: { rev?: number } } | undefined)
          ?.data?.rev,
      ).toBe(3),
    );

    await user.click(screen.getByTestId("transition-submit"));
    await waitFor(() =>
      expect(
        collabRequestsMatching("POST", `/api/collab/v1/iterations/${IDS.ITER}/transition`),
      ).toHaveLength(1),
    );
    const transition = collabRequestsMatching(
      "POST",
      `/api/collab/v1/iterations/${IDS.ITER}/transition`,
    )[0]!;
    // The detail cache was updated by the PATCH response (rev 3).
    expect(transition.headers["If-Match"]).toBe("3");
    expect(transition.headers["Idempotency-Key"]).toBeTruthy();
    expect(bodyOf(transition)).toEqual({ to: "in_progress" });
    expect((await screen.findAllByText("In progress")).length).toBeGreaterThan(0);
  });

  it("replaces requirement_ids as a whole set and clears it with []", async () => {
    const user = userEvent.setup();
    let patchCount = 0;
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse(iterationEnvelope({ rev: 1, requirement_ids: [IDS.REQ] }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        patchCount += 1;
        return jsonResponse(iterationEnvelope({ ...bodyOf(req), rev: patchCount + 1 }));
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "Sprint 12" });

    await pickRequirement(user, /Requirement Two/);
    await closePicker(user);
    await user.click(screen.getByTestId("save-iteration"));
    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)).toHaveLength(1),
    );
    expect(bodyOf(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)[0])).toEqual({
      requirement_ids: [IDS.REQ, IDS.REQ2],
    });

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Remove Requirement Two" })).toBeInTheDocument(),
    );
    await user.click(
      within(screen.getByTestId("requirement-ids-picker")).getByRole("button", { name: "Clear" }),
    );
    await user.click(screen.getByTestId("save-iteration"));
    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)).toHaveLength(2),
    );
    expect(bodyOf(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)[1])).toEqual({
      requirement_ids: [],
    });
  });

  it("shows only readable requirement references and preserves them on unrelated edits", async () => {
    const user = userEvent.setup();
    let patchCount = 0;
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        // The server filtered an unreadable stored reference; only REQ comes back.
        return jsonResponse(iterationEnvelope({ rev: 1, requirement_ids: [IDS.REQ] }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        patchCount += 1;
        if (patchCount === 1) {
          return jsonResponse(iterationEnvelope({ ...bodyOf(req), rev: 2, requirement_ids: [IDS.REQ] }));
        }
        return errorResponse("DENIED", 403);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "Sprint 12" });
    expect(screen.getByTestId(`iteration-requirement-${IDS.REQ}`)).toBeInTheDocument();
    expect(screen.queryByTestId(`iteration-requirement-${IDS.REQ2}`)).not.toBeInTheDocument();
    expect(screen.getByTestId("iteration-requirements-filter-hint")).toHaveTextContent(
      "Only requirements you can read are displayed. Replacing the list is rejected when hidden associations exist.",
    );

    // Editing an unrelated field omits requirement_ids so hidden associations survive.
    await user.type(screen.getByLabelText("Name"), " edited");
    await user.click(screen.getByTestId("save-iteration"));
    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)).toHaveLength(1),
    );
    expect(bodyOf(collabRequestsMatching("PATCH", `/api/collab/v1/iterations/${IDS.ITER}`)[0])).toEqual({
      name: "Sprint 12 edited",
    });

    // Replacing the list is rejected by the server while hidden associations exist.
    await waitFor(() =>
      expect(screen.getByTestId("requirement-ids-picker")).toBeInTheDocument(),
    );
    await pickRequirement(user, /Requirement Two/);
    await closePicker(user);
    await user.click(screen.getByTestId("save-iteration"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "You do not have permission to perform this action.",
    );
  });

  it("locks the scope after sync and maps scope-change and revision conflicts", async () => {
    const user = userEvent.setup();
    let patchCall = 0;
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse(
          iterationEnvelope({
            rev: 5,
            sync_status: "success",
            synced_at: "2026-12-27T11:00:00Z",
          }),
        );
      }
      if (req.method === "PATCH") {
        patchCall += 1;
        if (patchCall === 1) return errorResponse("INVALID_FIELD", 400, "scope");
        return errorResponse("REV_CONFLICT", 409);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);

    await screen.findByRole("heading", { name: "Sprint 12" });
    expect(
      screen.getByText("Scope is locked after sync and can no longer be changed."),
    ).toBeInTheDocument();
    expect(
      screen.getAllByText("Changing the scope requires both the scope change and update permissions."),
    ).toHaveLength(1);
    const kindSelect = screen.getByTestId("scope-kind-select");
    expect(kindSelect).toBeDisabled();

    await user.type(screen.getByLabelText("Name"), " edited");
    await user.click(screen.getByTestId("save-iteration"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "Scope is locked after sync and can no longer be changed.",
    );

    await user.click(screen.getByTestId("save-iteration"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "This item was changed by someone else. Reload and try again.",
    );
  });

  it("requires a reason when reopening a finished iteration", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse(iterationEnvelope({ state: "completed", rev: 7 }));
      }
      if (req.method === "POST" && req.url.pathname.endsWith("/transition")) {
        return jsonResponse(iterationEnvelope({ state: "plan", rev: 8 }));
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "Sprint 12" });
    expect(
      screen.getByText("Reopening a finished iteration requires the reopen permission."),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId("transition-submit"));
    expect(await screen.findByTestId("transition-reason-error")).toBeInTheDocument();
    expect(
      collabRequestsMatching("POST", `/api/collab/v1/iterations/${IDS.ITER}/transition`),
    ).toHaveLength(0);

    await user.type(screen.getByTestId("transition-reason"), "Reopening for follow-up");
    await user.click(screen.getByTestId("transition-submit"));
    await waitFor(() =>
      expect(
        collabRequestsMatching("POST", `/api/collab/v1/iterations/${IDS.ITER}/transition`),
      ).toHaveLength(1),
    );
    const transition = collabRequestsMatching(
      "POST",
      `/api/collab/v1/iterations/${IDS.ITER}/transition`,
    )[0]!;
    expect(transition.headers["If-Match"]).toBe("7");
    expect(bodyOf(transition)).toEqual({ to: "plan", reason: "Reopening for follow-up" });
  });

  it("uses readable-empty wording with a filter hint and hides edit and transition when not allowed", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse({
          data: iteration({ requirement_ids: [] }),
          allowed_actions: [],
          trace_id: "trace-1",
        });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "Sprint 12" });
    expect(screen.getByText("No readable related requirements.")).toBeInTheDocument();
    expect(screen.getByTestId("iteration-requirements-filter-hint")).toBeInTheDocument();
    expect(screen.queryByTestId("save-iteration")).not.toBeInTheDocument();
    expect(screen.queryByTestId("transition-submit")).not.toBeInTheDocument();
    expect(screen.queryByText("Edit iteration")).not.toBeInTheDocument();
    expect(screen.queryByText("State changes")).not.toBeInTheDocument();
  });

  it("keeps transitions available while hiding edit when allowed_actions omits update", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/iterations/${IDS.ITER}`) {
        return jsonResponse({
          data: iteration(),
          allowed_actions: ["transition"],
          trace_id: "trace-1",
        });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "Sprint 12" });
    expect(screen.getByTestId("transition-submit")).toBeInTheDocument();
    expect(screen.queryByTestId("save-iteration")).not.toBeInTheDocument();
    expect(screen.queryByText("Edit iteration")).not.toBeInTheDocument();
  });

  it("shows the not-found state for missing or hidden iterations", async () => {
    collabHandler = () => errorResponse("NOT_FOUND", 404);
    renderPage(<IterationDetailPage id={IDS.ITER} tenantId={IDS.T} paths={wsPaths()} />);
    expect(await screen.findByRole("heading", { name: "Iteration not found" })).toBeInTheDocument();
    expect(
      screen.getByText("The iteration does not exist or is not visible in this scope."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("collab-error")).not.toBeInTheDocument();
    const back = screen.getByText("Back to list").closest("a");
    expect(back).not.toBeNull();
    expect(back).toHaveAttribute("href", wsPaths().iterations());
  });
});

describe("releases list page", () => {
  it("lists releases with parent, content-free columns, and deep-links create", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        // Simulate T-05a exact-scope filtering: only workspace-scoped rows exist.
        if (!matchesScope(req, WORKSPACE_SCOPE)) return releasePage();
        if (req.url.searchParams.get("limit") === "200") {
          return releasePage([
            release({ id: IDS.PARENT, number: "1.1.0", name: "Base", kind: "major", parent: null, scope: WORKSPACE_SCOPE }),
          ]);
        }
        return releasePage([
          release({ scope: WORKSPACE_SCOPE }),
          release({ id: "55555555-5555-4555-8555-555555555559", number: "2.0.0", name: "Version 2", kind: "major", parent: null, target: "release/2.0.0", state: "published", scope: WORKSPACE_SCOPE }),
        ]);
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<ReleasesPage tenantId={IDS.T} paths={wsPaths()} />);

    expect(await screen.findByText("1.2.0")).toBeInTheDocument();
    expect(screen.getByText("Payments patch")).toBeInTheDocument();
    expect(screen.getByText("Version 2")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByTestId(`release-parent-${IDS.REL}`)).toHaveTextContent("1.1.0 — Base"),
    );
    expect(screen.getByTestId(`release-parent-${IDS.REL}`)).not.toHaveTextContent(IDS.PARENT);
    expect(screen.getByText("2.0.0")).toBeInTheDocument();
    expect(screen.getByText("Published")).toBeInTheDocument();
    expect(screen.getByText("No parent")).toBeInTheDocument();

    const listReq = collabRequestsMatching("GET", "/api/collab/v1/releases").find(
      (req) => req.url.searchParams.get("limit") !== "200",
    )!;
    expect(listReq.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(listReq.url.searchParams.get("tenant_id")).toBe(IDS.T);
    expect(listReq.url.searchParams.get("workspace_id")).toBe(IDS.W);
    const parentReq = parentOptionRequests()[0]!;
    expect(parentReq.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(parentReq.url.searchParams.get("workspace_id")).toBe(IDS.W);

    await user.click(screen.getByTestId("new-release-button"));
    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(pushes[0]).toBe(
      `${wsPaths().releaseNew()}?scope_kind=workspace&tenant_id=${IDS.T}&workspace_id=${IDS.W}`,
    );
  });

  it("shows hidden and unresolved parent wording without raw UUIDs", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        if (req.url.searchParams.get("limit") === "200") return releasePage();
        return releasePage([
          release({ id: "55555555-5555-4555-8555-555555555558", number: "1.2.1", kind: "patch", parent: null }),
          release({ id: "55555555-5555-4555-8555-555555555559", number: "1.2.2", kind: "patch", parent: IDS.PARENT }),
        ]);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleasesPage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByText("1.2.1");
    await waitFor(() => {
      expect(screen.getByTestId("release-parent-55555555-5555-4555-8555-555555555558")).toHaveTextContent(
        "Parent reference is hidden or unavailable.",
      );
      expect(screen.getByTestId("release-parent-55555555-5555-4555-8555-555555555559")).toHaveTextContent(
        "Parent reference is not listed in this scope.",
      );
    });
    expect(screen.queryByText(IDS.PARENT)).not.toBeInTheDocument();
    expect(screen.queryByText("No parent")).not.toBeInTheDocument();
  });

  it("shows the empty state and supports state filtering", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.url.searchParams.get("state") === "published") {
        return jsonResponse({ items: [release({ number: "2.0.0", state: "published", parent: null })], next_cursor: null });
      }
      return jsonResponse({ items: [], next_cursor: null });
    };
    renderPage(<ReleasesPage tenantId={IDS.T} paths={wsPaths()} />);
    expect(await screen.findByText("No releases yet")).toBeInTheDocument();

    await user.click(screen.getByTestId("release-state-filter"));
    await user.click(await screen.findByRole("option", { name: "Published" }));
    expect(await screen.findByText("2.0.0")).toBeInTheDocument();
    expect(collabRequestsMatching("GET", "/api/collab/v1/releases").at(-1)!.url.searchParams.get("state")).toBe(
      "published",
    );
  });
});

describe("release create page", () => {
  it("requires explicit scope, kind-dependent parent, and content validation", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [release({ id: IDS.PARENT, number: "1.1.0", parent: null })], next_cursor: null });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");

    await user.click(screen.getByTestId("submit-release"));
    expect(await screen.findByTestId("error-scope")).toBeInTheDocument();
    expect(screen.getByTestId("error-release-number")).toBeInTheDocument();
    expect(screen.getByTestId("error-release-target")).toBeInTheDocument();
    expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(0);

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Version number"), "1.2.0");
    await user.click(screen.getByTestId("release-kind-select"));
    await user.click(await screen.findByRole("option", { name: "Patch" }));
    // Patch defaults must-merge to on and requires a parent.
    expect(screen.getByRole("switch", { name: "Must merge" })).toBeChecked();
    await user.type(screen.getByLabelText("Target branch"), "release/1.2.0");
    await user.click(screen.getByTestId("submit-release"));
    expect(await screen.findByTestId("error-release-parent")).toHaveTextContent(
      "Select a parent version.",
    );
    expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(0);
  });

  it("creates a patch release with scope-filtered parent options and content references", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        // Exact-scope behavior: parent candidates exist only for this workspace.
        if (!matchesScope(req, WORKSPACE_SCOPE) || req.url.searchParams.get("limit") !== "200") {
          return releasePage();
        }
        return releasePage([
          release({ id: IDS.PARENT, number: "1.1.0", name: "Base", kind: "major", parent: null, scope: WORKSPACE_SCOPE }),
        ]);
      }
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse(releaseEnvelope({ parent: IDS.PARENT, content: [{ kind: "change", id: IDS.CONTENT2 }] }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");
    // No parent query before an explicit scope is chosen.
    expect(parentOptionRequests()).toHaveLength(0);

    await chooseWorkspace(user);
    await waitFor(() => expect(parentOptionRequests()).toHaveLength(1));
    const parentReq = parentOptionRequests()[0]!;
    expect(parentReq.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(parentReq.url.searchParams.get("tenant_id")).toBe(IDS.T);
    expect(parentReq.url.searchParams.get("workspace_id")).toBe(IDS.W);
    expect(parentReq.url.searchParams.get("limit")).toBe("200");
    expect(screen.queryByText(IDS.PARENT)).not.toBeInTheDocument();

    await user.type(screen.getByLabelText("Version number"), "1.2.0");
    await user.click(screen.getByTestId("release-kind-select"));
    await user.click(await screen.findByRole("option", { name: "Patch" }));
    await waitFor(() => expect(screen.getByTestId("release-parent-select")).toBeEnabled());
    await user.click(screen.getByTestId("release-parent-select"));
    await user.click(await screen.findByRole("option", { name: "1.1.0 — Base" }));
    await user.type(screen.getByLabelText("Target branch"), "release/1.2.0");
    await user.click(screen.getByRole("button", { name: "Add reference" }));
    await pickContent(user, 0, /Change Two/);
    await user.click(screen.getByTestId("submit-release"));

    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(pushes[0]).toBe(wsPaths().releaseDetail(IDS.REL));
    const post = collabRequestsMatching("POST", "/api/collab/v1/releases")[0]!;
    expect(post.headers["Idempotency-Key"]).toBeTruthy();
    expect(post.headers["If-Match"]).toBeUndefined();
    expect(bodyOf(post)).toEqual({
      scope: WORKSPACE_SCOPE,
      number: "1.2.0",
      kind: "patch",
      parent: IDS.PARENT,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [{ kind: "change", id: IDS.CONTENT2 }],
    });
  });

  it("queries parent options with the deep-linked project scope", async () => {
    const user = userEvent.setup();
    window.history.replaceState(
      {},
      "",
      `/?scope_kind=project&tenant_id=${IDS.T}&workspace_id=${IDS.W}&project_id=${IDS.P}`,
    );
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        if (!matchesScope(req, PROJECT_SCOPE) || req.url.searchParams.get("limit") !== "200") {
          return releasePage();
        }
        return releasePage([
          release({ id: IDS.PARENT, number: "1.0.0", name: "Billing base", kind: "major", parent: null, scope: PROJECT_SCOPE }),
        ]);
      }
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse(releaseEnvelope({ scope: PROJECT_SCOPE, parent: IDS.PARENT, content: [] }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");
    await waitFor(() => expect(parentOptionRequests()).toHaveLength(1));
    const parentReq = parentOptionRequests()[0]!;
    expect(parentReq.url.searchParams.get("scope_kind")).toBe("project");
    expect(parentReq.url.searchParams.get("tenant_id")).toBe(IDS.T);
    expect(parentReq.url.searchParams.get("workspace_id")).toBe(IDS.W);
    expect(parentReq.url.searchParams.get("project_id")).toBe(IDS.P);
    expect(parentReq.url.searchParams.get("limit")).toBe("200");

    await user.type(screen.getByLabelText("Version number"), "1.0.1");
    await user.click(screen.getByTestId("release-kind-select"));
    await user.click(await screen.findByRole("option", { name: "Patch" }));
    await waitFor(() => expect(screen.getByTestId("release-parent-select")).toBeEnabled());
    await user.click(screen.getByTestId("release-parent-select"));
    await user.click(await screen.findByRole("option", { name: "1.0.0 — Billing base" }));
    await user.type(screen.getByLabelText("Target branch"), "release/1.0.1");
    await user.click(screen.getByTestId("submit-release"));

    await waitFor(() =>
      expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(1),
    );
    expect(bodyOf(collabRequestsMatching("POST", "/api/collab/v1/releases")[0])).toEqual({
      scope: PROJECT_SCOPE,
      number: "1.0.1",
      kind: "patch",
      parent: IDS.PARENT,
      main: "main",
      target: "release/1.0.1",
      must_merge: true,
      content: [],
    });
  });

  it("posts an independent release name and validates its length", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse(releaseEnvelope({ kind: "major", name: "Version 2", parent: null, content: [] }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Version number"), "2.0.0");
    await user.type(screen.getByLabelText("Release name"), "Version 2");
    await user.type(screen.getByLabelText("Target branch"), "release/2.0.0");
    await user.click(screen.getByTestId("submit-release"));
    await waitFor(() =>
      expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(1),
    );
    expect(bodyOf(collabRequestsMatching("POST", "/api/collab/v1/releases")[0])).toMatchObject({
      number: "2.0.0",
      name: "Version 2",
    });
  });

  it("rejects a release name over 200 characters", async () => {
    const user = userEvent.setup();
    renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Version number"), "2.0.0");
    fireEvent.change(screen.getByLabelText("Release name"), { target: { value: "n".repeat(201) } });
    await user.type(screen.getByLabelText("Target branch"), "release/2.0.0");
    await user.click(screen.getByTestId("submit-release"));

    expect(await screen.findByTestId("error-release-name")).toHaveTextContent(
      "This value is too long.",
    );
    expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(0);
  });

  it("defaults a major release to optional parent and must_merge off", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      if (req.method === "POST" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse(releaseEnvelope({ kind: "major", parent: null, must_merge: false, content: [] }), 201);
      }
      return errorResponse("INTERNAL", 500);
    };
    const { pushes } = renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");

    await chooseWorkspace(user);
    expect(screen.getByRole("switch", { name: "Must merge" })).not.toBeChecked();
    await user.type(screen.getByLabelText("Version number"), "2.0.0");
    await user.type(screen.getByLabelText("Target branch"), "release/2.0.0");
    await user.click(screen.getByTestId("submit-release"));

    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(bodyOf(collabRequestsMatching("POST", "/api/collab/v1/releases")[0])).toEqual({
      scope: WORKSPACE_SCOPE,
      number: "2.0.0",
      kind: "major",
      main: "main",
      target: "release/2.0.0",
      must_merge: false,
      content: [],
    });
  });

  it("validates empty content references and excludes already selected references", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseCreatePage tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByTestId("submit-release");

    await chooseWorkspace(user);
    await user.type(screen.getByLabelText("Version number"), "2.0.0");
    await user.type(screen.getByLabelText("Target branch"), "release/2.0.0");
    await user.click(screen.getByRole("button", { name: "Add reference" }));
    await user.click(screen.getByTestId("submit-release"));
    expect(await screen.findByTestId("error-content-0-id")).toHaveTextContent("This field is required.");

    await pickContent(user, 0, /Change One/);
    await user.click(screen.getByRole("button", { name: "Add reference" }));
    await user.click(screen.getByTestId("content-id-1"));
    expect(await screen.findByRole("option", { name: /Change Two/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Change One/ })).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(collabRequestsMatching("POST", "/api/collab/v1/releases")).toHaveLength(0);
  });
});

describe("release detail page", () => {
  it("renders content, edits with a minimal patch and If-Match, locks synced scope, and transitions", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        if (!matchesScope(req, PROJECT_SCOPE) || req.url.searchParams.get("limit") !== "200") {
          return releasePage();
        }
        return releasePage([
          release({ id: IDS.PARENT, number: "1.1.0", name: "Base", kind: "major", parent: null, scope: PROJECT_SCOPE }),
        ]);
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(
          releaseEnvelope({ rev: 3, sync_status: "success", synced_at: "2026-12-27T11:00:00Z" }),
        );
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(
          releaseEnvelope({
            ...bodyOf(req),
            rev: 4,
            sync_status: "success",
            synced_at: "2026-12-27T11:00:00Z",
          }),
        );
      }
      if (
        req.method === "POST" &&
        req.url.pathname === `/api/collab/v1/releases/${IDS.REL}/transition`
      ) {
        return jsonResponse(
          releaseEnvelope({ state: "in_development", rev: 5, sync_status: "success", synced_at: "2026-12-27T11:00:00Z" }),
        );
      }
      return errorResponse("INTERNAL", 500);
    };
    const { queryClient } = renderPage(
      <ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />,
    );

    expect(await screen.findByRole("heading", { name: "1.2.0" })).toBeInTheDocument();
    expect(screen.getByText("Payments patch")).toBeInTheDocument();
    expect(screen.getByTestId(`release-content-baseline-${IDS.CONTENT}`)).toBeInTheDocument();
    expect(
      await within(screen.getByTestId(`release-content-baseline-${IDS.CONTENT}`)).findByText("Baseline One"),
    ).toBeInTheDocument();
    expect(screen.getByTestId(`release-content-baseline-${IDS.CONTENT}`)).not.toHaveTextContent(
      IDS.CONTENT,
    );
    expect(screen.getByText("Scope is locked after sync and can no longer be changed.")).toBeInTheDocument();
    expect(screen.getByTestId("scope-kind-select")).toBeDisabled();
    expect(screen.queryByTestId("new-release-button")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByTestId("release-parent-value")).toHaveTextContent("1.1.0 — Base"),
    );
    // Locked scope change hint is rendered once by ScopeSelector, not duplicated by the form.
    expect(
      screen.getAllByText("Changing the scope requires both the scope change and update permissions."),
    ).toHaveLength(1);

    const parentFetchesBeforeSave = parentOptionRequests().length;
    const targetInput = screen.getByLabelText("Target branch");
    await user.clear(targetInput);
    await user.type(targetInput, "release/1.2.1");
    await user.click(screen.getByRole("button", { name: "Add reference" }));
    await pickContent(user, 1, /Change Two/);
    await user.click(screen.getByTestId("save-release"));

    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/releases/${IDS.REL}`)).toHaveLength(1),
    );
    const patch = collabRequestsMatching("PATCH", `/api/collab/v1/releases/${IDS.REL}`)[0]!;
    expect(patch.headers["If-Match"]).toBe("3");
    expect(patch.headers["Idempotency-Key"]).toBeTruthy();
    expect(bodyOf(patch)).toEqual({
      target: "release/1.2.1",
      content: [
        { kind: "baseline", id: IDS.CONTENT },
        { kind: "change", id: IDS.CONTENT2 },
      ],
    });
    await waitFor(() =>
      expect(
        (queryClient.getQueryData(collabKeys.releaseDetail(IDS.T, IDS.REL)) as { data?: { rev?: number } } | undefined)
          ?.data?.rev,
      ).toBe(4),
    );
    // Parent candidates are invalidated and refetched after a successful update.
    await waitFor(() => expect(parentOptionRequests().length).toBeGreaterThan(parentFetchesBeforeSave));

    await user.click(screen.getByTestId("transition-submit"));
    await waitFor(() =>
      expect(
        collabRequestsMatching("POST", `/api/collab/v1/releases/${IDS.REL}/transition`),
      ).toHaveLength(1),
    );
    const transition = collabRequestsMatching(
      "POST",
      `/api/collab/v1/releases/${IDS.REL}/transition`,
    )[0]!;
    expect(transition.headers["If-Match"]).toBe("4");
    expect(bodyOf(transition)).toEqual({ to: "in_development" });
    expect((await screen.findAllByText("In development")).length).toBeGreaterThan(0);
  });

  it("hides detaching an existing parent, excludes self, and maps parent validation errors", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        if (!matchesScope(req, PROJECT_SCOPE) || req.url.searchParams.get("limit") !== "200") {
          return releasePage();
        }
        return releasePage([
          // The exact-scope list includes the release itself; it must not be a parent candidate.
          release({ id: IDS.REL, number: "1.2.0", name: "Payments patch", scope: PROJECT_SCOPE }),
          release({ id: IDS.PARENT, number: "1.1.0", name: "Base", kind: "major", parent: null, scope: PROJECT_SCOPE }),
          release({ id: "55555555-5555-4555-8555-555555555550", number: "1.0.0", name: "Older", kind: "major", parent: null, scope: PROJECT_SCOPE }),
        ]);
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(releaseEnvelope({ rev: 2 }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return errorResponse("INVALID_FIELD", 400, "parent");
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    await waitFor(() => expect(parentOptionRequests()).toHaveLength(1));
    const parentReq = parentOptionRequests()[0]!;
    expect(parentReq.url.searchParams.get("scope_kind")).toBe("project");
    expect(parentReq.url.searchParams.get("workspace_id")).toBe(IDS.W);
    expect(parentReq.url.searchParams.get("project_id")).toBe(IDS.P);
    expect(parentReq.url.searchParams.get("limit")).toBe("200");
    // Unlocked edit still shows the scope-change hint once (form-level).
    expect(
      screen.getAllByText("Changing the scope requires both the scope change and update permissions."),
    ).toHaveLength(1);

    await user.click(screen.getByTestId("release-edit-parent-select"));
    expect(await screen.findByRole("option", { name: "1.0.0 — Older" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "1.2.0 — Payments patch" })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "No parent" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("option", { name: "1.0.0 — Older" }));
    await user.click(screen.getByTestId("save-release"));

    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "Parent version cannot be cleared or is invalid.",
    );
    expect(bodyOf(collabRequestsMatching("PATCH", `/api/collab/v1/releases/${IDS.REL}`)[0])).toEqual({
      parent: "55555555-5555-4555-8555-555555555550",
    });
  });

  it("shows the synced scope rejection hint for release edits", async () => {
    const user = userEvent.setup();
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(releaseEnvelope({ rev: 4, sync_status: "success", synced_at: "2026-12-27T11:00:00Z" }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return errorResponse("INVALID_FIELD", 400, "scope");
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    expect(
      screen.getByText("Scope is locked after sync and can no longer be changed."),
    ).toBeInTheDocument();
    expect(
      screen.getAllByText("Changing the scope requires both the scope change and update permissions."),
    ).toHaveLength(1);

    await user.type(screen.getByLabelText("Release name"), " updated");
    await user.click(screen.getByTestId("save-release"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "Scope is locked after sync and can no longer be changed.",
    );
  });

  it("filters unreadable parent and content references and keeps them on unrelated edits", async () => {
    const user = userEvent.setup();
    let patchCount = 0;
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        // Server filtered the hidden parent and hidden content reference.
        return jsonResponse(releaseEnvelope({ rev: 2, parent: null, content: [] }));
      }
      if (req.method === "PATCH" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        patchCount += 1;
        if (patchCount === 1) {
          return jsonResponse(releaseEnvelope({ ...bodyOf(req), rev: 3, parent: null, content: [] }));
        }
        return errorResponse("DENIED", 403);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    expect(screen.getAllByText("No readable content references.").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Parent reference is hidden or unavailable.").length).toBeGreaterThan(0);
    expect(screen.queryByText("No parent")).not.toBeInTheDocument();
    expect(screen.queryByText(IDS.PARENT)).not.toBeInTheDocument();
    expect(screen.getAllByText(/Only readable parent and content references are displayed/).length).toBeGreaterThan(0);
    expect(screen.getByTestId("release-references-filter-hint")).toBeInTheDocument();

    const targetInput = screen.getByLabelText("Target branch");
    await user.clear(targetInput);
    await user.type(targetInput, "release/1.2.1");
    await user.click(screen.getByTestId("save-release"));
    await waitFor(() =>
      expect(collabRequestsMatching("PATCH", `/api/collab/v1/releases/${IDS.REL}`)).toHaveLength(1),
    );
    expect(bodyOf(collabRequestsMatching("PATCH", `/api/collab/v1/releases/${IDS.REL}`)[0])).toEqual({
      target: "release/1.2.1",
    });

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Add reference" })).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: "Add reference" }));
    await pickContent(user, 0, /Change Two/);
    await user.click(screen.getByTestId("save-release"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "You do not have permission to perform this action.",
    );
  });

  it("shows unresolved parent wording instead of a raw parent UUID", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return releasePage();
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(releaseEnvelope({ rev: 2, parent: IDS.PARENT }));
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    await waitFor(() =>
      expect(screen.getByTestId("release-parent-value")).toHaveTextContent(
        "Parent reference is not listed in this scope.",
      ),
    );
    expect(parentOptionRequests()[0]!.url.searchParams.get("scope_kind")).toBe("project");
    expect(screen.queryByText(IDS.PARENT)).not.toBeInTheDocument();
    const parentPicker = screen.getByTestId("release-edit-parent-select");
    await waitFor(() => expect(parentPicker).toHaveTextContent("Unavailable"));
    expect(parentPicker).not.toHaveTextContent(IDS.PARENT);
    await userEvent.setup().click(parentPicker);
    expect(
      screen.queryByRole("option", { name: "Parent reference is not listed in this scope." }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: IDS.PARENT })).not.toBeInTheDocument();
  });

  it("hides edit and transition surfaces the detail envelope does not allow", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return releasePage();
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse({ data: release(), allowed_actions: [], trace_id: "trace-1" });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    expect(screen.queryByTestId("save-release")).not.toBeInTheDocument();
    expect(screen.queryByTestId("transition-submit")).not.toBeInTheDocument();
    expect(screen.queryByText("Edit release")).not.toBeInTheDocument();
    expect(screen.queryByText("State changes")).not.toBeInTheDocument();
    // Overview remains readable and the parent still resolves.
    expect(screen.getByTestId("release-parent-value")).toBeInTheDocument();
  });

  it("keeps edit available while hiding transition-only actions not listed in allowed_actions", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return releasePage();
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse({ data: release(), allowed_actions: ["update"], trace_id: "trace-1" });
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });
    expect(screen.getByTestId("save-release")).toBeInTheDocument();
    expect(screen.queryByTestId("transition-submit")).not.toBeInTheDocument();
    expect(screen.queryByText("State changes")).not.toBeInTheDocument();
  });

  it("maps merge and gate errors when closing a published release", async () => {
    const user = userEvent.setup();
    let calls = 0;
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      if (req.method === "GET" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}`) {
        return jsonResponse(releaseEnvelope({ state: "published", rev: 9 }));
      }
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/execution/releases") {
        return jsonResponse({
          items: [
            {
              id: IDS.REL,
              scope: PROJECT_SCOPE,
              master: {
                number: "1.2.0",
                name: "Payments patch",
                kind: "patch",
                parent: IDS.PARENT,
                main: "main",
                target: "release/1.2.0",
                must_merge: true,
                content: [{ kind: "baseline", id: IDS.CONTENT }],
                state: "published",
                published_at: "2026-12-27T11:00:00Z",
                closed_at: null,
                source_version: 1,
                updated_at: "2026-12-27T11:00:00Z",
              },
              local: {
                story_ids: [],
                progress: { total: 0, done: 0 },
                acceptance_summary: { result: "pending", round: 0, updated_at: "" },
                merge_back: {
                  status: "verified",
                  source: "release/1.2.0",
                  target: "main",
                  commit: "abcdef1",
                  pr: "99999999-9999-4999-8999-999999999912",
                  proof: { type: "test", ref: "e2e-close", note: null },
                  updated_at: "2026-12-27T11:00:00Z",
                },
              },
              stale: false,
              stale_reason: null,
              sync_status: "success",
            },
          ],
          next_cursor: null,
        });
      }
      if (req.method === "POST" && req.url.pathname === `/api/collab/v1/releases/${IDS.REL}/transition`) {
        calls += 1;
        return calls === 1 ? errorResponse("MERGE_REQUIRED", 422) : errorResponse("GATE_PENDING", 422);
      }
      return errorResponse("INTERNAL", 500);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    await screen.findByRole("heading", { name: "1.2.0" });

    // Published releases can close or cancel; the default target is Closed.
    await user.click(screen.getByTestId("transition-submit"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent(
      "Changes must be merged before closing.",
    );
    await user.click(screen.getByTestId("transition-submit"));
    expect(await screen.findByTestId("collab-error")).toHaveTextContent("A gate is still pending.");
  });

  it("shows the not-found state for missing releases", async () => {
    collabHandler = (req) => {
      if (req.method === "GET" && req.url.pathname === "/api/collab/v1/releases") {
        return jsonResponse({ items: [], next_cursor: null });
      }
      return errorResponse("NOT_FOUND", 403);
    };
    renderPage(<ReleaseDetailPage id={IDS.REL} tenantId={IDS.T} paths={wsPaths()} />);
    expect(await screen.findByRole("heading", { name: "Release not found" })).toBeInTheDocument();
    expect(screen.queryByTestId("collab-error")).not.toBeInTheDocument();
  });
});

describe("tenant console entry", () => {
  it("routes tabs and creation through tenant-scoped paths", async () => {
    const user = userEvent.setup();
    collabHandler = () => jsonResponse({ items: [iteration()], next_cursor: null });
    const tenantPaths = tenantCollabPaths(IDS.T);
    const { pushes } = renderPage(<IterationsPage tenantId={IDS.T} paths={tenantPaths} />);
    await screen.findByText("Sprint 12");

    expect(screen.getByRole("link", { name: "Releases" })).toHaveAttribute(
      "href",
      `/tenants/${IDS.T}/collab/releases`,
    );
    await user.click(screen.getByTestId("new-iteration-button"));
    await waitFor(() => expect(pushes).toHaveLength(1));
    expect(pushes[0]).toBe(
      `/tenants/${IDS.T}/collab/iterations/new?scope_kind=workspace&tenant_id=${IDS.T}&workspace_id=${IDS.W}`,
    );
  });
});
