import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  BindingEnvelopeSchema,
  BindingListSchema,
  COLLAB_BASE_PATH,
  OrgEnvelopeSchema,
  OrgListSchema,
  OrgMemberEnvelopeSchema,
  OrgMemberListSchema,
  NominationEnvelopeSchema,
  RequirementEnvelopeSchema,
  ResolveEnvelopeSchema,
  buildCollabScope,
  collabScopeQuery,
  emptyBindingResource,
  emptyMemberResource,
  emptyNominationResource,
  emptyOrgResource,
  emptyRequirementResource,
  emptyResolveResource,
  type CollabBinding,
  type CollabBindingInput,
  type CollabBindingPatch,
  type CollabListParams,
  type CollabListResult,
  type CollabNomination,
  type CollabOrg,
  type CollabOrgInput,
  type CollabOrgMember,
  type CollabOrgMemberInput,
  type CollabOrgMemberPatch,
  type CollabOrgPatch,
  type CollabRequirement,
  type CollabResolveInput,
  type CollabResolveResult,
  type CollabResource,
  type CollabWriteOptions,
} from "./schema";

export { COLLAB_BASE_PATH };

/** Generates an opaque `Idempotency-Key` (1-255 chars) for a collab write. */
export function newCollabIdempotencyKey(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    try {
      return cryptoObj.randomUUID();
    } catch {
      // Fall through to the non-crypto fallback below.
    }
  }
  return `collab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

function withQuery(path: string, params?: Record<string, string | number | null | undefined>): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const qs = search.toString();
  return qs ? `${path}?${qs}` : path;
}

function listQuery(params?: CollabListParams): Record<string, string | number | undefined> {
  const query: Record<string, string | number | undefined> = collabScopeQuery(params?.scope);
  if (params?.cursor) query.cursor = params.cursor;
  if (typeof params?.limit === "number") query.limit = params.limit;
  if (params?.state) query.state = params.state;
  if (params?.role?.trim()) query.role = params.role.trim();
  if (params?.org?.trim()) query.org = params.org.trim();
  return query;
}

function writeHeaders(rev: number | null | undefined, options?: CollabWriteOptions): Record<string, string> {
  const headers: Record<string, string> = {
    "Idempotency-Key": options?.idempotencyKey || newCollabIdempotencyKey(),
  };
  if (rev !== null && rev !== undefined) headers["If-Match"] = String(rev);
  return headers;
}

function parseEnvelope<T>(
  raw: unknown,
  schema: Parameters<typeof parseWithFallback>[1],
  fallback: T,
  endpoint: string,
): T {
  return parseWithFallback<T>(raw, schema, fallback, { endpoint });
}

function compactBody(fields: Record<string, unknown>): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(fields)) {
    if (value !== undefined) body[key] = value;
  }
  return body;
}

function jsonBody(body: Record<string, unknown>): string {
  return JSON.stringify(body);
}

const orgsPath = `${COLLAB_BASE_PATH}/orgs`;
const bindingsPath = `${COLLAB_BASE_PATH}/bindings`;
const resolvePath = `${COLLAB_BASE_PATH}/resolve`;
const requirementsPath = `${COLLAB_BASE_PATH}/requirements`;

export const collabApi = {
  async listOrgs(params?: CollabListParams): Promise<CollabListResult<CollabOrg>> {
    const raw = await api.request(withQuery(orgsPath, listQuery(params)));
    return parseEnvelope(
      raw,
      OrgListSchema,
      { items: [], next_cursor: null, trace_id: "" },
      "GET /api/collab/v1/orgs",
    );
  },

  async getOrg(id: string): Promise<CollabResource<CollabOrg>> {
    const raw = await api.request(`${orgsPath}/${encodeURIComponent(id)}`);
    return parseEnvelope(
      raw,
      OrgEnvelopeSchema,
      emptyOrgResource(id),
      "GET /api/collab/v1/orgs/{id}",
    );
  },

  async createOrg(input: CollabOrgInput, options?: CollabWriteOptions): Promise<CollabResource<CollabOrg>> {
    const raw = await api.request(orgsPath, {
      method: "POST",
      headers: writeHeaders(null, options),
      body: jsonBody({ name: input.name.trim(), scope: buildCollabScope(input.scope) }),
    });
    return parseEnvelope(raw, OrgEnvelopeSchema, emptyOrgResource(), "POST /api/collab/v1/orgs");
  },

  async updateOrg(
    id: string,
    rev: number,
    patch: CollabOrgPatch,
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabOrg>> {
    const body = compactBody({ name: patch.name === undefined ? undefined : patch.name.trim() });
    const raw = await api.request(`${orgsPath}/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: writeHeaders(rev, options),
      body: jsonBody(body),
    });
    return parseEnvelope(raw, OrgEnvelopeSchema, emptyOrgResource(id), "PATCH /api/collab/v1/orgs/{id}");
  },

  async archiveOrg(id: string, rev: number, options?: CollabWriteOptions): Promise<void> {
    await api.request(`${orgsPath}/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: writeHeaders(rev, options),
    });
  },

  async listMembers(orgId: string, params?: CollabListParams): Promise<CollabListResult<CollabOrgMember>> {
    const raw = await api.request(withQuery(`${orgsPath}/${encodeURIComponent(orgId)}/members`, listQuery(params)));
    return parseEnvelope(
      raw,
      OrgMemberListSchema,
      { items: [], next_cursor: null, trace_id: "" },
      "GET /api/collab/v1/orgs/{id}/members",
    );
  },

  async addMember(
    orgId: string,
    rev: number,
    input: CollabOrgMemberInput,
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabOrgMember>> {
    const raw = await api.request(`${orgsPath}/${encodeURIComponent(orgId)}/members`, {
      method: "POST",
      headers: writeHeaders(rev, options),
      body: jsonBody({
        user: input.user,
        role: input.role.trim(),
        rank: input.rank ?? 0,
        primary: input.primary ?? false,
      }),
    });
    return parseEnvelope(
      raw,
      OrgMemberEnvelopeSchema,
      emptyMemberResource(),
      "POST /api/collab/v1/orgs/{id}/members",
    );
  },

  async updateMember(
    orgId: string,
    userId: string,
    rev: number,
    patch: CollabOrgMemberPatch,
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabOrgMember>> {
    // A person may hold multiple roles in one organization. The contract
    // selects the membership row with the `role` query parameter; the body
    // carries only the mutable rank/primary fields.
    const roleQuery = withQuery("", { role: patch.role?.trim() || undefined });
    const body = compactBody({
      rank: patch.rank,
      primary: patch.primary,
    });
    const raw = await api.request(
      `${orgsPath}/${encodeURIComponent(orgId)}/members/${encodeURIComponent(userId)}${roleQuery}`,
      {
        method: "PATCH",
        headers: writeHeaders(rev, options),
        body: jsonBody(body),
      },
    );
    return parseEnvelope(
      raw,
      OrgMemberEnvelopeSchema,
      emptyMemberResource(),
      "PATCH /api/collab/v1/orgs/{id}/members/{user_id}",
    );
  },

  async removeMember(
    orgId: string,
    userId: string,
    rev: number,
    role?: string,
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabOrg>> {
    const roleQuery = withQuery("", { role: role?.trim() || undefined });
    const raw = await api.request(
      `${orgsPath}/${encodeURIComponent(orgId)}/members/${encodeURIComponent(userId)}${roleQuery}`,
      {
        method: "DELETE",
        headers: writeHeaders(rev, options),
      },
    );
    return parseEnvelope(
      raw,
      OrgEnvelopeSchema,
      emptyOrgResource(orgId),
      "DELETE /api/collab/v1/orgs/{id}/members/{user_id}",
    );
  },

  async listBindings(params?: CollabListParams): Promise<CollabListResult<CollabBinding>> {
    const raw = await api.request(withQuery(bindingsPath, listQuery(params)));
    return parseEnvelope(
      raw,
      BindingListSchema,
      { items: [], next_cursor: null, trace_id: "" },
      "GET /api/collab/v1/bindings",
    );
  },

  async getBinding(id: string): Promise<CollabResource<CollabBinding>> {
    const raw = await api.request(`${bindingsPath}/${encodeURIComponent(id)}`);
    return parseEnvelope(
      raw,
      BindingEnvelopeSchema,
      emptyBindingResource(id),
      "GET /api/collab/v1/bindings/{id}",
    );
  },

  async createBinding(input: CollabBindingInput, options?: CollabWriteOptions): Promise<CollabResource<CollabBinding>> {
    const raw = await api.request(bindingsPath, {
      method: "POST",
      headers: writeHeaders(null, options),
      body: jsonBody({
        scope: buildCollabScope(input.scope),
        org: input.org,
        role: input.role.trim(),
        mode: input.mode,
      }),
    });
    return parseEnvelope(raw, BindingEnvelopeSchema, emptyBindingResource(), "POST /api/collab/v1/bindings");
  },

  async updateBinding(
    id: string,
    rev: number,
    patch: CollabBindingPatch,
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabBinding>> {
    const body = compactBody({
      role: patch.role === undefined ? undefined : patch.role.trim(),
      mode: patch.mode,
    });
    const raw = await api.request(`${bindingsPath}/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: writeHeaders(rev, options),
      body: jsonBody(body),
    });
    return parseEnvelope(raw, BindingEnvelopeSchema, emptyBindingResource(id), "PATCH /api/collab/v1/bindings/{id}");
  },

  async archiveBinding(id: string, rev: number, options?: CollabWriteOptions): Promise<void> {
    await api.request(`${bindingsPath}/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: writeHeaders(rev, options),
    });
  },

  async resolveRole(input: CollabResolveInput): Promise<CollabResource<CollabResolveResult>> {
    // Read-only POST: no Idempotency-Key and no If-Match, per the T-00b contract.
    const raw = await api.request(resolvePath, {
      method: "POST",
      body: jsonBody({
        scope: buildCollabScope(input.scope),
        req: input.req,
        stage: input.stage.trim(),
        role: input.role.trim(),
        executors: input.executors ?? [],
      }),
    });
    return parseEnvelope(raw, ResolveEnvelopeSchema, emptyResolveResource(), "POST /api/collab/v1/resolve");
  },

  async getRequirement(id: string): Promise<CollabResource<CollabRequirement>> {
    const raw = await api.request(`${requirementsPath}/${encodeURIComponent(id)}`);
    return parseEnvelope(
      raw,
      RequirementEnvelopeSchema,
      emptyRequirementResource(id),
      "GET /api/collab/v1/requirements/{id}",
    );
  },

  async getNomination(requirementId: string, role: string): Promise<CollabResource<CollabNomination>> {
    const raw = await api.request(
      `${requirementsPath}/${encodeURIComponent(requirementId)}/nominations/${encodeURIComponent(role.trim())}`,
    );
    return parseEnvelope(
      raw,
      NominationEnvelopeSchema,
      emptyNominationResource(role.trim()),
      "GET /api/collab/v1/requirements/{id}/nominations/{role}",
    );
  },

  async putNomination(
    requirementId: string,
    role: string,
    rev: number,
    users: string[],
    options?: CollabWriteOptions,
  ): Promise<CollabResource<CollabNomination>> {
    const trimmed = role.trim();
    const raw = await api.request(
      `${requirementsPath}/${encodeURIComponent(requirementId)}/nominations/${encodeURIComponent(trimmed)}`,
      {
        method: "PUT",
        headers: writeHeaders(rev, options),
        body: jsonBody({ users: [...users] }),
      },
    );
    return parseEnvelope(
      raw,
      NominationEnvelopeSchema,
      emptyNominationResource(trimmed),
      "PUT /api/collab/v1/requirements/{id}/nominations/{role}",
    );
  },
};

export type CollabApi = typeof collabApi;
