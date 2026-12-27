"use client";

import * as React from "react";
import { ApiError } from "@multica/core/api/errors";
import {
  cloneTemplateConfig,
  collabErrorCode,
  collabErrorKey,
  emptyTemplateConfig,
  templateConfigOf,
  type CollabIdentity,
  type CollabScope,
  type CollabScopeKind,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
} from "@multica/core/collab";
import { useT } from "../i18n";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

interface DynamicKeyOptions {
  ns: "collab";
  defaultValue: string;
  [key: string]: unknown;
}

function dynamicKey(i18n: LooseI18n, key: string, options?: Record<string, unknown>): string {
  const value = i18n.t(key, {
    ns: "collab",
    defaultValue: "",
    ...(options ?? {}),
  } as DynamicKeyOptions);
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/**
 * Resolve dynamic bundle keys (validation codes, enum option labels, API error
 * codes) that cannot be expressed as selector paths. Falls back to the key so
 * an unknown server code never renders as an empty string.
 */
export function useCollabText() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (key: string, options?: Record<string, unknown>) => {
      const lang = i18n as unknown as LooseI18n;
      return dynamicKey(lang, key, options) || key;
    },
    [i18n],
  );
}

export function useCollabErrorText() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (error: unknown) => {
      const lang = i18n as unknown as LooseI18n;
      const key = collabErrorKey(collabErrorCode(error));
      if (key) {
        const translated = dynamicKey(lang, key);
        if (translated) return translated;
      }
      if (error instanceof ApiError && error.status === 0) {
        const network = dynamicKey(lang, "errors.network");
        if (network) return network;
      }
      const generic = dynamicKey(lang, "errors.generic");
      if (generic) return generic;
      if (error instanceof Error && error.message) return error.message;
      return key ?? "errors.generic";
    },
    [i18n],
  );
}

export function scopePermissionsRecord(
  permissions: Partial<Record<CollabScopeKind, boolean>> | undefined,
  fallback: boolean,
): Record<CollabScopeKind, boolean> {
  return {
    tenant: permissions?.tenant ?? fallback,
    workspace: permissions?.workspace ?? fallback,
    project: permissions?.project ?? fallback,
  };
}

export function availableScopes(
  tenantId: string,
  workspaceId?: string | null,
  projectId?: string | null,
): CollabScope[] {
  const scopes: CollabScope[] = [
    { kind: "tenant", tenant_id: tenantId, workspace_id: null, project_id: null },
  ];
  if (workspaceId) {
    scopes.push({
      kind: "workspace",
      tenant_id: tenantId,
      workspace_id: workspaceId,
      project_id: null,
    });
  }
  if (workspaceId && projectId) {
    scopes.push({
      kind: "project",
      tenant_id: tenantId,
      workspace_id: workspaceId,
      project_id: projectId,
    });
  }
  return scopes;
}

export function defaultScopeKind(
  workspaceId?: string | null,
  projectId?: string | null,
): CollabScopeKind {
  if (workspaceId && projectId) return "project";
  if (workspaceId) return "workspace";
  return "tenant";
}

export function snapshotConfig(config: CollabTemplateConfig): string {
  return JSON.stringify(config);
}

export interface CollabEditorModel {
  mode: "new" | "own" | "inherited" | "override";
  id: string | null;
  rev: number | null;
  typeCode: string;
  draft: CollabTemplateConfig;
  baseline: string;
  /** Source record for an own edit or inherited preview. */
  record: CollabTemplateRecord | null;
  inheritedSource: CollabScopeKind | null;
  /** Inherited template that stays effective while an own draft is incomplete. */
  fallbackRecord: CollabTemplateRecord | null;
  fallbackSource: CollabScopeKind | null;
}

function configForScope(record: CollabTemplateRecord, scope: CollabScope): CollabTemplateConfig {
  return { ...cloneTemplateConfig(templateConfigOf(record)), scope: { ...scope } };
}

