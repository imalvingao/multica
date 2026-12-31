import * as React from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { TEST_IDS, installCollabServer } from "../../test/collab-harness";
import { EntityPicker, type EntityPickerValue } from "./EntityPicker";
import { EntityRefLabel } from "./EntityRef";
import { OpenCombobox } from "./OpenCombobox";
import { pickerSourceFingerprint } from "./fingerprint";
import { ScopePicker, type ScopePickerValue } from "./ScopePicker";
import {
  TypedField,
  coerceTypedFieldValue,
  normalizeFieldType,
} from "./TypedField";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "tester" } }),
}));

function renderWithQuery(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const pickerScope = {
  kind: "workspace" as const,
  tenantId: TEST_IDS.tenant,
  workspaceId: TEST_IDS.workspace,
};

function requirementPage(ids: string[], next: string | null = null, q = "") {
  return {
    items: ids.map((id, index) => ({
      id,
      title: q ? `${q} ${index}` : `Requirement ${index + 1}`,
      type: "feature",
      state: "draft",
    })),
    next_cursor: next,
    trace_id: "t",
  };
}

let server: ReturnType<typeof installCollabServer>;

beforeEach(() => {
  vi.unstubAllGlobals();
});

afterEach(() => {
  vi.unstubAllGlobals();
});


describe("EntityRefLabel", () => {
  it("resolves saved ids to labels and keeps missing values visible as unavailable", async () => {
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        const q = request.url.searchParams.get("q") ?? "";
        return {
          body: requirementPage(q === "req-1" ? ["req-1"] : [], null, q),
        };
      }
      return undefined;
    });
    renderWithQuery(
      <>
        <EntityRefLabel kind="requirement" id="req-1" scope={pickerScope} />
        <EntityRefLabel kind="requirement" id="req-missing" scope={pickerScope} />
      </>,
    );
    expect(await screen.findByText("req-1 0")).toBeInTheDocument();
    expect(await screen.findByText(/Unavailable · req-miss/)).toBeInTheDocument();
  });
});

