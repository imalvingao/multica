import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { modelApiKeys } from "@multica/core/model-api";
import { renderWithI18n } from "../../test/i18n";
import { ModelApiScopeProvider } from "./model-api-scope";
import type { ModelApiAccess } from "./model-api-access";
import { ModelApiTab } from "./model-api-tab";

const PROFILES = [
  {
    id: "fast",
    label: "Fast",
    model: "model-fast",
    steps: ["issue"],
    enabled: true,
    max_input_bytes: 12000,
    max_output_tokens: 2048,
    max_cost_per_call_micros: 3000,
  },
  {
    id: "smart",
    label: "Smart",
    model: "model-smart",
    steps: ["issue", "story"],
    enabled: true,
    max_input_bytes: 32000,
    max_output_tokens: 4096,
    max_cost_per_call_micros: 8000,
  },
  {
    id: "other",
    label: "Other",
    model: "model-other",
    steps: ["epic"],
    enabled: true,
    max_input_bytes: 16000,
    max_output_tokens: 2048,
    max_cost_per_call_micros: 4000,
  },
  {
    id: "legacy",
    label: "Legacy",
    model: "model-legacy",
    steps: ["issue"],
    enabled: false,
    max_input_bytes: 8000,
    max_output_tokens: 1024,
    max_cost_per_call_micros: 1000,
  },
];

const BASE_WORKSPACE_VIEW = {
  configured: true,
  rev: 7,
  generation: 4,
  enabled: true,
  base_url: "https://models.example.test",
  environment: "production",
  limits: {
    max_concurrency: 8,
    max_requests_per_minute: 120,
    max_cost_per_call_micros: 5000,
  },
  default_profiles: { issue: "fast", story: "smart", epic: "other" },
  profiles: PROFILES,
  available: true,
  reason: null,
  choice_rev: 9,
  choices: { issue: "fast" },
  invalid_steps: [] as string[],
};

const WORKSPACE_ADMIN: ModelApiAccess = {
  status: "resolved",
  userId: "u1",
  tenantId: "t1",
  workspaceId: "ws1",
  canViewTenant: false,
  canViewWorkspace: true,
  canViewAny: true,
};

interface RecordedRequest {
  pathname: string;
  method: string;
  headers: Record<string, string>;
  body: unknown;
}

type Handler = (
  pathname: string,
  init: RequestInit,
) => Response | Promise<Response>;

function installFetch(handler: Handler) {
  const requests: RecordedRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = (init?.headers ?? {}) as Record<string, string>;
    let body: unknown;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = init.body;
      }
    }
    requests.push({ pathname: url.pathname, method, headers, body });
    return handler(url.pathname, init ?? {});
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return { requests, fetchMock };
}

let qc: QueryClient;

function renderWorkspaceTab(access: ModelApiAccess = WORKSPACE_ADMIN) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ModelApiScopeProvider surface="workspace" tenantId={null} access={access}>
        <ModelApiTab />
      </ModelApiScopeProvider>
    </QueryClientProvider>,
  );
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function selectOption(name: string, value: string) {
  fireEvent.change(screen.getByRole("combobox", { name }), {
    target: { value },
  });
}

function optionLabels(name: string): string[] {
  return within(screen.getByRole("combobox", { name }))
    .getAllByRole("option")
    .map((option) => option.textContent ?? "");
}

