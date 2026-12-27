// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildScope,
  isScopeChangeLocked,
  scopeCovers,
  scopeKey,
  scopeQueryParams,
  validateScope,
} from "./scope";

const T = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const W = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const P = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const T2 = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";

describe("collab scope helpers", () => {
  it("accepts each valid scope kind", () => {
    expect(validateScope({ kind: "tenant", tenant_id: T })).toBeNull();
    expect(validateScope({ kind: "workspace", tenant_id: T, workspace_id: W })).toBeNull();
    expect(validateScope({ kind: "project", tenant_id: T, workspace_id: W, project_id: P })).toBeNull();
  });

  it("rejects missing and unexpected ids per kind", () => {
    expect(validateScope(null)).toBe("scope_required");
    expect(validateScope({ kind: "tenant", tenant_id: "not-a-uuid" })).toBe("tenant_required");
    expect(validateScope({ kind: "tenant", tenant_id: T, workspace_id: W })).toBe("unexpected_field");
    expect(validateScope({ kind: "workspace", tenant_id: T })).toBe("workspace_required");
    expect(validateScope({ kind: "workspace", tenant_id: T, workspace_id: W, project_id: P })).toBe("unexpected_field");
    expect(validateScope({ kind: "project", tenant_id: T, workspace_id: W })).toBe("project_required");
  });

  it("computes containment", () => {
    const tenant = { kind: "tenant" as const, tenant_id: T };
    const workspace = { kind: "workspace" as const, tenant_id: T, workspace_id: W };
    const project = { kind: "project" as const, tenant_id: T, workspace_id: W, project_id: P };
    const otherTenant = { kind: "tenant" as const, tenant_id: T2 };
    expect(scopeCovers(tenant, workspace)).toBe(true);
    expect(scopeCovers(tenant, project)).toBe(true);
    expect(scopeCovers(workspace, project)).toBe(true);
    expect(scopeCovers(project, workspace)).toBe(false);
    expect(scopeCovers(workspace, tenant)).toBe(false);
    expect(scopeCovers(otherTenant, tenant)).toBe(false);
  });

  it("serializes list query parameters with only the ids the kind carries", () => {
    expect(scopeQueryParams({ kind: "tenant", tenant_id: T })).toEqual({
      scope_kind: "tenant",
      tenant_id: T,
    });
    expect(scopeQueryParams({ kind: "project", tenant_id: T, workspace_id: W, project_id: P })).toEqual({
      scope_kind: "project",
      tenant_id: T,
      workspace_id: W,
      project_id: P,
    });
  });

  it("builds scopes from context and returns null when ids are missing", () => {
    expect(buildScope("tenant", T)).toEqual({ kind: "tenant", tenant_id: T });
    expect(buildScope("workspace", T, W)).toEqual({ kind: "workspace", tenant_id: T, workspace_id: W });
    expect(buildScope("project", T, W, P)).toEqual({
      kind: "project",
      tenant_id: T,
      workspace_id: W,
      project_id: P,
    });
    expect(buildScope("workspace", T, null)).toBeNull();
    expect(buildScope("project", T, W, null)).toBeNull();
    expect(buildScope("tenant", "")).toBeNull();
    expect(scopeKey({ kind: "tenant", tenant_id: T })).not.toBe(scopeKey(null));
  });

  it("locks scope changes after sync", () => {
    expect(isScopeChangeLocked({ synced_at: null })).toBe(false);
    expect(isScopeChangeLocked({ synced_at: "2026-12-27T10:00:00Z" })).toBe(true);
  });
});