describe("EntityPicker", () => {
  it("opens the first 20 rows and loads the next page from the server cursor", async () => {
    const user = userEvent.setup();
    const first = Array.from({ length: 20 }, (_, index) => `req-${index + 1}`);
    const second = ["req-21", "req-22"];
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        const cursor = request.url.searchParams.get("cursor");
        return { body: cursor === "page-2" ? requirementPage(second) : requirementPage(first, "page-2") };
      }
      return undefined;
    });
    renderWithQuery(
      <EntityPicker
        id="req-picker"
        kind="requirement"
        scope={pickerScope}
        value={null}
        onChange={() => {}}
      />,
    );

    await user.click(screen.getByRole("combobox"));
    const listbox = await screen.findByRole("listbox");
    await waitFor(() => expect(within(listbox).getAllByRole("option")).toHaveLength(20));
    expect(within(listbox).queryByRole("option", { name: /Requirement 21/ })).toBeNull();

    const listCall = server.calls.find((call) => call.url.pathname === "/api/collab/v1/requirements");
    expect(listCall?.url.searchParams.get("limit")).toBe("20");
    expect(listCall?.url.searchParams.get("scope_kind")).toBe("workspace");
    expect(listCall?.url.searchParams.get("tenant_id")).toBe(TEST_IDS.tenant);
    expect(listCall?.url.searchParams.get("workspace_id")).toBe(TEST_IDS.workspace);
    expect(listCall?.headers["X-Workspace-ID"]).toBe(TEST_IDS.workspace);

    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() =>
      expect(within(listbox).getAllByRole("option")).toHaveLength(22),
    );
    const page2 = server.calls.filter((call) => call.url.searchParams.get("cursor") === "page-2");
    expect(page2).toHaveLength(1);
  });

  it("debounces typed queries, supports keyboard selection and closes with Escape", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        const q = request.url.searchParams.get("q") ?? "";
        return {
          body: requirementPage(q ? ["req-hit"] : ["req-a"], null, q),
        };
      }
      return undefined;
    });
    renderWithQuery(
      <EntityPicker id="req-picker" kind="requirement" scope={pickerScope} value={null} onChange={onChange} />,
    );
    const trigger = screen.getByRole("combobox");
    await user.click(trigger);
    await screen.findByRole("option", { name: /Requirement 1/ });

    const search = screen.getByRole("searchbox");
    await user.type(search, "che");
    await waitFor(() => {
      const qCalls = server.calls.filter((call) => call.url.searchParams.get("q") === "che");
      expect(qCalls).toHaveLength(1);
    });
    const qCalls = server.calls.filter((call) => (call.url.searchParams.get("q") ?? "") !== "");
    expect(qCalls).toHaveLength(1);

    await screen.findByRole("option", { name: /che 0/ });
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "requirement", id: "req-hit" }),
    );
    await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
    expect(trigger).toHaveFocus();
  });

  it("waits for IME composition to finish before searching", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        const q = request.url.searchParams.get("q") ?? "";
        return { body: requirementPage(q ? ["req-ime"] : ["req-a"], null, q) };
      }
      return undefined;
    });
    renderWithQuery(
      <EntityPicker id="req-picker" kind="requirement" scope={pickerScope} value={null} onChange={() => {}} />,
    );
    await user.click(screen.getByRole("combobox"));
    await screen.findByRole("option", { name: /Requirement 1/ });
    const search = screen.getByRole("searchbox");
    fireEvent.compositionStart(search);
    fireEvent.change(search, { target: { value: "需求" } });
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(server.calls.some((call) => call.url.searchParams.get("q") === "需求")).toBe(false);
    fireEvent.compositionEnd(search, { target: { value: "需求" } });
    await waitFor(() =>
      expect(server.calls.some((call) => call.url.searchParams.get("q") === "需求")).toBe(true),
    );
  });

  it("searches a pasted UUID immediately without auto-submitting a value", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        const q = request.url.searchParams.get("q") ?? "";
        return { body: requirementPage(q ? [TEST_IDS.requirement] : ["req-a"], null, q) };
      }
      return undefined;
    });
    renderWithQuery(
      <EntityPicker id="req-picker" kind="requirement" scope={pickerScope} value={null} onChange={onChange} />,
    );
    await user.click(screen.getByRole("combobox"));
    await screen.findByRole("option", { name: /Requirement 1/ });
    const search = screen.getByRole("searchbox");
    const pasted = `  ${TEST_IDS.requirement.toUpperCase().split("").join(" ")}  `;
    fireEvent.change(search, { target: { value: pasted } });
    await waitFor(() =>
      expect(server.calls.some((call) => call.url.searchParams.get("q") === TEST_IDS.requirement)).toBe(true),
    );
    expect(await screen.findByRole("option", { name: new RegExp(TEST_IDS.requirement) })).toBeVisible();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("selects multiple values in order, dedupes and removes the last tag with Backspace", async () => {
    const user = userEvent.setup();
    function Harness() {
      const [value, setValue] = React.useState<EntityPickerValue[]>([]);
      return (
        <EntityPicker
          id="multi-picker"
          kind="requirement"
          multiple
          scope={pickerScope}
          value={value}
          onChange={(next) => setValue(Array.isArray(next) ? next : [])}
        />
      );
    }
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        return { body: requirementPage(["req-1", "req-2", "req-3"]) };
      }
      return undefined;
    });
    renderWithQuery(<Harness />);
    await user.click(screen.getByRole("combobox"));
    const listbox = await screen.findByRole("listbox");
    await waitFor(() => expect(within(listbox).getAllByRole("option")).toHaveLength(3));
    await user.click(within(listbox).getByRole("option", { name: /Requirement 1/ }));
    await user.click(within(listbox).getByRole("option", { name: /Requirement 2/ }));
    expect(screen.getByRole("combobox")).toHaveTextContent("Requirement 1");
    expect(screen.getByRole("combobox")).toHaveTextContent("Requirement 2");
    // Clicking an already-selected option removes it; re-adding appends it last.
    await user.click(within(listbox).getByRole("option", { name: /Requirement 1/ }));
    expect(screen.queryByRole("button", { name: "Remove Requirement 1" })).toBeNull();
    expect(screen.getByRole("button", { name: "Remove Requirement 2" })).toBeVisible();
    await user.click(within(listbox).getByRole("option", { name: /Requirement 1/ }));
    expect(screen.getAllByRole("button", { name: /^Remove Requirement/ })).toHaveLength(2);

    const search = screen.getByRole("searchbox");
    await user.click(search);
    await user.keyboard("{Backspace}");
    expect(screen.queryByRole("button", { name: "Remove Requirement 1" })).toBeNull();
    expect(screen.getByRole("button", { name: "Remove Requirement 2" })).toBeVisible();
  });

  it("keeps a saved value that cannot be resolved as unavailable instead of dropping it", async () => {
    const onChange = vi.fn();
    const resolve = vi.fn().mockResolvedValue(null);
    renderWithQuery(
      <EntityPicker
        id="missing-picker"
        kind="requirement"
        scope={pickerScope}
        value={{ kind: "requirement", id: TEST_IDS.requirement }}
        onChange={onChange}
        resolve={resolve}
      />,
    );
    await waitFor(() => expect(resolve).toHaveBeenCalled());
    expect(await screen.findByText("Unavailable")).toBeVisible();
    expect(screen.getByRole("combobox")).toHaveTextContent(TEST_IDS.requirement.slice(0, 8));
    expect(onChange).not.toHaveBeenCalled();

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(onChange).toHaveBeenCalledWith(null);
  });

  it("shows permission errors without retry and recovers from transient failures", async () => {
    const user = userEvent.setup();
    let failTransient = true;
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        if (request.url.searchParams.get("scope_kind") === "tenant") {
          return { status: 403, body: { code: "DENIED", message: "no", retryable: false } };
        }
        if (failTransient) return { status: 503, body: { message: "down" } };
        return { body: requirementPage(["req-ok"]) };
      }
      return undefined;
    });
    const denied = renderWithQuery(
      <EntityPicker id="denied" kind="requirement" scope={{ kind: "tenant", tenantId: TEST_IDS.tenant }} value={null} onChange={() => {}} />,
    );
    await user.click(denied.getByRole("combobox"));
    expect(await denied.findByText("You don't have permission to view these options.")).toBeVisible();
    expect(denied.queryByRole("button", { name: "Retry" })).toBeNull();
    denied.unmount();

    renderWithQuery(
      <EntityPicker id="retry" kind="requirement" scope={pickerScope} value={null} onChange={() => {}} />,
    );
    await user.click(screen.getByRole("combobox"));
    expect(await screen.findByText("The server could not answer. Try again.")).toBeVisible();
    failTransient = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("option", { name: /Requirement 1/ })).toBeVisible();
  });

  it("explains the active scope when no options exist", async () => {
    const user = userEvent.setup();
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/collab/v1/requirements") {
        return { body: { items: [], next_cursor: null, trace_id: "t" } };
      }
      return undefined;
    });
    renderWithQuery(
      <EntityPicker id="empty" kind="requirement" scope={pickerScope} value={null} onChange={() => {}} />,
    );
    await user.click(screen.getByRole("combobox"));
    expect(await screen.findByText("No options available in this scope.")).toBeVisible();
  });
});