beforeEach(() => {
  qc = new QueryClient();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("WorkspaceChoicesCard (DF: workspace selection and restore inheritance)", () => {
  it("lets an eligible workspace admin pick only enabled applicable profiles and sends only choices with If-Match/Idempotency-Key", async () => {
    const updated = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 10,
      choices: { issue: "fast", epic: "other" },
    };
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api" && (init.method ?? "GET") === "GET") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        return Response.json(updated);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    const epic = await screen.findByRole("combobox", { name: "Epic" });
    expect(screen.getByRole("combobox", { name: "Story" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Issue" })).toBeInTheDocument();
    // Only enabled profiles applicable to the step are offered.
    expect(optionLabels("Epic")).toEqual(["Inherit enterprise default", "Other (other)"]);
    expect(optionLabels("Story")).toEqual(["Inherit enterprise default", "Smart (smart)"]);
    expect(optionLabels("Issue")).toEqual([
      "Inherit enterprise default",
      "Fast (fast)",
      "Smart (smart)",
    ]);
    expect(optionLabels("Issue").join("|")).not.toContain("Legacy");
    expect(epic).toHaveValue("");

    selectOption("Epic", "other");
    const save = screen.getByRole("button", { name: "Save choices" });
    expect(save).toBeEnabled();
    fireEvent.click(save);

    await waitFor(() =>
      expect(
        requests.filter((request) => request.method === "PUT"),
      ).toHaveLength(1),
    );
    const put = requests.find((request) => request.method === "PUT")!;
    expect(put.pathname).toBe("/api/workspaces/ws1/model-api/choices");
    expect(put.headers["If-Match"]).toBe('"7-9"');
    expect(put.headers["Idempotency-Key"]).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );
    expect(put.body).toEqual({ choices: { issue: "fast", epic: "other" } });
    expect(Object.keys(put.body as Record<string, unknown>)).toEqual(["choices"]);

    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Epic" })).toHaveValue("other");
    expect(screen.getByRole("button", { name: "Save choices" })).toBeDisabled();
    expect(screen.getByTestId("model-api-choices")).toHaveFocus();
    // No second request beyond the initial GET and the single PUT.
    expect(requests.map((request) => request.method)).toEqual(["GET", "PUT"]);
  });

  it("restores inheritance by sending an empty choices object", async () => {
    const updated = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 10,
      choices: {},
    };
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (pathname === "/api/workspaces/ws1/model-api/choices" && init.method === "PUT") {
        return Response.json(updated);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    const issue = await screen.findByRole("combobox", { name: "Issue" });
    expect(issue).toHaveValue("fast");
    fireEvent.click(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    );

    await waitFor(() =>
      expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1),
    );
    const put = requests.find((request) => request.method === "PUT")!;
    expect(put.body).toEqual({ choices: {} });
    expect(Object.keys(put.body as Record<string, unknown>)).toEqual(["choices"]);
    expect(put.headers["If-Match"]).toBe('"7-9"');
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Issue" })).toHaveValue("");
    expect(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    ).toBeDisabled();
  });

  it("offers no workspace override entry and keeps enterprise fields read-only (MAP-11)", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    const card = await screen.findByTestId("model-api-choices");
    expect(within(card).queryByRole("textbox")).not.toBeInTheDocument();
    expect(within(card).queryByRole("switch")).not.toBeInTheDocument();
    expect(within(card).queryAllByRole("combobox")).toHaveLength(3);
    // Enterprise connection fields appear only as read-only values.
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(screen.queryByText("Secret")).not.toBeInTheDocument();
    expect(screen.queryByText("Egress permitted")).not.toBeInTheDocument();
    expect(
      within(card).queryByLabelText(/endpoint|base url|secret|model/i),
    ).not.toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.method).toBe("GET");
  });

  it("flags an invalid persisted choice, blocks saving, and never auto-replaces or auto-submits it (MAP-13)", async () => {
    const view = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 12,
      choices: { issue: "fast", story: "removed" },
      invalid_steps: ["story"],
    };
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(view);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    const story = await screen.findByRole("combobox", { name: "Story" });
    expect(story).toHaveValue("removed");
    expect(story).toHaveAttribute("aria-invalid", "true");
    expect(optionLabels("Story")).toEqual([
      "Inherit enterprise default",
      "removed (unavailable)",
      "Smart (smart)",
    ]);
    expect(screen.getByText("Some steps are invalid")).toBeInTheDocument();
    expect(
      screen.getByText(
        "The selected profile is no longer available. Choose another profile or restore enterprise defaults.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Re-select a profile for the invalid steps before saving, or restore enterprise defaults.",
      ),
    ).toBeInTheDocument();
    // The invalid choice is not silently replaced and no write is triggered.
    expect(story).toHaveValue("removed");
    expect(screen.getByRole("button", { name: "Save choices" })).toBeDisabled();
    expect(requests.map((request) => request.method)).toEqual(["GET"]);

    // Restoring inheritance stays available even with an invalid choice.
    expect(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    ).toBeEnabled();

    // Selecting a valid profile resolves the step locally without auto-saving.
    selectOption("Story", "smart");
    expect(story).toHaveValue("smart");
    expect(story).not.toHaveAttribute("aria-invalid");
    expect(screen.queryByText("Some steps are invalid")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save choices" })).toBeEnabled();
    expect(requests.map((request) => request.method)).toEqual(["GET"]);
  });

  it("allows restoring inheritance directly while an invalid choice persists", async () => {
    const view = {
      ...BASE_WORKSPACE_VIEW,
      choices: { issue: "fast", story: "removed" },
      invalid_steps: ["story"],
    };
    const restored = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 13,
      choices: {},
      invalid_steps: [],
    };
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(view);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        return Response.json(restored);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Story" });
    fireEvent.click(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    );
    await waitFor(() =>
      expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1),
    );
    const put = requests.find((request) => request.method === "PUT")!;
    expect(put.body).toEqual({ choices: {} });
    expect(put.headers["If-Match"]).toBe('"7-9"');
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    expect(
      screen.queryByText("Some steps are invalid"),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("");
  });

  it("announces the saved result after a keyboard re-selection from an invalid step (MAP-14)", async () => {
    const invalid = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 12,
      choices: { issue: "fast", story: "removed" },
      invalid_steps: ["story"],
    };
    const updated = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 13,
      choices: { issue: "fast", story: "smart" },
      invalid_steps: [],
    };
    let putCount = 0;
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(invalid);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        return Response.json(updated);
      }
      return new Response("unexpected", { status: 500 });
    });
    const user = userEvent.setup();
    renderWorkspaceTab();

    const story = await screen.findByRole("combobox", { name: "Story" });
    expect(story.tagName).toBe("SELECT");
    expect(story).toBeEnabled();
    expect(story).toHaveValue("removed");
    expect(story).toHaveAttribute("aria-invalid", "true");
    const liveRegion = screen.getByTestId("model-api-choices-status");
    expect(liveRegion).toHaveAttribute("role", "status");
    expect(liveRegion).toHaveAttribute("aria-live", "polite");
    expect(liveRegion).toHaveTextContent("");

    // Start on the invalid select, re-select a valid profile, Tab to Save, Enter.
    story.focus();
    expect(story).toHaveFocus();
    await user.selectOptions(story, "smart");
    expect(story).toHaveValue("smart");
    expect(story).not.toHaveAttribute("aria-invalid");
    const save = screen.getByRole("button", { name: "Save choices" });
    expect(save).toBeEnabled();
    await user.tab();
    expect(screen.getByRole("combobox", { name: "Issue" })).toHaveFocus();
    await user.tab();
    expect(save).toHaveFocus();
    await user.keyboard("{Enter}");

    await waitFor(() => expect(putCount).toBe(1));
    await waitFor(() =>
      expect(screen.getByTestId("model-api-choices-status")).toHaveTextContent(
        "Workspace choices saved.",
      ),
    );
    expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1);
    const put = requests.find((request) => request.method === "PUT")!;
    expect(put.body).toEqual({ choices: { issue: "fast", story: "smart" } });
    expect(put.headers["If-Match"]).toBe('"7-12"');
    expect(screen.getByTestId("model-api-choices")).toHaveFocus();
  });

  it("sends a single PUT when Save is clicked repeatedly while pending", async () => {
    const pending = deferred<Response>();
    const updated = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 10,
      choices: { issue: "smart" },
    };
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        return pending.promise;
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Issue" });
    selectOption("Issue", "smart");
    const save = screen.getByRole("button", { name: "Save choices" });
    fireEvent.click(save);
    fireEvent.click(save);
    fireEvent.click(save);

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Saving..." })).toBeDisabled(),
    );
    expect(screen.getByRole("combobox", { name: "Issue" })).toBeDisabled();
    expect(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    ).toBeDisabled();

    await act(async () => {
      pending.resolve(Response.json(updated));
    });
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Issue" })).toBeEnabled(),
    );
    expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1);
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
  });

  it("shows a conflict on 412, refreshes on demand without auto-overwriting, then resubmits with the new ETag", async () => {
    const refreshed = {
      ...BASE_WORKSPACE_VIEW,
      rev: 8,
      choice_rev: 12,
      choices: { issue: "smart" },
      invalid_steps: [],
    };
    const saved = {
      ...refreshed,
      choice_rev: 13,
      choices: { issue: "smart", story: "smart" },
    };
    let getCount = 0;
    let putCount = 0;
    const { requests: recorded } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        getCount += 1;
        return Response.json(getCount === 1 ? BASE_WORKSPACE_VIEW : refreshed);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        if (putCount === 1) {
          return Response.json(
            {
              code: "REV_CONFLICT",
              reason: null,
              request_id: "req-1",
              field: "If-Match",
            },
            { status: 412 },
          );
        }
        return Response.json(saved);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Issue" });
    selectOption("Story", "smart");
    fireEvent.click(screen.getByRole("button", { name: "Save choices" }));

    const conflict = await screen.findByTestId("model-api-choices-conflict");
    expect(conflict).toHaveAttribute("role", "alert");
    expect(within(conflict).getByText("Configuration changed")).toBeInTheDocument();
    // No automatic resubmit and no automatic overwrite.
    expect(putCount).toBe(1);
    expect(getCount).toBe(1);
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 25));
    });
    expect(putCount).toBe(1);

    fireEvent.click(within(conflict).getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(getCount).toBe(2));
    await waitFor(() =>
      expect(screen.queryByTestId("model-api-choices-conflict")).not.toBeInTheDocument(),
    );
    // Draft adopts the refreshed server values; the earlier unsaved edit is gone.
    expect(screen.getByRole("combobox", { name: "Issue" })).toHaveValue("smart");
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("");
    expect(putCount).toBe(1);

    selectOption("Story", "smart");
    fireEvent.click(screen.getByRole("button", { name: "Save choices" }));
    await waitFor(() => expect(putCount).toBe(2));
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    const puts = recorded.filter((request) => request.method === "PUT");
    // The refreshed ETag is sent and both attempts used distinct idempotency keys.
    expect(puts[1]!.headers["If-Match"]).toBe('"8-12"');
    expect(puts[1]!.headers["Idempotency-Key"]).not.toBe(
      puts[0]!.headers["Idempotency-Key"],
    );
    expect(puts[1]!.body).toEqual({ choices: { issue: "smart", story: "smart" } });
  });

  it("shows a visible error on save failure and retries with the same idempotency key", async () => {
    const updated = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 10,
      choices: { issue: "fast", story: "smart" },
    };
    let putCount = 0;
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        if (putCount === 1) {
          return Response.json({ code: "DEPENDENCY_UNAVAILABLE" }, { status: 503 });
        }
        return Response.json(updated);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Story" });
    selectOption("Story", "smart");
    fireEvent.click(screen.getByRole("button", { name: "Save choices" }));

    const alert = await screen.findByTestId("model-api-choices-error");
    expect(alert).toHaveAttribute("role", "alert");
    expect(
      within(alert).getByText("Could not save workspace choices. Try again."),
    ).toBeInTheDocument();
    const puts = () => requests.filter((request) => request.method === "PUT");
    expect(puts()).toHaveLength(1);

    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(puts()).toHaveLength(2));
    expect(puts()[1]!.headers["Idempotency-Key"]).toBe(
      puts()[0]!.headers["Idempotency-Key"],
    );
    expect(puts()[1]!.headers["If-Match"]).toBe('"7-9"');
    await waitFor(() =>
      expect(screen.queryByTestId("model-api-choices-error")).not.toBeInTheDocument(),
    );
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
  });

  it("retries a failed restore with the failed snapshot instead of an unsaved draft", async () => {
    const inherited = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 10,
      choices: {},
    };
    let putCount = 0;
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        if (putCount === 1) {
          return Response.json({ code: "DEPENDENCY_UNAVAILABLE" }, { status: 503 });
        }
        return Response.json(inherited);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Issue" });
    // An unsaved draft edit must never leak into the restore retry.
    selectOption("Story", "smart");
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("smart");
    fireEvent.click(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    );

    const alert = await screen.findByTestId("model-api-choices-error");
    const puts = () => requests.filter((request) => request.method === "PUT");
    expect(puts()).toHaveLength(1);
    expect(puts()[0]!.body).toEqual({ choices: {} });
    expect(puts()[0]!.headers["If-Match"]).toBe('"7-9"');

    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(puts()).toHaveLength(2));
    expect(putCount).toBe(2);
    expect(puts()[1]!.body).toEqual({ choices: {} });
    expect(Object.keys(puts()[1]!.body as Record<string, unknown>)).toEqual(["choices"]);
    expect(puts()[1]!.headers["If-Match"]).toBe(puts()[0]!.headers["If-Match"]);
    expect(puts()[1]!.headers["Idempotency-Key"]).toBe(
      puts()[0]!.headers["Idempotency-Key"],
    );

    await waitFor(() =>
      expect(screen.queryByTestId("model-api-choices-error")).not.toBeInTheDocument(),
    );
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Issue" })).toHaveValue("");
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("");
    expect(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    ).toBeDisabled();
  });

  it("retries a failed restore while an invalid step persists and clears it on success", async () => {
    const invalid = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 12,
      choices: { issue: "fast", story: "removed" },
      invalid_steps: ["story"],
    };
    const inherited = {
      ...BASE_WORKSPACE_VIEW,
      choice_rev: 13,
      choices: {},
      invalid_steps: [],
    };
    let putCount = 0;
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(invalid);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        if (putCount === 1) {
          return Response.json({ code: "DEPENDENCY_UNAVAILABLE" }, { status: 503 });
        }
        return Response.json(inherited);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    const story = await screen.findByRole("combobox", { name: "Story" });
    expect(story).toHaveValue("removed");
    fireEvent.click(
      screen.getByRole("button", { name: "Restore enterprise defaults" }),
    );

    const alert = await screen.findByTestId("model-api-choices-error");
    const retry = within(alert).getByRole("button", { name: "Retry" });
    // Unresolved invalid steps must not block clearing via Retry.
    expect(retry).toBeEnabled();
    const puts = () => requests.filter((request) => request.method === "PUT");
    expect(puts()).toHaveLength(1);
    expect(puts()[0]!.body).toEqual({ choices: {} });

    fireEvent.click(retry);
    await waitFor(() => expect(puts()).toHaveLength(2));
    expect(putCount).toBe(2);
    expect(puts()[1]!.body).toEqual({ choices: {} });
    expect(puts()[1]!.headers["If-Match"]).toBe(puts()[0]!.headers["If-Match"]);
    expect(puts()[1]!.headers["If-Match"]).toBe('"7-12"');
    expect(puts()[1]!.headers["Idempotency-Key"]).toBe(
      puts()[0]!.headers["Idempotency-Key"],
    );

    await waitFor(() =>
      expect(screen.queryByTestId("model-api-choices-error")).not.toBeInTheDocument(),
    );
    expect(await screen.findByText("Workspace choices saved.")).toBeInTheDocument();
    expect(screen.queryByText("Some steps are invalid")).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("");
  });

  it("prompts for refresh instead of replaying a failed request after the revision changes", async () => {
    const refreshed = {
      ...BASE_WORKSPACE_VIEW,
      rev: 8,
      choice_rev: 12,
      choices: { issue: "smart" },
      invalid_steps: [],
    };
    let getCount = 0;
    let putCount = 0;
    installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        getCount += 1;
        return Response.json(getCount === 1 ? BASE_WORKSPACE_VIEW : refreshed);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        putCount += 1;
        return Response.json({ code: "DEPENDENCY_UNAVAILABLE" }, { status: 503 });
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Issue" });
    selectOption("Story", "smart");
    fireEvent.click(screen.getByRole("button", { name: "Save choices" }));
    await screen.findByTestId("model-api-choices-error");
    expect(putCount).toBe(1);

    // A newer server revision arrives before Retry is clicked.
    await act(async () => {
      await qc.invalidateQueries({
        queryKey: modelApiKeys.workspace("u1", "t1", "ws1"),
      });
    });
    const conflict = await screen.findByTestId("model-api-choices-conflict");
    expect(conflict).toHaveAttribute("role", "alert");
    expect(screen.queryByTestId("model-api-choices-error")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    // Refreshed server values replace the draft; the old request is not replayed.
    expect(screen.getByRole("combobox", { name: "Issue" })).toHaveValue("smart");
    expect(screen.getByRole("combobox", { name: "Story" })).toHaveValue("");
    expect(putCount).toBe(1);

    fireEvent.click(within(conflict).getByRole("button", { name: "Refresh" }));
    await waitFor(() =>
      expect(screen.queryByTestId("model-api-choices-conflict")).not.toBeInTheDocument(),
    );
    expect(putCount).toBe(1);
    expect(getCount).toBeGreaterThanOrEqual(2);
  });

  it("hides and clears the projection when saving is rejected as forbidden", async () => {
    const { requests } = installFetch((pathname, init) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(BASE_WORKSPACE_VIEW);
      }
      if (
        pathname === "/api/workspaces/ws1/model-api/choices" &&
        init.method === "PUT"
      ) {
        return Response.json(
          { code: "FORBIDDEN", reason: null, request_id: "r1" },
          { status: 403 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab();

    await screen.findByRole("combobox", { name: "Story" });
    selectOption("Story", "smart");
    fireEvent.click(screen.getByRole("button", { name: "Save choices" }));

    expect(
      await screen.findByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("model-api-choices")).not.toBeInTheDocument();
    expect(screen.queryByText("Fast")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(qc.getQueryData(modelApiKeys.workspace("u1", "t1", "ws1"))).toBeUndefined(),
    );
    // Denial does not loop: only the initial GET and the rejected PUT were sent.
    expect(requests.map((request) => request.method)).toEqual(["GET", "PUT"]);
  });

  it("does not render workspace choice controls for a tenant-only administrator", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json({
          ...BASE_WORKSPACE_VIEW,
          egress_permit: true,
          secret_configured: true,
        });
      }
      return new Response("unexpected", { status: 500 });
    });
    renderWorkspaceTab({
      ...WORKSPACE_ADMIN,
      canViewTenant: true,
      canViewWorkspace: false,
      canViewAny: true,
    });

    expect(await screen.findByText("Enterprise configuration")).toBeInTheDocument();
    expect(screen.queryByTestId("model-api-choices")).not.toBeInTheDocument();
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(requests.map((request) => request.pathname)).toEqual([
      "/api/tenants/t1/model-api",
    ]);
  });
});
