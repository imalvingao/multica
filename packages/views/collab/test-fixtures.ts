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

export interface ConfigOverrides {
  typeCode?: string;
  typeName?: string;
  description?: string;
}

export function makeFeatureConfig(
  scope: CollabScope,
  overrides: ConfigOverrides = {},
): CollabTemplateConfig {
  return {
    scope,
    type: {
      code: overrides.typeCode ?? "feature",
      name: overrides.typeName ?? "Feature",
      description: overrides.description ?? "Feature request",
      enabled: true,
    },
    fields: [
      {
        key: "impact",
        label: "Impact",
        type: "select",
        required: true,
        options: ["high", "low"],
        default_value: "high",
      },
    ],
    states: DEFAULT_STATE_DEFINITIONS.map((state) => ({ ...state })),
    edges: [
      {
        from: "draft",
        to: "clarifying",
        required_fields: ["title", "impact"],
        default_values: { priority: "high" },
        comment_required: true,
        receiver_scope: "role",
        receiver_roles: ["pm"],
        handover_required: true,
        editable_fields: ["title", "impact"],
        visible_fields: ["description", "priority", "impact"],
      },
    ],
    gates: [
      {
        key: "baseline_check",
        name: "Baseline check",
        stage: "to_baseline_confirm",
        enabled: true,
        check_roles: ["pm", "architect"],
        sign_mode: "all",
        evidence_required: true,
        pass_condition: "All checks pass",
        return_condition: "Return to author",
        handover_required: true,
        allow_exempt: false,
        separation_of_duties: true,
        timeout_hours: 24,
      },
    ],
    acceptances: [
      {
        key: "qa",
        name: "QA acceptance",
        kind: "stage_acceptance",
        enabled: true,
        roles: ["qa"],
        assignees: ["u-qa"],
        criteria: "All tests pass and evidence attached",
        evidence_required: true,
        comment_required: true,
        return_path: "in_development",
      },
    ],
  };
}

export function makeFeatureRecord(
  id: string,
  scope: CollabScope,
  overrides: ConfigOverrides & {
    rev?: number;
    state?: CollabTemplateRecord["state"];
  } = {},
): CollabTemplateRecord {
  return mockTemplateRecord(id, makeFeatureConfig(scope, overrides), {
    rev: overrides.rev ?? 1,
    state: overrides.state ?? "published",
  });
}
