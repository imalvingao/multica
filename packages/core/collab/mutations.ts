import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { CollabClient } from "./api";
import { collabKeys, collabScopeKey } from "./queries";
import type {
  CollabScope,
  CollabScopeQuery,
  CreateEpicInput,
  CreateSolutionInput,
  UpdateEpicInput,
} from "./types";

/**
 * Collab mutations. Cache invalidation follows the contract's reference
 * rules: activating a version can make story references stale, so both the
 * solutions and the stories of the epic are refreshed.
 */
export function useCollabMutations(client: CollabClient, scope: CollabScopeQuery) {
  const qc = useQueryClient();
  const keys = collabKeys(collabScopeKey(scope));

  const invalidateEpic = (epicId: string) => {
    void qc.invalidateQueries({ queryKey: keys.epic(epicId) });
    void qc.invalidateQueries({ queryKey: keys.epics() });
  };

  const createEpic = useMutation({
    mutationFn: (input: CreateEpicInput) => client.createEpic(input),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: keys.epics() });
    },
  });

  const updateEpic = useMutation({
    mutationFn: (input: { id: string; rev: number; patch: UpdateEpicInput }) =>
      client.updateEpic(input.id, input.rev, input.patch),
    onSettled: (_data, _err, input) => {
      invalidateEpic(input.id);
    },
  });

  const archiveEpic = useMutation({
    mutationFn: (input: { id: string; rev: number }) => client.archiveEpic(input.id, input.rev),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: keys.epics() });
    },
  });

  const createSolution = useMutation({
    mutationFn: (input: CreateSolutionInput) => client.createSolution(input),
    onSettled: (_data, _err, input) => {
      void qc.invalidateQueries({ queryKey: keys.epicSolutions(input.epic) });
      void qc.invalidateQueries({ queryKey: keys.epicStories(input.epic) });
    },
  });

  const activateSolution = useMutation({
    mutationFn: (input: { id: string; rev: number; reason: string; epicId: string }) =>
      client.activateSolution(input.id, input.rev, input.reason),
    onSettled: (_data, _err, input) => {
      void qc.invalidateQueries({ queryKey: keys.epicSolutions(input.epicId) });
      void qc.invalidateQueries({ queryKey: keys.epicStories(input.epicId) });
      invalidateEpic(input.epicId);
    },
  });

  const archiveSolution = useMutation({
    mutationFn: (input: { id: string; rev: number; epicId: string }) =>
      client.archiveSolution(input.id, input.rev),
    onSettled: (_data, _err, input) => {
      void qc.invalidateQueries({ queryKey: keys.epicSolutions(input.epicId) });
    },
  });

  return {
    createEpic,
    updateEpic,
    archiveEpic,
    createSolution,
    activateSolution,
    archiveSolution,
  };
}

/** Scope body sent on writes. Workspace scope is the page's default. */
export function workspaceScope(workspaceId: string, tenantId?: string | null): CollabScope {
  return {
    kind: "workspace",
    ...(tenantId ? { tenant_id: tenantId } : {}),
    workspace_id: workspaceId,
  };
}
