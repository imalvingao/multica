import {
  DEFAULT_STATE_DEFINITIONS,
  makeCollabScope,
  type CollabScope,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
} from "@multica/core/collab";
import { mockTemplateRecord } from "@multica/core/collab/mock";

export const TENANT_SCOPE = makeCollabScope("tenant", "t1");
export const WORKSPACE_SCOPE = makeCollabScope("workspace", "t1", "ws1");
export const OTHER_WORKSPACE_SCOPE = makeCollabScope("workspace", "t1", "ws2");
export const PROJECT_SCOPE = makeCollabScope("project", "t1", "ws1", "p1");

export const QA_USER_ID = "00000000-0000-4000-8000-000000000001";
export const OWNER_USER_ID = "00000000-0000-4000-8000-000000000002";

export interface ConfigOverrides {
  typeCode?: string;
  typeName?: string;
  name?: string;
}

export function makeFeatureConfig(
  scope: CollabScope,
  overrides: ConfigOverrides = {},
): CollabTemplateConfig {
  const states = DEFAULT_STATE_DEFINITIONS.map((state) => ({
    ...state,
    editable_fields: [...state.editable_fields],
    visible_fields: [...state.visible_fields],
  }));
  return {
    scope,
    type: overrides.typeCode ?? "feature",
    name: overrides.typeName ?? overrides.name ?? "Feature",
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: true,
        default: "high",
        options: ["high", "low"],
      },
    ],
    states,
    edges: [
      {
        from: "draft",
        to: "clarifying",
        label: "",
        required_fields: ["title", "impact"],
        defaults: { priority: "high", impact: "high" },
        comment_required: true,
        handover_required: true,
        receiver_scope: {
          kinds: ["user"],
          roles: ["pm"],
          user_ids: [],
        },
        editable_fields: ["title", "impact"],
      },
      {
        from: "clarifying",
        to: "reviewing",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "reviewing",
        to: "to_baseline_confirm",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "to_baseline_confirm",
        to: "baselined",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "baselined",
        to: "handing_over",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "handing_over",
        to: "in_development",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "in_development",
        to: "accepting",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "accepting",
        to: "done",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
      {
        from: "accepting",
        to: "closed",
        label: "",
        required_fields: [],
        defaults: {},
        comment_required: false,
        handover_required: false,
        editable_fields: [],
      },
    ],
    gates: [
      {
        stage: "to_baseline_confirm",
        name: "Baseline check",
        enabled: true,
        roles: ["pm", "architect"],
        countersign_mode: "all",
        evidence_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        handover_required: true,
        return_to: "current",
      },
    ],
    acceptances: [
      {
        key: "qa",
        name: "QA acceptance",
        kind: "stage_acceptance",
        roles: ["qa"],
        assignees: [QA_USER_ID],
        criteria: "All tests pass and evidence attached",
        evidence_required: true,
        return_to: "to_baseline_confirm",
      },
    ],
  };
}

export function makeFeatureRecord(
  id: string,
  scope: CollabScope,
  overrides: ConfigOverrides & {
    rev?: number;
    version?: number;
    state?: CollabTemplateRecord["state"];
    allowedActions?: string[];
  } = {},
): CollabTemplateRecord {
  return mockTemplateRecord(id, makeFeatureConfig(scope, overrides), {
    rev: overrides.rev ?? 1,
    version: overrides.version ?? 1,
    state: overrides.state ?? "active",
    allowed_actions: overrides.allowedActions,
  });
}