export function editorFromOwn(
  record: CollabTemplateRecord,
  scope: CollabScope,
): CollabEditorModel {
  const config = configForScope(record, scope);
  return {
    mode: "own",
    id: record.id,
    rev: record.rev,
    typeCode: record.type.code.trim(),
    draft: config,
    baseline: snapshotConfig(config),
    record,
    inheritedSource: null,
    fallbackRecord: null,
    fallbackSource: null,
  };
}

export function editorFromInherited(
  record: CollabTemplateRecord,
  scope: CollabScope,
  inheritedSource: CollabScopeKind,
): CollabEditorModel {
  const config = configForScope(record, scope);
  return {
    mode: "inherited",
    id: record.id,
    rev: record.rev,
    typeCode: record.type.code.trim(),
    draft: config,
    baseline: snapshotConfig(config),
    record,
    inheritedSource,
    fallbackRecord: null,
    fallbackSource: null,
  };
}

export function editorNew(scope: CollabScope): CollabEditorModel {
  const config = emptyTemplateConfig(scope);
  return {
    mode: "new",
    id: null,
    rev: null,
    typeCode: "",
    draft: config,
    baseline: snapshotConfig(config),
    record: null,
    inheritedSource: null,
    fallbackRecord: null,
    fallbackSource: null,
  };
}

export function editorFromOverride(
  inherited: CollabTemplateRecord,
  scope: CollabScope,
  inheritedSource: CollabScopeKind,
): CollabEditorModel {
  const preview = editorFromInherited(inherited, scope, inheritedSource);
  return {
    ...preview,
    mode: "override",
    id: null,
    rev: null,
    record: inherited,
    baseline: snapshotConfig(preview.draft),
  };
}

export function isEditorDirty(editor: CollabEditorModel | null): boolean {
  return !!editor && snapshotConfig(editor.draft) !== editor.baseline;
}

export function updateEditorDraft(
  editor: CollabEditorModel | null,
  mutate: (draft: CollabTemplateConfig) => void,
): CollabEditorModel | null {
  if (!editor) return editor;
  const next = JSON.parse(JSON.stringify(editor.draft)) as CollabTemplateConfig;
  mutate(next);
  return { ...editor, draft: next };
}

/** Changed config paths between a local draft and the server record, for the 409 diff. */
export function diffConfigPaths(
  local: CollabTemplateConfig,
  server: CollabTemplateConfig,
): string[] {
  const paths: string[] = [];
  const walk = (a: unknown, b: unknown, path: string) => {
    if (JSON.stringify(a) === JSON.stringify(b)) return;
    if (Array.isArray(a) && Array.isArray(b)) {
      const length = Math.max(a.length, b.length);
      for (let index = 0; index < length; index += 1) {
        walk(a[index], b[index], `${path}.${index}`);
      }
      return;
    }
    if (
      a !== null &&
      typeof a === "object" &&
      !Array.isArray(a) &&
      b !== null &&
      typeof b === "object" &&
      !Array.isArray(b)
    ) {
      const keys = new Set([...Object.keys(a), ...Object.keys(b)]);
      for (const key of keys) {
        walk(
          (a as Record<string, unknown>)[key],
          (b as Record<string, unknown>)[key],
          path ? `${path}.${key}` : key,
        );
      }
      return;
    }
    paths.push(path || "(root)");
  };
  const pick = (config: CollabTemplateConfig) => ({
    scope: config.scope,
    type: config.type,
    fields: config.fields,
    states: config.states,
    edges: config.edges,
    gates: config.gates,
    acceptances: config.acceptances,
  });
  walk(pick(local), pick(server), "");
  return paths;
}

export function identityFor(
  userId: string | null | undefined,
  tenantId: string,
  workspaceId: string | null | undefined,
  projectId: string | null | undefined,
  permissionVersion: string | number | null | undefined,
  epoch: number,
): CollabIdentity {
  return {
    userId: userId || "anonymous",
    tenantId,
    workspaceId: workspaceId ?? null,
    projectId: projectId ?? null,
    permissionVersion: `${permissionVersion ?? ""}:${epoch}`,
  };
}
