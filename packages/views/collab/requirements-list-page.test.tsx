import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import type { CollabScope } from "@multica/core/collab/types";
import { CollabRequirementsPage } from "./requirements-list-page";
import {
  TEST_IDS,
  TEST_SCOPE,
  TEST_TEMPLATE,
  findCalls,
  installCollabServer,
  makeRequirement,
} from "../test/collab-harness";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "tester" } }),
}));

function renderList(initialScope: CollabScope = TEST_SCOPE, initialView?: "all" | "pending") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabRequirementsPage initialScope={initialScope} initialView={initialView} />
    </QueryClientProvider>,
  );
}

const emptyPage = { items: [], next_cursor: null, trace_id: "t" };

let server: ReturnType<typeof installCollabServer>;

beforeEach(() => {
  vi.unstubAllGlobals();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("CollabRequirementsPage", () => {
  it("renders requirements with state badges and per-item write permissions", async () => {
    server = installCollabServer((request) => {
      if (request.method === "GET" && request.url.pathname === "/api/collab/v1/requirements") {
        return {
          body: {
            items: [
              makeRequirement({
                id: TEST_IDS.requirement,
                title: "Editable requirement",
                allowed_actions: ["update", "transition"],
              }),
              makeRequirement({
                id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
                title: "Read-only requirement",
                state: "done",
                allowed_actions: [],
              }),
            ],
            next_cursor: null,
            trace_id: "t1",
          },
        };
      }
      return undefined;
    });
    renderList();

    const firstRow = (await screen.findByText("Editable requirement")).closest("tr")!;
    expect(within(firstRow).getByRole("button", { name: "Transition" })).toBeVisible();
    expect(within(firstRow).getByRole("link", { name: "Editable requirement" })).toHaveAttribute(
      "href",
      `/collab/requirements/${TEST_IDS.requirement}`,
    );
    expect(within(firstRow).getByText("Clarifying")).toBeVisible();

    const secondRow = screen.getByText("Read-only requirement").closest("tr")!;
    expect(within(secondRow).getByText("Read only")).toBeVisible();
    expect(within(secondRow).queryByRole("button", { name: "Transition" })).toBeNull();
    expect(within(secondRow).getByText("Done")).toBeVisible();

    const call = findCalls(server.calls, "GET", "/api/collab/v1/requirements")[0]!;
    expect(call.url.searchParams.get("view")).toBe("all");
    expect(call.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(call.url.searchParams.get("tenant_id")).toBe(TEST_IDS.tenant);
    expect(call.url.searchParams.get("workspace_id")).toBe(TEST_IDS.workspace);
    expect(call.url.searchParams.get("limit")).toBe("50");
    expect(call.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
  });

  it("requests each view and the state/type filters, resetting paging", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      if (request.method === "GET" && request.url.pathname === "/api/collab/v1/requirements") {
        const view = request.url.searchParams.get("view");
        if (view === "pending") {
          return {
            body: {
              items: [makeRequirement({ title: "Pending item", state: "reviewing" })],
              next_cursor: null,
              trace_id: "t2",
            },
          };
        }
        return {
          body: {
            items: [makeRequirement({ title: "All item" })],
            next_cursor: "cursor-2",
            trace_id: "t2",
          },
        };
      }
      return undefined;
    });
    renderList();
    await screen.findByText("All item");

    await user.click(screen.getByRole("tab", { name: "Pending" }));
    expect(await screen.findByText("Pending item")).toBeVisible();
    const viewCall = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
    expect(viewCall.url.searchParams.get("view")).toBe("pending");
    expect(viewCall.url.searchParams.get("cursor")).toBeNull();

    await user.selectOptions(screen.getByLabelText("State"), "reviewing");
    await waitFor(() => {
      const last = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
      expect(last.url.searchParams.get("state")).toBe("reviewing");
    });

    await user.type(screen.getByLabelText("Type"), "feature");
    await waitFor(() => {
      const last = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
      expect(last.url.searchParams.get("type")).toBe("feature");
      expect(last.url.searchParams.get("view")).toBe("pending");
    });

    await user.click(screen.getByRole("button", { name: "Clear filters" }));
    await waitFor(() => {
      const last = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
      expect(last.url.searchParams.get("state")).toBeNull();
      expect(last.url.searchParams.get("type")).toBeNull();
    });

    await user.click(screen.getByRole("tab", { name: "Handover management" }));
    await waitFor(() => {
      const last = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
      expect(last.url.searchParams.get("view")).toBe("all");
      expect(last.url.searchParams.get("handover_pending")).toBe("true");
      expect(last.url.searchParams.get("cursor")).toBeNull();
    });
    await user.click(screen.getByRole("tab", { name: "All" }));
    await waitFor(() => {
      const last = findCalls(server.calls, "GET", "/api/collab/v1/requirements").at(-1)!;
      expect(last.url.searchParams.get("handover_pending")).toBeNull();
    });
  });

  it("loads per-item actions from the detail endpoint when list rows omit allowed_actions", async () => {
    const user = userEvent.setup();
    const rawItem = makeRequirement({ title: "List without actions" });
    delete (rawItem as Record<string, unknown>).allowed_actions;
    server = installCollabServer((request) => {
      if (
        request.method === "GET" &&
        request.url.pathname === "/api/collab/v1/requirements"
      ) {
        return {
          body: {
            items: [rawItem],
            next_cursor: null,
            trace_id: "t-detail-actions",
          },
        };
      }
      if (
        request.method === "GET" &&
        request.url.pathname === `/api/collab/v1/requirements/${TEST_IDS.requirement}`
      ) {
        return {
          body: {
            data: makeRequirement({
              title: "List without actions",
              allowed_actions: ["update", "transition"],
            }),
            allowed_actions: ["update", "transition"],
            trace_id: "t-detail",
          },
        };
      }
      if (
        request.method === "GET" &&
        request.url.pathname === `/api/collab/v1/templates/${TEST_IDS.template}`
      ) {
        return {
          body: { data: TEST_TEMPLATE, allowed_actions: [], trace_id: "t-tpl" },
        };
      }
      return undefined;
    });
    renderList();

    const row = (await screen.findByText("List without actions")).closest("tr")!;
    const button = within(row).getByRole("button", { name: "Transition" });
    await user.click(button);

    await waitFor(() => {
      expect(
        findCalls(
          server.calls,
          "GET",
          `/api/collab/v1/requirements/${TEST_IDS.requirement}`,
        ),
      ).toHaveLength(1);
    });
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByLabelText("Target state")).toBeVisible();
    const templateCalls = findCalls(
      server.calls,
      "GET",
      `/api/collab/v1/templates/${TEST_IDS.template}`,
    );
    expect(templateCalls).toHaveLength(1);
    expect(templateCalls[0]!.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
  });

  it("pages forward and back with cursor tokens", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      if (request.method === "GET" && request.url.pathname === "/api/collab/v1/requirements") {
        const cursor = request.url.searchParams.get("cursor");
        if (cursor === "cursor-2") {
          return {
            body: {
              items: [makeRequirement({ title: "Second page" })],
              next_cursor: null,
              trace_id: "t3",
            },
          };
        }
        return {
          body: {
            items: [makeRequirement({ title: "First page" })],
            next_cursor: "cursor-2",
            trace_id: "t3",
          },
        };
      }
      return undefined;
    });
    renderList();
    await screen.findByText("First page");
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Second page")).toBeVisible();
    expect(screen.getByRole("button", { name: "Next" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("First page")).toBeVisible();
    expect(screen.getByRole("button", { name: "Next" })).toBeEnabled();
  });

  it("distinguishes filter, view and all empty states", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      if (request.method === "GET" && request.url.pathname === "/api/collab/v1/requirements") {
        return { body: emptyPage };
      }
      return undefined;
    });
    renderList();
    expect(await screen.findByText("No requirements yet")).toBeVisible();
    const createLinks = screen.getAllByRole("button", { name: "New requirement" });
    expect(createLinks.some((link) => link.getAttribute("href") === "/collab/new")).toBe(true);

    await user.click(screen.getByRole("tab", { name: "Pending" }));
    expect(await screen.findByText("No requirements in this view")).toBeVisible();

    await user.selectOptions(screen.getByLabelText("State"), "reviewing");
    expect(await screen.findByText("No requirements match these filters")).toBeVisible();
    await user.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    expect(await screen.findByText("No requirements in this view")).toBeVisible();
  });

  it("shows a localized error with retry when the list request fails", async () => {
    let fail = true;
    server = installCollabServer((request) => {
      if (request.method === "GET" && request.url.pathname === "/api/collab/v1/requirements") {
        if (fail) {
          return {
            status: 403,
            body: {
              code: "DENIED",
              message: "denied",
              trace_id: "t4",
              retryable: false,
            },
          };
        }
        return {
          body: {
            items: [makeRequirement({ title: "Recovered" })],
            next_cursor: null,
            trace_id: "t4",
          },
        };
      }
      return undefined;
    });
    renderList();
    expect(await screen.findByText("You do not have access to this item.")).toBeVisible();

    fail = false;
    await userEvent.setup().click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Recovered")).toBeVisible();
  });

  it("blocks the query and explains an invalid scope", async () => {
    server = installCollabServer(() => ({ body: emptyPage }));
    renderList({ kind: "tenant", tenant_id: "" });
    expect(await screen.findByText("Incomplete scope")).toBeVisible();
    expect(
      findCalls(server.calls, "GET", "/api/collab/v1/requirements"),
    ).toHaveLength(0);
  });
});