describe("pickerSourceFingerprint", () => {
  it("changes when a same-size local source swaps entries and is stable for reordered keys", () => {
    const membersA = [
      { id: "u1", label: "Ada" },
      { id: "u2", label: "Bob" },
    ];
    const membersB = [
      { id: "u1", label: "Ada" },
      { id: "u3", label: "Cy" },
    ];
    expect(pickerSourceFingerprint("members", membersA)).toBe(
      pickerSourceFingerprint("members", [
        { label: "Ada", id: "u1" },
        { label: "Bob", id: "u2" },
      ]),
    );
    expect(pickerSourceFingerprint("members", membersA)).not.toBe(
      pickerSourceFingerprint("members", membersB),
    );
    expect(pickerSourceFingerprint("members", membersA)).not.toBe(
      pickerSourceFingerprint("baselines", membersA),
    );
  });
});

describe("EntityPicker resolution scheduling and source changes", () => {
  type Deferred<T> = {
    promise: Promise<T>;
    resolve: (value: T) => void;
    reject: (error: unknown) => void;
  };
  function deferred<T>(): Deferred<T> {
    let resolve!: (value: T) => void;
    let reject!: (error: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }

  it("resolves each missing id once and caps shared resolution concurrency at four", async () => {
    const ids = Array.from({ length: 10 }, (_, index) => `req-${index}`);
    const values: EntityPickerValue[] = [
      ...ids.map((id) => ({ kind: "requirement" as const, id })),
      { kind: "requirement", id: "req-0" },
    ];
    let active = 0;
    let peak = 0;
    const calls: string[] = [];
    const pending: Array<{ id: string; settled: boolean; deferred: Deferred<unknown> }> = [];
    const resolve = (id: string) => {
      active += 1;
      peak = Math.max(peak, active);
      calls.push(id);
      const item = { id, settled: false, deferred: deferred<unknown>() };
      pending.push(item);
      item.deferred.promise.then(
        () => {
          active -= 1;
        },
        () => {
          active -= 1;
        },
      );
      return item.deferred.promise as Promise<never>;
    };
    renderWithQuery(
      <EntityPicker
        id="many"
        kind="requirement"
        multiple
        scope={pickerScope}
        value={values}
        onChange={() => {}}
        resolve={resolve}
      />,
    );
    const release = (limit: number) => {
      for (const item of pending.filter((entry) => !entry.settled).slice(0, limit)) {
        item.settled = true;
        item.deferred.resolve({
          kind: "requirement",
          id: item.id,
          label: `Resolved ${item.id}`,
        });
      }
    };
    await waitFor(() => expect(calls.length).toBe(4));
    expect(peak).toBeLessThanOrEqual(4);
    release(4);
    await waitFor(() => expect(calls.length).toBe(8));
    release(4);
    await waitFor(() => expect(calls.length).toBe(10));
    release(2);
    await waitFor(
      () => expect(screen.getByRole("combobox")).toHaveTextContent("Resolved req-9"),
      { timeout: 2000 },
    );
    expect(calls).toHaveLength(10);
    expect(new Set(calls).size).toBe(10);
    expect(calls.filter((id) => id === "req-0")).toHaveLength(1);
    expect(peak).toBe(4);
  });

  it("aborts and discards in-flight resolutions when the visible scope changes", async () => {
    const user = userEvent.setup();
    const ids = Array.from({ length: 10 }, (_, index) => `req-${index}`);
    const values = ids.map((id) => ({ kind: "requirement" as const, id }));
    const scopeB = { ...pickerScope, workspaceId: "33333333-3333-4333-8333-333333333333" };
    const oldCalls: Array<{ id: string; signal?: AbortSignal; deferred: Deferred<unknown> }> = [];
    const newCalls: Array<{ id: string; signal?: AbortSignal }> = [];
    function Harness() {
      const [scope, setScope] = React.useState(pickerScope);
      return (
        <div>
          <button type="button" onClick={() => setScope(scopeB)}>
            switch scope
          </button>
          <EntityPicker
            id="scope-switch"
            kind="requirement"
            multiple
            scope={scope}
            value={values}
            onChange={() => {}}
            resolve={(id, input) => {
              if ((input.scope?.workspaceId ?? "") === pickerScope.workspaceId) {
                const pending = deferred<unknown>();
                oldCalls.push({ id, signal: input.signal, deferred: pending });
                return pending.promise as Promise<never>;
              }
              newCalls.push({ id, signal: input.signal });
              return Promise.resolve({
                kind: "requirement" as const,
                id,
                label: `New ${id}`,
              });
            }}
          />
        </div>
      );
    }
    renderWithQuery(<Harness />);
    await waitFor(() => expect(oldCalls.length).toBe(4));
    await user.click(screen.getByRole("button", { name: "switch scope" }));
    await waitFor(() =>
      expect(oldCalls.every((call) => call.signal?.aborted === true)).toBe(true),
    );
    for (const call of oldCalls) {
      call.deferred.resolve({ kind: "requirement", id: call.id, label: `Old ${call.id}` });
    }
    await waitFor(() => expect(newCalls.length).toBe(10));
    expect(oldCalls.length).toBe(4);
    expect(new Set(newCalls.map((call) => call.id)).size).toBe(10);
    await waitFor(() => expect(screen.getByRole("combobox")).toHaveTextContent("New req-9"));
    expect(screen.queryByText(/Old req-/)).toBeNull();
    expect(newCalls.every((call) => call.signal?.aborted === false)).toBe(true);
  });

  it("invalidates local candidates and resolved names when the source fingerprint changes", async () => {
    const user = userEvent.setup();
    const oldPending = deferred<unknown>();
    let oldSignal: AbortSignal | undefined;
    let oldResolved = false;
    function Harness() {
      const [directory, setDirectory] = React.useState<"A" | "B">("A");
      const [value, setValue] = React.useState<EntityPickerValue | null>({
        kind: "baseline",
        id: "base-a1",
      });
      const options =
        directory === "A"
          ? [{ kind: "baseline", id: "base-a1", label: "Baseline A1" }]
          : [{ kind: "baseline", id: "base-b1", label: "Baseline B1" }];
      return (
        <div>
          <button type="button" onClick={() => setDirectory("B")}>
            change directory
          </button>
          <EntityPicker
            id="baseline-source"
            kind="baseline"
            scope={pickerScope}
            value={value}
            onChange={(next) =>
              setValue(Array.isArray(next) ? next[0] ?? null : next)
            }
            cacheKey={pickerSourceFingerprint("baselines", options)}
            load={async (input) => {
              const q = (input.q ?? "").trim().toLowerCase();
              return {
                items: options.filter(
                  (item) =>
                    !q ||
                    item.label.toLowerCase().includes(q) ||
                    item.id.toLowerCase().includes(q),
                ),
                nextCursor: null,
              };
            }}
            resolve={(id, input) => {
              if (directory === "A" && id === "base-a1") {
                oldResolved = true;
                oldSignal = input.signal;
                return oldPending.promise as Promise<never>;
              }
              return Promise.resolve(options.find((item) => item.id === id) ?? null);
            }}
          />
        </div>
      );
    }
    renderWithQuery(<Harness />);
    await waitFor(() => expect(oldResolved).toBe(true));
    await user.click(screen.getByRole("combobox"));
    expect(await screen.findByRole("option", { name: /Baseline A1/ })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "change directory" }));
    await waitFor(() => expect(oldSignal?.aborted).toBe(true));
    oldPending.resolve({ kind: "baseline", id: "base-a1", label: "Stale baseline" });
    await waitFor(() =>
      expect(screen.getByRole("combobox")).toHaveTextContent("Unavailable"),
    );
    expect(screen.queryByText(/Stale baseline/)).toBeNull();
    if (!screen.queryByRole("listbox")) {
      await user.click(screen.getByRole("combobox"));
    }
    const listbox = await screen.findByRole("listbox");
    expect(
      await within(listbox).findByRole("option", { name: /Baseline B1/ }),
    ).toBeVisible();
    expect(within(listbox).queryByRole("option", { name: /Baseline A1/ })).toBeNull();
    await user.click(within(listbox).getByRole("option", { name: /Baseline B1/ }));
    expect(screen.getByRole("combobox")).toHaveTextContent("Baseline B1");
  });
});

