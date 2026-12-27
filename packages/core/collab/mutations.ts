import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabTemplateApi, type CollabUpdateOptions } from "./api";
import { collabKeys, type CollabIdentity } from "./queries";
import type { CollabScope, CollabTemplateConfig, CollabTemplateRecord } from "./schema";

export interface CreateCollabTemplateVariables {
  config: CollabTemplateConfig;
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
