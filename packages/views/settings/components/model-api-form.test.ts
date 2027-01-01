// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TenantModelApiView } from "@multica/core/model-api";
import {
  buildSavePayload,
  compareWithLatest,
  computeSaveImpact,
  draftFromView,
  draftSignature,
  MAX_MODEL_API_PROFILES,
  newProfileDraft,
  parsePositiveInt,
  validateTenantDraft,
  type TenantDraft,
} from "./model-api-form";

function tenantView(overrides: Partial<TenantModelApiView> = {}): TenantModelApiView {
  return {
    configured: true,
    rev: 3,
    generation: 2,
    enabled: true,
    base_url: "https://models.example.test",
    environment: "production",
    egress_permit: true,
    limits: {
      max_concurrency: 8,
      max_requests_per_minute: 120,
      max_cost_per_call_micros: 5000,
    },
    default_profiles: { epic: "plan", story: "fast", issue: "fast" },
    profiles: [
      {
        id: "fast",
        label: "Fast",
        model: "model-fast",
        steps: ["story", "issue"],
        enabled: true,
        max_input_bytes: 12000,
        max_output_tokens: 2048,
        max_cost_per_call_micros: 3000,
      },
      {
        id: "plan",
        label: "Plan",
        model: "model-plan",
        steps: ["epic", "story"],
        enabled: true,
        max_input_bytes: 8000,
        max_output_tokens: 1024,
        max_cost_per_call_micros: 2000,
      },
    ],
    secret_configured: true,
    available: true,
    reason: null,
    ...overrides,
  };
}

function validDraft(overrides: Partial<TenantDraft> = {}): TenantDraft {
  return { ...draftFromView(tenantView()), ...overrides };
}

describe("model-api-form draft conversion", () => {
  it("builds a draft from the tenant view and round-trips a M1-identical payload", () => {
    const view = tenantView();
    const draft = draftFromView(view);
    expect(draft.base_url).toBe("https://models.example.test");
    expect(draft.limits).toEqual({
      max_concurrency: "8",
      max_requests_per_minute: "120",
      max_cost_per_call_micros: "5000",
    });
    expect(draft.default_profiles).toEqual({
      epic: "plan",
      story: "fast",
      issue: "fast",
    });
    expect(draft.profiles.map((profile) => profile.id)).toEqual(["fast", "plan"]);

    expect(buildSavePayload(draft)).toEqual({
      base_url: "https://models.example.test",
      environment: "production",
      egress_permit: true,
      limits: {
        max_concurrency: 8,
        max_requests_per_minute: 120,
        max_cost_per_call_micros: 5000,
      },
      default_profiles: { epic: "plan", story: "fast", issue: "fast" },
      profiles: [
        {
          id: "fast",
          label: "Fast",
          model: "model-fast",
          steps: ["story", "issue"],
          enabled: true,
          max_input_bytes: 12000,
          max_output_tokens: 2048,
          max_cost_per_call_micros: 3000,
        },
        {
          id: "plan",
          label: "Plan",
          model: "model-plan",
          steps: ["epic", "story"],
          enabled: true,
          max_input_bytes: 8000,
          max_output_tokens: 1024,
          max_cost_per_call_micros: 2000,
        },
      ],
    });
    expect(validateTenantDraft(draft, { requireDefaults: true })).toEqual({});
    expect(draftSignature(draft)).toBe(
      draftSignature(draftFromView(view)),
    );
  });

  it("represents an unconfigured view as empty draft values with no configured flags", () => {
    const draft = draftFromView(
      tenantView({
        configured: false,
        rev: 0,
        generation: 0,
        enabled: false,
        base_url: "",
        environment: "",
        egress_permit: false,
        limits: null,
        default_profiles: {},
        profiles: [],
        secret_configured: false,
        available: false,
        reason: "MISSING",
      }),
    );
    expect(draft.limits).toEqual({
      max_concurrency: "",
      max_requests_per_minute: "",
      max_cost_per_call_micros: "",
    });
    expect(draft.profiles).toEqual([]);
    expect(draft.default_profiles).toEqual({});
    expect(newProfileDraft("new-1")).toMatchObject({
      id: "",
      existing: false,
      enabled: false,
      steps: [],
    });
  });

  it("parses only positive safe integers", () => {
    expect(parsePositiveInt("8")).toBe(8);
    expect(parsePositiveInt(" 120 ")).toBe(120);
    expect(parsePositiveInt("0")).toBeNull();
    expect(parsePositiveInt("-1")).toBeNull();
    expect(parsePositiveInt("1.5")).toBeNull();
    expect(parsePositiveInt("abc")).toBeNull();
    expect(parsePositiveInt("")).toBeNull();
    expect(parsePositiveInt(String(Number.MAX_SAFE_INTEGER + 1))).toBeNull();
  });
});

