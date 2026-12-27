import { useMutation, useQueryClient } from "@tanstack/react-query";
import { collabApi } from "./api";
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
    onSettled: () => invalidate(),
  });
}

export function useCreateNote() {
  const invalidate = useInvalidateCollab();
  return useMutation({
    mutationFn: (vars: {
      requirementId: string;
      input: CreateNoteInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.createNote(vars.requirementId, vars.input, {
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
      requirementId?: string;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.uploadAttachment(
        vars.file,
        { scope: vars.scope, requirement_id: vars.requirementId },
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
      input: CreateReviewInput;
      idempotencyKey?: string;
      tenantId?: string | null;
      signal?: AbortSignal;
    }) =>
      collabApi.createReview(vars.requirementId, vars.input, {
        idempotencyKey: vars.idempotencyKey,
        tenantId: vars.tenantId,
        signal: vars.signal,
      }),
    onSettled: () => invalidate(),
  });
}
