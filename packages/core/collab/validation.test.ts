// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  defaultMustMerge,
  validateIterationEdit,
  validateIterationForm,
  validateReleaseEdit,
  validateReleaseForm,
} from "./validation";
import { defaultIterationEnd, durationDays, fromDatetimeLocal, toDatetimeLocal } from "./datetime";

const T = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const W = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const P = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const R = "55555555-5555-4555-8555-555555555551";
const R2 = "55555555-5555-4555-8555-555555555552";
const B = "22222222-2222-4222-8222-222222222222";
const REQ1 = "11111111-1111-4111-8111-111111111111";
const REQ2 = "11111111-1111-4111-8111-111111111112";

const scope = { kind: "project" as const, tenant_id: T, workspace_id: W, project_id: P };

describe("datetime helpers", () => {
  it("defaults the iteration end to start + 21 days (3 weeks)", () => {
    expect(defaultIterationEnd("2027-01-04T00:00:00Z")).toBe("2027-01-25T00:00:00.000Z");
    expect(durationDays("2027-01-04T00:00:00Z", "2027-01-25T00:00:00Z")).toBe(21);
  });

  it("round-trips a local datetime input", () => {
    const local = "2027-01-04T09:30";
    const iso = fromDatetimeLocal(local);
    expect(iso).toBe(new Date(local).toISOString());
    expect(toDatetimeLocal(iso)).toBe(local);
    expect(fromDatetimeLocal("")).toBeNull();
  });
});

