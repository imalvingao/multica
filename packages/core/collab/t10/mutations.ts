import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabApi } from "./api";
import {
  createHandover,
  createIdempotencyKey,
  decideHandover,
  type HandoverEnvelope,
  type HandoverScope,
} from "./api";
import { applyDecisionToHandover } from "./logic";
import { handoverKeys } from "./queries";
import type { HandoverAction, ReceiverKind, SubjectRef } from "./schema";
import { collabKeys } from "./queries";
import type {
  CollabScope,
  CreateNoteInput,
  CreateRequirementInput,
  CreateReviewInput,
  TransitionInput,
} from "./types";

function useInvalidateCollab() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: collabKeys.all() });
}

export function useCreateRequirement() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      input: CreateRequirementInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.createRequirement(vars.input, {
        idempotencyKey: vars.idempotencyKey,
        tenantId: vars.tenantId,
        signal: vars.signal,
      }),
    onSuccess: () => invalidate(),
  });
}

export function useTransitionRequirement() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      id: string;
      rev: number;
      input: TransitionInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.transitionRequirement(vars.id, vars.rev, vars.input, {
        idempotencyKey: vars.idempotencyKey,
        tenantId: vars.tenantId,
        signal: vars.signal,
      }),
    onSuccess: () => invalidate(),
  });
}

export function useCreateNote() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      requirementId: string;
      requirementRev: number;
      input: CreateNoteInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.createNote(vars.requirementId, vars.requirementRev, vars.input, {
        idempotencyKey: vars.idempotencyKey,
        tenantId: vars.tenantId,
        signal: vars.signal,
      }),
    onSettled: () => invalidate(),
  });
}

export function useUploadAttachment() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      file: Blob & { name?: string };
      scope: CollabScope;
      requirementId: string;
      noteId?: string;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.uploadAttachment(
        vars.file,
        {
          scope: vars.scope,
          requirement_id: vars.requirementId,
          note_id: vars.noteId,
        },
        {
          idempotencyKey: vars.idempotencyKey,
          tenantId: vars.tenantId,
          signal: vars.signal,
        },
      ),
    onSettled: () => invalidate(),
  });
}

export function useCreateReview() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      requirementId: string;
      requirementRev: number;
      input: CreateReviewInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.createReview(
        vars.requirementId,
        vars.requirementRev,
        vars.input,
        {
          idempotencyKey: vars.idempotencyKey,
          tenantId: vars.tenantId,
          signal: vars.signal,
        },
      ),
    onSettled: () => invalidate(),
  });
}

export interface CreateHandoverVariables {
  subject: SubjectRef;
  to_state: string;
  receivers: { kind: ReceiverKind; id: string }[];
  comment?: string;
  /** Reused across retries of one user intent; generated per attempt otherwise. */
  idempotencyKey?: string;
}

export interface DecideHandoverVariables {
  id: string;
  rev: number;
  action: HandoverAction;
  reason?: string;
  idempotencyKey?: string;
}

export function useCreateHandover(scope: HandoverScope) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (variables: CreateHandoverVariables) =>
      createHandover({
        scope,
        subject: variables.subject,
        to_state: variables.to_state,
        receivers: variables.receivers,
        comment: variables.comment,
        idempotencyKey: variables.idempotencyKey ?? createIdempotencyKey(),
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: handoverKeys.all(scope),
      });
    },
  });
}

export function useDecideHandover(scope: HandoverScope) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (variables: DecideHandoverVariables) =>
      decideHandover({
        id: variables.id,
        rev: variables.rev,
        action: variables.action,
        reason: variables.reason,
        idempotencyKey: variables.idempotencyKey ?? createIdempotencyKey(),
      }),
    onSuccess: async (result, variables) => {
      const detailKey = handoverKeys.detail(scope, variables.id);
      queryClient.setQueryData<HandoverEnvelope | undefined>(detailKey, (prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          handover: applyDecisionToHandover(
            prev.handover,
            result.decision,
            variables.reason,
          ),
          allowed_actions: result.allowed_actions,
          trace_id: result.trace_id,
        };
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: detailKey }),
        queryClient.invalidateQueries({
          queryKey: handoverKeys.listPrefix(scope),
        }),
      ]);
    },
  });
}
