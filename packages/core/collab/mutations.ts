import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  createHandover,
  createIdempotencyKey,
  decideHandover,
  type HandoverEnvelope,
  type HandoverScope,
} from "./api";
import { applyDecisionToHandover } from "./logic";
import { handoverKeys } from "./queries";
import type {
  HandoverAction,
  ReceiverKind,
  SubjectRef,
} from "./schema";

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