describe("model-api-form validation", () => {
  it("requires an https endpoint without credentials, query or fragment", () => {
    for (const base_url of [
      "",
      "http://models.example.test",
      "https://user:pass@models.example.test",
      "https://models.example.test/v1?x=1",
      "https://models.example.test/v1#frag",
      "not a url",
    ]) {
      const errors = validateTenantDraft(validDraft({ base_url }), {
        requireDefaults: true,
      });
      expect(errors.base_url, base_url).toBe(
        base_url === "" ? "required" : "invalid_url",
      );
    }
    expect(
      validateTenantDraft(
        validDraft({ base_url: "https://models.example.test/v1" }),
        { requireDefaults: true },
      ).base_url,
    ).toBeUndefined();
  });

  it("validates limits as positive integers and required fields", () => {
    const errors = validateTenantDraft(
      validDraft({
        environment: "  ",
        limits: {
          max_concurrency: "0",
          max_requests_per_minute: "",
          max_cost_per_call_micros: "1.5",
        },
      }),
      { requireDefaults: true },
    );
    expect(errors.environment).toBe("required");
    expect(errors["limits.max_concurrency"]).toBe("invalid_integer");
    expect(errors["limits.max_requests_per_minute"]).toBe("required");
    expect(errors["limits.max_cost_per_call_micros"]).toBe("invalid_integer");
  });

  it("validates profile IDs, names, steps and profile limits", () => {
    const base = draftFromView(tenantView());
    const draft: TenantDraft = {
      ...base,
      profiles: [
        {
          ...base.profiles[0]!,
          id: "bad id!",
          label: "x".repeat(129),
          model: "",
          steps: [],
          max_input_bytes: "",
          max_output_tokens: "-5",
          max_cost_per_call_micros: "6000",
        },
        {
          ...base.profiles[1]!,
          id: "fast",
        },
      ],
    };
    const errors = validateTenantDraft(draft, { requireDefaults: true });
    const key = base.profiles[0]!.key;
    expect(errors[`profiles.${key}.id`]).toBe("invalid_profile_id");
    expect(errors[`profiles.${key}.label`]).toBe("invalid_length");
    expect(errors[`profiles.${key}.model`]).toBe("required");
    expect(errors[`profiles.${key}.steps`]).toBe("steps_required");
    expect(errors[`profiles.${key}.max_input_bytes`]).toBe("required");
    expect(errors[`profiles.${key}.max_output_tokens`]).toBe("invalid_integer");
    expect(errors[`profiles.${key}.max_cost_per_call_micros`]).toBe(
      "cost_exceeds_limit",
    );
  });

  it("rejects duplicate and malformed profile IDs across drafts", () => {
    const base = draftFromView(tenantView());
    const draft: TenantDraft = {
      ...base,
      profiles: [
        base.profiles[0]!,
        { ...base.profiles[1]!, id: "fast" },
        { ...newProfileDraft("new-1"), id: "with/slash" },
      ],
    };
    const errors = validateTenantDraft(draft, { requireDefaults: false });
    expect(errors[`profiles.${base.profiles[0]!.key}.id`]).toBe(
      "duplicate_profile_id",
    );
    expect(errors[`profiles.${base.profiles[1]!.key}.id`]).toBe(
      "duplicate_profile_id",
    );
    expect(errors["profiles.new-1.id"]).toBe("invalid_profile_id");
  });

  it("bounds the number of profiles at 100", () => {
    const base = draftFromView(tenantView());
    const profiles = Array.from(
      { length: MAX_MODEL_API_PROFILES + 1 },
      (_, index) => ({
        ...base.profiles[0]!,
        key: `p-${index}`,
        id: `p-${index}`,
      }),
    );
    const errors = validateTenantDraft(
      { ...base, profiles, default_profiles: {} },
      { requireDefaults: false },
    );
    expect(errors._form).toBe("too_many_profiles");
  });

  it("validates defaults against enabled profiles that serve each step", () => {
    const base = draftFromView(tenantView());
    const disabledFast: TenantDraft = {
      ...base,
      profiles: base.profiles.map((profile) =>
        profile.id === "fast" ? { ...profile, enabled: false } : profile,
      ),
    };
    const errors = validateTenantDraft(disabledFast, { requireDefaults: true });
    expect(errors["default_profiles.story"]).toBe("default_invalid");
    expect(errors["default_profiles.issue"]).toBe("default_invalid");

    const wrongStep = validateTenantDraft(
      {
        ...base,
        default_profiles: { epic: "fast", story: "fast", issue: "fast" },
      },
      { requireDefaults: true },
    );
    expect(wrongStep["default_profiles.epic"]).toBe("default_invalid");

    const missing = validateTenantDraft(
      { ...base, default_profiles: { issue: "fast" } },
      { requireDefaults: true },
    );
    expect(missing["default_profiles.epic"]).toBe("default_required");
    expect(missing["default_profiles.story"]).toBe("default_required");

    const optionalWhileDisabled = validateTenantDraft(
      { ...base, default_profiles: { issue: "fast" } },
      { requireDefaults: false },
    );
    expect(optionalWhileDisabled).toEqual({});
  });
});

