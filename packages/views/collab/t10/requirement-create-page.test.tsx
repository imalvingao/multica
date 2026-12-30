import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { CollabRequirementCreatePage } from "./requirement-create-page";
import {
  TEST_IDS,
  TEST_SCOPE,
  TEST_TEMPLATE,
  findCalls,
  installCollabServer,
  makeRequirement,
} from "../../test/collab-harness";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "tester" } }),
}));

const MEMBERS = [
  {
    id: "m-owner",
    workspace_id: TEST_IDS.workspace,
    user_id: TEST_IDS.owner,
    role: "member",
    name: "Owner One",
    email: "owner@example.com",
    avatar_url: null,
    created_at: "2026-01-01T00:00:00Z",
  },
  {
    id: "m-reviewer",
    workspace_id: TEST_IDS.workspace,
    user_id: TEST_IDS.reviewer,
    role: "member",
    name: "Reviewer Two",
    email: "reviewer@example.com",
    avatar_url: null,
    created_at: "2026-01-01T00:00:00Z",
  },
];

function renderCreate(onCreated?: (envelope: unknown) => void) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CollabRequirementCreatePage initialScope={TEST_SCOPE} onCreated={onCreated} />
    </QueryClientProvider>,
  );
}

let server: ReturnType<typeof installCollabServer>;

function templateRoutes(request: { method: string; url: URL }) {
  if (request.method === "GET" && request.url.pathname === "/api/tenants") {
    return {
      body: {
        items: [
          {
            id: TEST_IDS.tenant,
            name: "Acme",
            status: "active",
            role: "admin",
            workspace_ids: [TEST_IDS.workspace],
            pending: false,
          },
        ],
      },
    };
  }
  if (
    request.method === "GET" &&
    request.url.pathname === `/api/workspaces/${TEST_IDS.workspace}/members`
  ) {
    return { body: MEMBERS };
  }
  if (request.method === "GET" && request.url.pathname === "/api/workspaces") {
    return {
      body: [
        {
          id: TEST_IDS.workspace,
          name: "Alpha",
          slug: "alpha",
          tenant_id: TEST_IDS.tenant,
          created_at: "2026-01-01T00:00:00Z",
          pinned_at: null,
        },
      ],
    };
  }
  if (
    request.method === "GET" &&
    request.url.pathname === "/api/collab/v1/templates"
  ) {
    return {
      body: {
        items: [
          {
            id: TEST_IDS.template,
            name: "Feature request",
            type: "feature",
            rev: 1,
            state: "active",
            fields: [],
            states: [],
            edges: [],
            roles: [],
          },
        ],
        next_cursor: null,
        trace_id: "t",
      },
    };
  }
  if (
    request.method === "GET" &&
    request.url.pathname === `/api/collab/v1/templates/${TEST_IDS.template}`
  ) {
    return {
      body: { data: TEST_TEMPLATE, allowed_actions: [], trace_id: "t" },
    };
  }
  return undefined;
}

async function pickTemplate(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("combobox", { name: "Template" }));
  const listbox = await screen.findByRole("listbox", { name: "Template" });
  await user.click(await within(listbox).findByRole("option", { name: /Feature request/ }));
  return screen.findByLabelText(/Background/);
}

async function pickUser(
  user: ReturnType<typeof userEvent.setup>,
  pickerName: string,
  optionName: string,
) {
  await user.click(screen.getByRole("combobox", { name: pickerName }));
  const listbox = await screen.findByRole("listbox", { name: pickerName });
  await user.click(await within(listbox).findByRole("option", { name: new RegExp(optionName) }));
}

async function pickLevel(user: ReturnType<typeof userEvent.setup>, value: string) {
  await user.click(screen.getByRole("combobox", { name: "Level" }));
  const listbox = await screen.findByRole("listbox", { name: "Level" });
  await user.click(await within(listbox).findByRole("option", { name: value }));
}

async function fillRequiredBasics(user: ReturnType<typeof userEvent.setup>) {
  await pickTemplate(user);
  await user.type(screen.getByLabelText(/Title/), "New capability");
  await user.type(screen.getByLabelText(/Background/), "Context");
  await pickUser(user, "Owner", "Owner One");
}