describe("OpenCombobox", () => {
  it("accepts a free custom value and marks it as custom", async () => {
    const user = userEvent.setup();
    function Harness() {
      const [value, setValue] = React.useState("");
      return (
        <OpenCombobox id="priority" value={value} options={["low", "high"]} onChange={(next) => setValue(String(next))} />
      );
    }
    renderWithQuery(<Harness />);
    const input = screen.getByRole("combobox");
    await user.type(input, "urgent");
    expect(input).toHaveValue("urgent");
    expect(screen.getByText("Custom value")).toBeVisible();
  });

  it("filters suggestions, never auto-selects the first item and commits the active option", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    function Harness() {
      const [value, setValue] = React.useState("");
      return (
        <OpenCombobox
          id="priority"
          value={value}
          options={[
            { value: "low", label: "Low" },
            { value: "high", label: "High" },
          ]}
          onChange={(next) => {
            const text = String(next);
            onChange(text);
            setValue(text);
          }}
        />
      );
    }
    renderWithQuery(<Harness />);
    const input = screen.getByRole("combobox");
    await user.click(input);
    const listbox = await screen.findByRole("listbox");
    expect(within(listbox).getAllByRole("option")).toHaveLength(2);
    await user.type(input, "h");
    expect(within(listbox).getAllByRole("option")).toHaveLength(1);
    expect(onChange).toHaveBeenLastCalledWith("h");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenLastCalledWith("high");
  });

  it("supports multiselect custom values, dedupe and Backspace removal", async () => {
    const user = userEvent.setup();
    function Harness() {
      const [value, setValue] = React.useState<string[]>([]);
      return (
        <OpenCombobox
          id="roles"
          multiple
          value={value}
          options={["pm", "qa"]}
          onChange={(next) => setValue(Array.isArray(next) ? next : [next])}
        />
      );
    }
    renderWithQuery(<Harness />);
    const input = screen.getByRole("combobox");
    await user.click(input);
    await user.click(await screen.findByRole("option", { name: "pm" }));
    await user.type(input, "custom-role{Enter}");
    await user.type(input, "pm{Enter}");
    expect(screen.getByRole("button", { name: "Remove pm" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Remove custom-role" })).toBeVisible();
    await user.keyboard("{Backspace}");
    expect(screen.queryByRole("button", { name: "Remove custom-role" })).toBeNull();
    expect(screen.getByRole("button", { name: "Remove pm" })).toBeVisible();
  });
});

describe("OpenCombobox fixed single-value mode", () => {
  it("rejects arbitrary input and commits only a listed option", async () => {
    const user = userEvent.setup();
    const changes: string[] = [];
    function Harness() {
      const [value, setValue] = React.useState("");
      return (
        <OpenCombobox
          id="stage"
          value={value}
          allowCustom={false}
          options={["arch_review", "design_review"]}
          onChange={(next) => {
            const text = String(next);
            changes.push(text);
            setValue(text);
          }}
        />
      );
    }
    renderWithQuery(<Harness />);
    const input = screen.getByRole("combobox") as HTMLInputElement;
    await user.click(input);
    await user.type(input, "bogus_stage");
    expect(input).toHaveValue("bogus_stage");
    expect(changes).toEqual([]);
    await user.keyboard("{Enter}");
    expect(changes).toEqual([]);
    await user.click(input);
    await user.clear(input);
    await user.type(input, "des");
    expect(await screen.findByRole("option", { name: "design_review" })).toBeVisible();
    await user.keyboard("{ArrowDown}{Enter}");
    expect(changes).toEqual(["design_review"]);
    expect(input).toHaveValue("design_review");

    // Editing a committed value revokes it until a listed option is chosen again.
    await user.click(input);
    await user.clear(input);
    await user.type(input, "arch");
    expect(changes[changes.length - 1]).toBe("");
    expect(input).toHaveValue("arch");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(changes).toEqual(["design_review", "", "arch_review"]);
    expect(input).toHaveValue("arch_review");
  });
});

describe("ScopePicker", () => {
  const tenantPayload = [
    { id: TEST_IDS.tenant, name: "Acme", status: "active", role: "admin", workspace_ids: [], pending: false },
    { id: "22222222-2222-4222-8222-222222222222", name: "Globex", status: "active", role: "member", workspace_ids: [], pending: false },
  ];
  const workspacePayload = [
    {
      id: TEST_IDS.workspace,
      name: "Alpha workspace",
      slug: "alpha",
      tenant_id: TEST_IDS.tenant,
      created_at: "2026-01-01T00:00:00Z",
      pinned_at: null,
    },
    {
      id: "33333333-3333-4333-8333-333333333333",
      name: "Beta workspace",
      slug: "beta",
      tenant_id: "22222222-2222-4222-8222-222222222222",
      created_at: "2026-01-01T00:00:00Z",
      pinned_at: null,
    },
  ];
  const projectPayload = [
    {
      id: "44444444-4444-4444-8444-444444444444",
      workspace_id: TEST_IDS.workspace,
      title: "Checkout",
      description: null,
      icon: null,
      status: "planned",
      priority: "none",
      lead_type: null,
      lead_id: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
  ];

  function route(request: { url: URL }) {
    if (request.url.pathname === "/api/tenants") return { body: { items: tenantPayload } };
    if (request.url.pathname === "/api/workspaces") return { body: workspacePayload };
    if (request.url.pathname === "/api/projects") return { body: { projects: projectPayload, total: 1 } };
    return undefined;
  }

  it("cascades tenant → workspace → project and resets lower levels", async () => {
    const user = userEvent.setup();
    server = installCollabServer(route);
    let latest: ScopePickerValue = {
      kind: "workspace",
      tenantId: TEST_IDS.tenant,
      workspaceId: TEST_IDS.workspace,
      projectId: "",
    };
    function Harness() {
      const [value, setValue] = React.useState<ScopePickerValue>(latest);
      return (
        <ScopePicker
          value={value}
          onChange={(next) => {
            latest = next;
            setValue(next);
          }}
        />
      );
    }
    renderWithQuery(<Harness />);

    const kind = screen.getByLabelText("Scope") as HTMLSelectElement;
    await user.selectOptions(kind, "project");
    const projectTrigger = await screen.findByRole("combobox", { name: "Project" });
    await waitFor(() => expect(projectTrigger).toBeEnabled());
    await user.click(projectTrigger);
    const listbox = await screen.findByRole("listbox");
    await user.click(await within(listbox).findByRole("option", { name: /Checkout/ }));
    expect(latest.projectId).toBe(projectPayload[0]!.id);

    await user.click(screen.getByRole("combobox", { name: "Workspace" }));
    const wsList = await screen.findByRole("listbox");
    await user.click(await within(wsList).findByRole("option", { name: /Alpha workspace/ }));
    expect(latest.workspaceId).toBe(TEST_IDS.workspace);

    await user.click(screen.getByRole("combobox", { name: "Tenant" }));
    const tenants = await screen.findByRole("listbox");
    await user.click(await within(tenants).findByRole("option", { name: /Globex/ }));
    expect(latest).toMatchObject({ tenantId: tenantPayload[1]!.id, workspaceId: "", projectId: "" });
  });

  it("locks the name when only one tenant is visible", async () => {
    server = installCollabServer((request) => {
      if (request.url.pathname === "/api/tenants") {
        return { body: { items: [tenantPayload[0]] } };
      }
      return route(request);
    });
    renderWithQuery(
      <ScopePicker
        value={{ kind: "tenant", tenantId: TEST_IDS.tenant }}
        onChange={() => {}}
      />,
    );
    await waitFor(() =>
      expect(screen.queryByRole("combobox", { name: "Tenant" })).toBeNull(),
    );
    expect(await screen.findByText("Acme")).toBeVisible();
  });
});

describe("TypedField", () => {
  it("normalizes legacy aliases onto the supported value kinds", () => {
    expect(normalizeFieldType("single_select")).toBe("select");
    expect(normalizeFieldType("long_text")).toBe("textarea");
    expect(normalizeFieldType("multi_select")).toBe("multiselect");
    expect(normalizeFieldType("member")).toBe("user");
    expect(normalizeFieldType("future-type")).toBe("unknown");
  });

  it("coerces values to wire JSON types and keeps false and 0", () => {
    expect(coerceTypedFieldValue("number", "0")).toEqual({ value: 0, include: true });
    expect(coerceTypedFieldValue("number", "")).toEqual({ value: undefined, include: false });
    expect(coerceTypedFieldValue("boolean", false)).toEqual({ value: false, include: true });
    expect(coerceTypedFieldValue("boolean", "false")).toEqual({ value: false, include: true });
    expect(coerceTypedFieldValue("multiselect", ["a", "", "b", "a"])).toEqual({
      value: ["a", "b"],
      include: true,
    });
    expect(coerceTypedFieldValue("select", "  ")).toEqual({ value: undefined, include: false });
    expect(coerceTypedFieldValue("date", "2026-12-30")).toEqual({
      value: "2026-12-30",
      include: true,
    });
  });

  it("renders a boolean switch and emits explicit boolean values", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    renderWithQuery(
      <TypedField
        field={{ key: "urgent", label: "Urgent", type: "boolean" }}
        value={false}
        onChange={onChange}
      />,
    );
    await user.click(screen.getByRole("switch", { name: "Urgent" }));
    expect(onChange).toHaveBeenCalledWith(true);
  });

  it("renders select options as a searchable combobox and number input as a number", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    function BudgetField({ onChange: change }: { onChange: (value: unknown) => void }) {
      const [value, setValue] = React.useState<unknown>("");
      return (
        <TypedField
          field={{ key: "budget", label: "Budget", type: "number" }}
          value={value}
          onChange={(next) => {
            setValue(next);
            change(next);
          }}
        />
      );
    }
    server = installCollabServer(() => undefined);
    renderWithQuery(
      <>
        <TypedField
          field={{
            key: "level",
            label: "Level",
            type: "select",
            options: [
              { value: "p0", label: "P0" },
              { value: "p1", label: "P1" },
            ],
          }}
          value=""
          onChange={onChange}
        />
        <BudgetField onChange={onChange} />
      </>,
    );
    await user.click(screen.getByRole("combobox", { name: "Level" }));
    await user.click(await screen.findByRole("option", { name: "P0" }));
    expect(onChange).toHaveBeenLastCalledWith("p0");

    const budget = screen.getByLabelText("Budget");
    await user.type(budget, "0");
    expect(onChange).toHaveBeenLastCalledWith(0);
    await user.type(budget, "5");
    expect(onChange).toHaveBeenLastCalledWith(5);
    await user.clear(budget);
    expect(onChange).toHaveBeenLastCalledWith("");
  });
});