describe("iteration form validation", () => {
  it("accepts a complete create form and builds the contract payload", () => {
    const { errors, input } = validateIterationForm({
      scope,
      name: "  Sprint 12 ",
      goal: "",
      requirementIds: [],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(errors).toEqual({});
    expect(input).toEqual({
      scope,
      name: "Sprint 12",
      start_at: fromDatetimeLocal("2027-01-04T09:00"),
    });
    expect(input).not.toHaveProperty("end_at");
    expect(input).not.toHaveProperty("goal");
    expect(input).not.toHaveProperty("requirement_ids");
  });

  it("sends goal and ordered requirement_ids when provided", () => {
    const { errors, input } = validateIterationForm({
      scope,
      name: "Sprint 12",
      goal: "Ship planning increment",
      requirementIds: [REQ1, REQ2],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(errors).toEqual({});
    expect(input).toMatchObject({
      goal: "Ship planning increment",
      requirement_ids: [REQ1, REQ2],
    });
  });

  it("requires a scope, a name and a start time", () => {
    const { errors, input } = validateIterationForm({
      scope: null,
      name: "   ",
      goal: "",
      requirementIds: [],
      startAtLocal: "",
      endAtLocal: "",
    });
    expect(input).toBeNull();
    expect(errors.scope).toBe("required");
    expect(errors.name).toBe("required");
    expect(errors.start_at).toBe("required");
  });

  it("rejects a name over 200 characters and an end not after the start", () => {
    const { errors } = validateIterationForm({
      scope,
      name: "x".repeat(201),
      goal: "",
      requirementIds: [],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "2027-01-04T09:00",
    });
    expect(errors.name).toBe("too_long");
    expect(errors.end_at).toBe("not_after_start");
  });

  it("rejects a goal over 2000 characters", () => {
    const { errors, input } = validateIterationForm({
      scope,
      name: "Sprint 12",
      goal: "g".repeat(2001),
      requirementIds: [],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(errors.goal).toBe("too_long");
    expect(input).toBeNull();

    const atBoundary = validateIterationForm({
      scope,
      name: "Sprint 12",
      goal: "g".repeat(2000),
      requirementIds: [REQ1],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(atBoundary.errors).toEqual({});
  });

  it("rejects empty, invalid and duplicate requirement IDs", () => {
    const { errors, input } = validateIterationForm({
      scope,
      name: "Sprint 12",
      goal: "",
      requirementIds: [REQ1, REQ1, "not-a-uuid", "  "],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(errors.requirement_ids).toBe("duplicate_requirement");
    expect(errors["requirement_ids.2"]).toBe("invalid_uuid");
    expect(errors["requirement_ids.3"]).toBe("required");
    expect(input).toBeNull();
  });

  it("requires an explicit complete scope for project kind", () => {
    const { errors } = validateIterationForm({
      scope: { kind: "project", tenant_id: T, workspace_id: W },
      name: "Sprint",
      goal: "",
      requirementIds: [],
      startAtLocal: "2027-01-04T09:00",
      endAtLocal: "",
    });
    expect(errors.scope).toBe("required");
  });

  it("builds a minimal patch for edits and reports no_changes", () => {
    const current = {
      name: "Sprint 12",
      goal: "Ship planning increment",
      requirement_ids: [REQ1],
      start_at: "2027-01-04T00:00:00.000Z",
      end_at: "2027-01-25T00:00:00.000Z",
      scope,
    };
    const values = {
      scope,
      name: "Sprint 12",
      goal: "Ship planning increment",
      requirementIds: [REQ1],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    };
    const noop = validateIterationEdit(current, values);
    expect(noop.patch).toBeNull();
    expect(noop.errors._form).toBe("no_changes");

    const changed = validateIterationEdit(current, {
      scope: { kind: "workspace", tenant_id: T, workspace_id: W },
      name: "Sprint 13",
      goal: "Ship planning increment",
      requirementIds: [REQ1],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(changed.errors).toEqual({});
    expect(changed.patch).toEqual({
      name: "Sprint 13",
      scope: { kind: "workspace", tenant_id: T, workspace_id: W },
    });
  });

  it("replaces requirement_ids as a whole set and clears with []", () => {
    const current = {
      name: "Sprint 12",
      goal: "Goal",
      requirement_ids: [REQ1],
      start_at: "2027-01-04T00:00:00.000Z",
      end_at: "2027-01-25T00:00:00.000Z",
      scope,
    };
    const replaced = validateIterationEdit(current, {
      scope,
      name: "Sprint 12",
      goal: "Goal",
      requirementIds: [REQ2, REQ1],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(replaced.errors).toEqual({});
    expect(replaced.patch).toEqual({ requirement_ids: [REQ2, REQ1] });

    const cleared = validateIterationEdit(current, {
      scope,
      name: "Sprint 12",
      goal: "Goal",
      requirementIds: [],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(cleared.errors).toEqual({});
    expect(cleared.patch).toEqual({ requirement_ids: [] });
  });

  it("patches goal changes, including clearing it", () => {
    const current = {
      name: "Sprint 12",
      goal: "Old goal",
      requirement_ids: [],
      start_at: "2027-01-04T00:00:00.000Z",
      end_at: "2027-01-25T00:00:00.000Z",
      scope,
    };
    const updated = validateIterationEdit(current, {
      scope,
      name: "Sprint 12",
      goal: "New goal",
      requirementIds: [],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(updated.patch).toEqual({ goal: "New goal" });

    const cleared = validateIterationEdit(current, {
      scope,
      name: "Sprint 12",
      goal: "",
      requirementIds: [],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(cleared.patch).toEqual({ goal: "" });
  });

  it("does not treat server timestamp formatting or sub-minute precision as a change", () => {
    const current = {
      name: "Sprint 12",
      goal: "",
      requirement_ids: [],
      start_at: "2027-01-04T09:30:00Z",
      end_at: "2027-01-25T09:30:00Z",
      scope,
    };
    const result = validateIterationEdit(current, {
      scope,
      name: "Sprint 12 (renamed)",
      goal: "",
      requirementIds: [],
      startAtLocal: toDatetimeLocal(current.start_at),
      endAtLocal: toDatetimeLocal(current.end_at),
    });
    expect(result.errors).toEqual({});
    expect(result.patch).toEqual({ name: "Sprint 12 (renamed)" });
  });
});

describe("release form validation", () => {
  const base = {
    scope,
    number: "1.2.0",
    name: "Payments patch",
    kind: "patch" as const,
    parent: R,
    main: "main",
    target: "release/1.2.0",
    mustMerge: true,
    content: [{ kind: "baseline" as const, id: B }],
  };

  it("defaults must_merge by kind", () => {
    expect(defaultMustMerge("major")).toBe(false);
    expect(defaultMustMerge("patch")).toBe(true);
    expect(defaultMustMerge("temp")).toBe(true);
  });

  it("accepts a patch release with a name, parent and pinned content", () => {
    const { errors, input } = validateReleaseForm(base);
    expect(errors).toEqual({});
    expect(input).toEqual({
      scope,
      number: "1.2.0",
      name: "Payments patch",
      kind: "patch",
      parent: R,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [{ kind: "baseline", id: B }],
    });
  });

  it("omits an empty optional release name and rejects one over 200 characters", () => {
    const omitted = validateReleaseForm({ ...base, name: "" });
    expect(omitted.errors).toEqual({});
    expect(omitted.input).not.toHaveProperty("name");

    const tooLong = validateReleaseForm({ ...base, name: "n".repeat(201) });
    expect(tooLong.errors.name).toBe("too_long");
    expect(tooLong.input).toBeNull();
  });

  it("requires a parent for patch and temp, optional for major", () => {
    const patchMissing = validateReleaseForm({ ...base, parent: "" });
    expect(patchMissing.errors.parent).toBe("parent_required");
    expect(patchMissing.input).toBeNull();

    const tempMissing = validateReleaseForm({ ...base, kind: "temp", parent: "" });
    expect(tempMissing.errors.parent).toBe("parent_required");

    const major = validateReleaseForm({ ...base, kind: "major", parent: "", mustMerge: false });
    expect(major.errors).toEqual({});
    expect(major.input).not.toHaveProperty("parent");
  });

  it("rejects duplicate content references and bad UUIDs", () => {
    const duplicate = validateReleaseForm({
      ...base,
      content: [
        { kind: "baseline", id: B },
        { kind: "baseline", id: B },
      ],
    });
    expect(duplicate.errors.content).toBe("duplicate_content");

    const bad = validateReleaseForm({
      ...base,
      content: [
        { kind: "baseline", id: "nope" },
        { kind: "", id: "" },
      ],
    });
    expect(bad.errors["content.0.id"]).toBe("invalid_uuid");
    expect(bad.errors["content.1.kind"]).toBe("invalid_kind");
    expect(bad.errors["content.1.id"]).toBe("required");
  });

  it("allows empty content and validates branch bounds", () => {
    const empty = validateReleaseForm({ ...base, content: [] });
    expect(empty.errors).toEqual({});
    expect(empty.input?.content).toEqual([]);

    const tooLong = validateReleaseForm({ ...base, main: "m".repeat(256), target: "" });
    expect(tooLong.errors.main).toBe("too_long");
    expect(tooLong.errors.target).toBe("required");
  });

  it("builds a patch for release edits and rejects unchanged forms", () => {
    const current = {
      number: "1.2.0",
      name: "Payments patch",
      kind: "patch" as const,
      parent: R,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [{ kind: "baseline" as const, id: B }],
      scope,
    };
    const noop = validateReleaseEdit(current, base);
    expect(noop.patch).toBeNull();
    expect(noop.errors._form).toBe("no_changes");

    const changed = validateReleaseEdit(current, {
      ...base,
      target: "release/1.2.1",
      mustMerge: false,
    });
    expect(changed.errors).toEqual({});
    expect(changed.patch).toEqual({ target: "release/1.2.1", must_merge: false });
  });

  it("patches release name changes and replaces the parent with a valid UUID", () => {
    const current = {
      number: "1.2.0",
      name: "Payments patch",
      kind: "patch" as const,
      parent: R,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [],
      scope,
    };
    const changed = validateReleaseEdit(current, {
      ...base,
      name: "Payments hotfix",
      parent: R2,
      content: [],
    });
    expect(changed.errors).toEqual({});
    expect(changed.patch).toEqual({ name: "Payments hotfix", parent: R2 });
  });

  it("never emits an empty or null parent when clearing an existing parent", () => {
    const current = {
      number: "2.0.0",
      name: "",
      kind: "major" as const,
      parent: R,
      main: "main",
      target: "release/2.0.0",
      must_merge: false,
      content: [],
      scope,
    };
    const cleared = validateReleaseEdit(current, {
      ...base,
      number: "2.0.0",
      name: "",
      kind: "major",
      parent: "",
      mustMerge: false,
      content: [],
    });
    expect(cleared.errors.parent).toBe("parent_cannot_clear");
    expect(cleared.patch).toBeNull();
  });
});