describe("model-api-form save impact", () => {
  it("reports endpoint/environment changes, egress revocation and profile deletions", () => {
    const view = tenantView();
    const base = draftFromView(view);
    const draft: TenantDraft = {
      ...base,
      base_url: "https://new.models.example.test",
      environment: "staging",
      egress_permit: false,
      profiles: [base.profiles[0]!],
      default_profiles: { story: "fast", issue: "fast" },
    };
    const impact = computeSaveImpact(view, draft);
    expect(impact).toMatchObject({
      createsDisabled: false,
      endpointChanged: true,
      environmentChanged: true,
      egressRevoked: true,
      deletedProfileIds: ["plan"],
      remainsEnabled: false,
      requireDefaults: false,
    });
  });

  it("treats the first save as disabled and keeps defaults mandatory only when staying enabled", () => {
    const empty = tenantView({
      configured: false,
      rev: 0,
      enabled: false,
      base_url: "",
      environment: "",
      egress_permit: false,
      limits: null,
      default_profiles: {},
      profiles: [],
    });
    const firstSave = draftFromView(empty);
    firstSave.base_url = "https://models.example.test";
    firstSave.environment = "production";
    firstSave.limits = {
      max_concurrency: "4",
      max_requests_per_minute: "60",
      max_cost_per_call_micros: "1000",
    };
    const firstImpact = computeSaveImpact(empty, firstSave);
    expect(firstImpact).toMatchObject({
      createsDisabled: true,
      endpointChanged: false,
      environmentChanged: false,
      egressRevoked: false,
      deletedProfileIds: [],
      remainsEnabled: false,
      requireDefaults: false,
    });

    const unchanged = computeSaveImpact(tenantView(), draftFromView(tenantView()));
    expect(unchanged).toMatchObject({
      createsDisabled: false,
      endpointChanged: false,
      environmentChanged: false,
      egressRevoked: false,
      deletedProfileIds: [],
      remainsEnabled: true,
      requireDefaults: true,
    });

    const disabledView = tenantView({
      enabled: false,
      default_profiles: {},
    });
    expect(
      computeSaveImpact(disabledView, draftFromView(disabledView)),
    ).toMatchObject({ remainsEnabled: false, requireDefaults: false });
  });
});

