import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabTemplateApi, type CollabUpdateOptions } from "./api";
import { collabAcceptanceApi } from "./acceptances-api";
import type {
  AcceptanceRecord,
  CollabAcceptanceCreateInput,
  CollabAcceptanceDecideInput,
} from "./acceptances";
import { collabGateApi } from "./gates-api";
import type {
  CollabGateReopenInput,
  CollabGateSubmitInput,
  CollabGateVoteInput,
  GateRecord,
} from "./gates";
import { collabKeys, type CollabIdentity } from "./queries";
import type { CollabScope, CollabTemplateConfig, CollabTemplateRecord } from "./schema";

export interface CreateCollabTemplateVariables {
  config: CollabTemplateConfig;
  idempotencyKey?: string;
}

export interface CreateDefaultCollabTemplateVariables {
  scope: CollabScope;
  idempotencyKey?: string;
}

export interface UpdateCollabTemplateVariables extends CollabUpdateOptions {
  id: string;
  config: CollabTemplateConfig;
}

export interface LifecycleCollabTemplateVariables extends CollabUpdateOptions {
  id: string;
}

function useCollabInvalidate(identity: CollabIdentity) {
  const qc = useQueryClient();
  return (record?: CollabTemplateRecord | null, scope?: CollabScope) => {
    if (record?.id && scope) {
      qc.setQueryData(collabKeys.template(identity, scope, record.id), record);
    }
    void qc.invalidateQueries({ queryKey: collabKeys.all() });
  };
}

export function useCreateCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  const invalidate = useCollabInvalidate(identity);
  return useMutation({
    mutationFn: (variables: CreateCollabTemplateVariables) =>
      collabTemplateApi.createTemplate(variables.config, {
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      const effectiveScope = record.scope.tenant_id ? record.scope : scope;
      qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
    },
    onSettled: () => invalidate(),
  });
}

export function useCreateDefaultCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  const invalidate = useCollabInvalidate(identity);
  return useMutation({
    mutationFn: (variables: CreateDefaultCollabTemplateVariables) =>
      collabTemplateApi.createDefaultTemplate(variables.scope, {
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      const effectiveScope = record.scope.tenant_id ? record.scope : scope;
      qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
    },
    onSettled: () => invalidate(),
  });
}

export function useUpdateCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  const invalidate = useCollabInvalidate(identity);
  return useMutation({
    mutationFn: (variables: UpdateCollabTemplateVariables) =>
      collabTemplateApi.updateTemplate(variables.id, variables.config, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      const effectiveScope = record.scope.tenant_id ? record.scope : scope;
      qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
    },
    onSettled: () => invalidate(),
  });
}

export function useActivateCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: LifecycleCollabTemplateVariables) =>
      collabTemplateApi.activateTemplate(variables.id, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      const effectiveScope = record.scope.tenant_id ? record.scope : scope;
      qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: collabKeys.all() });
    },
  });
}

export function useArchiveCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: LifecycleCollabTemplateVariables) =>
      collabTemplateApi.archiveTemplate(variables.id, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      if (record) {
        const effectiveScope = record.scope.tenant_id ? record.scope : scope;
        qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: collabKeys.all() });
    },
  });
}

export function useArchiveActiveCollabTemplate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: LifecycleCollabTemplateVariables) =>
      collabTemplateApi.archiveActiveTemplate(variables.id, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => {
      if (record) {
        const effectiveScope = record.scope.tenant_id ? record.scope : scope;
        qc.setQueryData(collabKeys.template(identity, effectiveScope, record.id), record);
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: collabKeys.all() });
    },
  });
}

function cacheGateRecord(
  qc: ReturnType<typeof useQueryClient>,
  identity: CollabIdentity,
  scope: CollabScope,
  record: GateRecord,
) {
  const effectiveScope = record.scope.tenant_id ? record.scope : scope;
  qc.setQueryData(collabKeys.gate(identity, effectiveScope, record.id), record);
  void qc.invalidateQueries({ queryKey: collabKeys.all() });
}

export interface SubmitCollabGateVariables {
  input: CollabGateSubmitInput;
  idempotencyKey?: string;
}

export interface VoteCollabGateVariables {
  id: string;
  input: CollabGateVoteInput;
  rev: number;
  idempotencyKey?: string;
}

export interface ReopenCollabGateVariables {
  id: string;
  input?: CollabGateReopenInput;
  rev: number;
  idempotencyKey?: string;
}

export function useSubmitCollabGate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: SubmitCollabGateVariables) =>
      collabGateApi.submitGate(variables.input, {
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => cacheGateRecord(qc, identity, scope, record),
  });
}

export function useVoteCollabGate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: VoteCollabGateVariables) =>
      collabGateApi.voteGate(variables.id, variables.input, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => cacheGateRecord(qc, identity, scope, record),
  });
}

export function useReopenCollabGate(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: ReopenCollabGateVariables) =>
      collabGateApi.reopenGate(variables.id, variables.input, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => cacheGateRecord(qc, identity, scope, record),
  });
}

function cacheAcceptanceRecord(
  qc: ReturnType<typeof useQueryClient>,
  identity: CollabIdentity,
  scope: CollabScope,
  record: AcceptanceRecord,
) {
  const effectiveScope = record.scope.tenant_id ? record.scope : scope;
  qc.setQueryData(collabKeys.acceptance(identity, effectiveScope, record.id), record);
  void qc.invalidateQueries({ queryKey: collabKeys.all() });
}

export interface CreateCollabAcceptanceVariables {
  input: CollabAcceptanceCreateInput;
  idempotencyKey?: string;
}

export interface DecideCollabAcceptanceVariables {
  id: string;
  input: CollabAcceptanceDecideInput;
  rev: number;
  idempotencyKey?: string;
}

export function useCreateCollabAcceptance(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: CreateCollabAcceptanceVariables) =>
      collabAcceptanceApi.createAcceptance(variables.input, {
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => cacheAcceptanceRecord(qc, identity, scope, record),
  });
}

export function useDecideCollabAcceptance(identity: CollabIdentity, scope: CollabScope) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (variables: DecideCollabAcceptanceVariables) =>
      collabAcceptanceApi.decideAcceptance(variables.id, variables.input, {
        rev: variables.rev,
        idempotencyKey: variables.idempotencyKey,
      }),
    onSuccess: (record) => cacheAcceptanceRecord(qc, identity, scope, record),
  });
}