beforeEach(() => {
  vi.unstubAllGlobals();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("CollabRequirementCreatePage", () => {
  it("shows the template fields once selected and prompts every missing required field", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => templateRoutes(request));
    renderCreate();

    expect(await screen.findByText("Choose a template first")).toBeVisible();
    await pickTemplate(user);

    expect(await screen.findByLabelText(/Background/)).toBeVisible();
    expect(screen.getByRole("combobox", { name: "Owner ID" })).toBeVisible();
    expect(screen.getByLabelText(/Type/)).toHaveValue("feature");

    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    const alerts = await screen.findAllByRole("alert");
    const messages = alerts.map((node) => node.textContent);
    expect(messages).toContain("This field is required.");
    expect(messages.length).toBeGreaterThanOrEqual(3);
    expect(screen.getByLabelText(/Title/)).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByLabelText(/Background/)).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("combobox", { name: "Owner" })).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(screen.getByRole("combobox", { name: "Owner ID" })).not.toHaveAttribute("aria-invalid");
    expect(screen.getByRole("combobox", { name: "Priority" })).not.toHaveAttribute("aria-invalid");
    expect(findCalls(server.calls, "POST", "/api/collab/v1/requirements")).toHaveLength(0);
  });

  it("validates field formats and required roles before submitting", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => templateRoutes(request));
    renderCreate();

    await pickTemplate(user);
    await user.type(await screen.findByLabelText(/Title/), "New capability");
    await user.type(screen.getByLabelText(/Background/), "Context");
    await user.type(screen.getByLabelText(/Budget/), "many");
    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    expect(await screen.findByText("Enter a number.")).toBeVisible();
    expect(screen.getByText("This field is required.")).toBeVisible();
    expect(findCalls(server.calls, "POST", "/api/collab/v1/requirements")).toHaveLength(0);
  });

  it("creates a valid requirement and shows the template start state", async () => {
    const user = userEvent.setup();
    const onCreated = vi.fn();
    server = installCollabServer((request) => {
      const template = templateRoutes(request);
      if (template) return template;
      if (
        request.method === "POST" &&
        request.url.pathname === "/api/collab/v1/requirements"
      ) {
        return {
          body: {
            data: makeRequirement({
              id: "created-1",
              title: "New capability",
              state: "draft",
              rev: 1,
              template_id: TEST_IDS.template,
              values: {
                background: "Context",
                level: "p0",
                budget: 5,
              },
              roles: [{ role: "owner", users: [TEST_IDS.owner] }],
              allowed_actions: ["update", "transition"],
            }),
            allowed_actions: ["update", "transition"],
            trace_id: "t",
          },
        };
      }
      return undefined;
    });
    renderCreate(onCreated);

    await pickTemplate(user);
    await user.type(await screen.findByLabelText(/Title/), "  New capability  ");
    await pickUser(user, "Owner ID", "Owner One");
    await user.type(screen.getByRole("combobox", { name: "Priority" }), "high");
    await user.type(screen.getByLabelText(/Background/), "Context");
    await pickLevel(user, "P0");
    await user.type(screen.getByLabelText(/Budget/), "5");
    await pickUser(user, "Owner", "Owner One");
    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    expect(await screen.findByText("Requirement created")).toBeVisible();
    expect(screen.getByText("Current state")).toBeVisible();
    expect(screen.getAllByText("Draft").length).toBeGreaterThan(0);
    expect(
      screen.getByRole("button", { name: "View details" }).getAttribute("href"),
    ).toBe("/collab/requirements/created-1");
    expect(onCreated).toHaveBeenCalledTimes(1);

    const post = findCalls(server.calls, "POST", "/api/collab/v1/requirements")[0]!;
    expect(post.headers["Idempotency-Key"]).toBeTruthy();
    expect(post.headers["X-Tenant-ID"]).toBe(TEST_IDS.tenant);
    expect(post.body).toEqual({
      scope: TEST_SCOPE,
      type: "feature",
      title: "New capability",
      owner: TEST_IDS.owner,
      priority: "high",
      values: { background: "Context", level: "p0", budget: 5 },
      roles: [{ role: "owner", users: [TEST_IDS.owner] }],
    });
  });

  it("reports a duplicate title on the title field and keeps the form", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      const template = templateRoutes(request);
      if (template) return template;
      if (
        request.method === "POST" &&
        request.url.pathname === "/api/collab/v1/requirements"
      ) {
        return {
          status: 422,
          body: {
            code: "INVALID_FIELD",
            field: "title",
            message: "Title already exists in this scope",
            trace_id: "t",
            retryable: false,
          },
        };
      }
      return undefined;
    });
    renderCreate();

    await pickTemplate(user);
    await user.type(await screen.findByLabelText(/Title/), "Duplicate title");
    await user.type(screen.getByLabelText(/Background/), "Context");
    await pickUser(user, "Owner", "Owner One");
    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    expect(
      await screen.findByText(
        "A requirement with this title already exists in this scope.",
      ),
    ).toBeVisible();
    expect(screen.getByLabelText(/Title/)).toHaveValue("Duplicate title");
    expect(screen.getByLabelText(/Title/)).toHaveAttribute("aria-invalid", "true");
    expect(screen.queryByText("Requirement created")).toBeNull();
  });

  it("maps server INVALID_FIELD template field errors onto the matching input", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      const template = templateRoutes(request);
      if (template) return template;
      if (
        request.method === "POST" &&
        request.url.pathname === "/api/collab/v1/requirements"
      ) {
        return {
          status: 422,
          body: {
            code: "INVALID_FIELD",
            field: "values.background",
            message: "Background is too short",
            trace_id: "t",
            retryable: false,
          },
        };
      }
      return undefined;
    });
    renderCreate();

    await fillRequiredBasics(user);
    await user.type(screen.getByLabelText(/Background/), "x");
    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    const background = screen.getByLabelText(/Background/);
    await waitFor(() => expect(background).toHaveAttribute("aria-invalid", "true"));
    expect(background).toHaveValue("Contextx");
  });

  it("locks the submit button while creation is in flight", async () => {
    const user = userEvent.setup();
    let resolveCreate!: () => void;
    server = installCollabServer((request) => {
      const template = templateRoutes(request);
      if (template) return template;
      if (request.method === "POST" && request.url.pathname === "/api/collab/v1/requirements") {
        return undefined;
      }
      return undefined;
    });
    // Replace the handler with one that blocks on POST via a deferred fetch.
    const baseFetch = server.fetchMock.getMockImplementation()!;
    server.fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.method === "POST") {
        await new Promise<void>((resolve) => {
          resolveCreate = resolve;
        });
        return {
          ok: true,
          status: 200,
          statusText: "OK",
          headers: { get: () => null },
          json: async () => ({
            data: makeRequirement({
              id: "created-2",
              state: "draft",
              rev: 1,
              template_id: TEST_IDS.template,
            }),
            allowed_actions: ["update"],
            trace_id: "t",
          }),
          clone: () => undefined,
          blob: async () => new Blob(),
        } as unknown as Response;
      }
      return baseFetch(input, init);
    });
    renderCreate();

    await fillRequiredBasics(user);
    await user.type(screen.getByLabelText(/Title/), " Slow create");
    await user.click(screen.getByRole("button", { name: "Create requirement" }));

    const submitting = await screen.findByRole("button", { name: "Creating..." });
    expect(submitting).toBeDisabled();
    expect(screen.getByLabelText(/Title/)).toBeDisabled();
    resolveCreate();
    expect(await screen.findByText("Requirement created")).toBeVisible();
  });

  it("asks before leaving a dirty form", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => templateRoutes(request));
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(false);
    renderCreate();

    await pickTemplate(user);
    await user.type(await screen.findByLabelText(/Title/), "Dirty");
    const backLink = screen.getByRole("link", { name: "Back to requirements" });
    await user.click(backLink);
    expect(confirmSpy).toHaveBeenCalled();
    confirmSpy.mockRestore();
  });
});