describe("model-api-form comparison", () => {
  it("describes differences between the latest server view and the draft", () => {
    const latest = tenantView({
      rev: 5,
      base_url: "https://latest.models.example.test",
      limits: {
        max_concurrency: 10,
        max_requests_per_minute: 120,
        max_cost_per_call_micros: 5000,
      },
      default_profiles: { epic: "plan", story: "fast", issue: "plan" },
      profiles: [
        {
          id: "fast",
          label: "Fast",
          model: "model-fast",
          steps: ["story"],
          enabled: true,
          max_input_bytes: 12000,
          max_output_tokens: 2048,
          max_cost_per_call_micros: 3000,
        },
        {
          id: "extra",
          label: "Extra",
          model: "model-extra",
          steps: ["issue"],
          enabled: true,
          max_input_bytes: 4000,
          max_output_tokens: 512,
          max_cost_per_call_micros: 1000,
        },
      ],
    });
    const draft = draftFromView(tenantView());
    // Draft keeps "plan" (removed on the server), drops nothing else, adds "new".
    draft.profiles.push({
      ...newProfileDraft("new"),
      id: "new",
      label: "New",
      model: "model-new",
      steps: ["issue"],
      enabled: true,
      max_input_bytes: "1000",
      max_output_tokens: "100",
      max_cost_per_call_micros: "500",
    });

    const compare = compareWithLatest(latest, draft);
    expect(compare.base_url).toEqual({
      key: "base_url",
      latest: "https://latest.models.example.test",
      draft: "https://models.example.test",
      changed: true,
    });
    expect(compare.environment.changed).toBe(false);
    expect(compare.egress_permit.changed).toBe(false);
    expect(compare.limits.find((row) => row.key === "max_concurrency")).toMatchObject(
      { latest: "10", draft: "8", changed: true },
    );
    expect(compare.defaults.find((row) => row.key === "issue")).toMatchObject({
      latest: "plan",
      draft: "fast",
      changed: true,
    });
    expect(compare.defaults.find((row) => row.key === "epic")).toMatchObject({
      latest: "plan",
      draft: "plan",
      changed: false,
    });
    const byId = new Map(compare.profiles.map((row) => [row.id, row]));
    expect(byId.get("fast")?.status).toBe("changed");
    expect(byId.get("fast")?.changedFields).toEqual(["steps"]);
    expect(byId.get("plan")?.status).toBe("added");
    expect(byId.get("extra")?.status).toBe("removed");
    expect(byId.get("new")?.status).toBe("added");
    expect(compare.hasChanges).toBe(true);
    expect(compare.changedCount).toBeGreaterThan(0);
  });

  it("reports no differences when the draft matches the latest saved view", () => {
    const latest = tenantView();
    const compare = compareWithLatest(latest, draftFromView(latest));
    expect(compare.hasChanges).toBe(false);
    expect(compare.changedCount).toBe(0);
    expect(compare.profiles.every((row) => row.status === "unchanged")).toBe(true);
  });

  it("compares against an empty latest view", () => {
    const latest = tenantView({
      configured: false,
      rev: 0,
      enabled: false,
      base_url: "",
      environment: "",
      egress_permit: false,
      limits: null,
      default_profiles: {},
      profiles: [],
    });
    const draft = draftFromView(tenantView());
    const compare = compareWithLatest(latest, draft);
    expect(compare.base_url.changed).toBe(true);
    expect(compare.limits.find((row) => row.key === "max_cost_per_call_micros"))
      .toMatchObject({ latest: "", draft: "5000", changed: true });
    expect(compare.profiles.map((row) => row.status)).toEqual(["added", "added"]);
  });
});
