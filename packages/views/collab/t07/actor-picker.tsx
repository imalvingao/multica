"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import type { Agent, MemberWithUser } from "@multica/core/types";
import type { Receiver, ReceiverKind } from "@multica/core/collab/t07/schema";
import {
  exactPickerId,
  loadPickerPage,
  type PickerLoadInput,
  type PickerOption,
  type PickerPage,
} from "@multica/core/collab/pickers";
import { EntityPicker } from "../pickers";
import { pickerSourceFingerprint } from "../pickers/fingerprint";
import { useT } from "../../i18n";

const EMPTY_MEMBERS: MemberWithUser[] = [];
const EMPTY_AGENTS: Agent[] = [];

export interface CollabActorOption {
  kind: ReceiverKind;
  id: string;
  name: string;
  email: string | null;
}

export interface ResolvedActor {
  kind: ReceiverKind;
  name: string;
  email: string | null;
}

/**
 * Resolve collaborator and agent IDs to display names from the workspace
 * directories. Queries are enabled only when a workspace is selected.
 */
export function useCollabActorDirectory() {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const membersQuery = useQuery({
    ...memberListOptions(wsId),
    enabled: wsId.length > 0,
  });
  const agentsQuery = useQuery({
    ...agentListOptions(wsId),
    enabled: wsId.length > 0,
  });
  const members = membersQuery.data ?? EMPTY_MEMBERS;
  const agents = agentsQuery.data ?? EMPTY_AGENTS;

  const memberByUserId = React.useMemo(
    () => new Map(members.map((member) => [member.user_id, member])),
    [members],
  );
  const agentById = React.useMemo(
    () => new Map(agents.map((agent) => [agent.id, agent])),
    [agents],
  );

  const people = React.useMemo<CollabActorOption[]>(
    () =>
      members.map((member) => ({
        kind: "user",
        id: member.user_id,
        name: member.name || member.email || member.user_id,
        email: member.email || null,
      })),
    [members],
  );
  const agentOptions = React.useMemo<CollabActorOption[]>(
    () =>
      agents
        .filter((agent) => !agent.archived_at)
        .map((agent) => ({
          kind: "agent",
          id: agent.id,
          name: agent.name || agent.id,
          email: null,
        })),
    [agents],
  );

  const resolveActor = React.useCallback(
    (kind: ReceiverKind, id: string): ResolvedActor | null => {
      if (!id) return null;
      if (kind === "agent") {
        const agent = agentById.get(id);
        if (!agent?.name) return null;
        return { kind: "agent", name: agent.name, email: null };
      }
      const member = memberByUserId.get(id);
      const name = member?.name || member?.email;
      if (!name) return null;
      return { kind: "user", name, email: member?.email || null };
    },
    [agentById, memberByUserId],
  );

  const resolveAnyActor = React.useCallback(
    (id: string): ResolvedActor | null => {
      if (!id) return null;
      return resolveActor("user", id) ?? resolveActor("agent", id);
    },
    [resolveActor],
  );

  return {
    people,
    agents: agentOptions,
    resolveActor,
    resolveAnyActor,
    isLoading: membersQuery.isLoading || agentsQuery.isLoading,
  };
}

export function ActorBadge({ kind }: { kind: ReceiverKind }) {
  const { t } = useT("collab_t07");
  return (
    <Badge variant={kind === "agent" ? "category" : "neutral"}>
      {kind === "agent" ? t(($) => $.ownerKind.agent) : t(($) => $.ownerKind.user)}
    </Badge>
  );
}

export function ActorPicker({
  id,
  value,
  onChange,
  disabled = false,
  allowClear = false,
  placeholder,
  className,
  "aria-label": ariaLabel,
}: {
  id?: string;
  value: Receiver | null;
  onChange: (next: Receiver | null) => void;
  disabled?: boolean;
  allowClear?: boolean;
  placeholder?: string;
  className?: string;
  "aria-label"?: string;
}) {
  const { t } = useT("collab_t07");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const { people, agents, isLoading } = useCollabActorDirectory();
  const directory = React.useMemo<CollabActorOption[]>(
    () => [...people, ...agents],
    [people, agents],
  );

  const toOption = React.useCallback(
    (actor: CollabActorOption): PickerOption => ({
      kind: actor.kind,
      id: actor.id,
      label: actor.name,
      ...(actor.email ? { hint: actor.email } : {}),
    }),
    [],
  );

  const load = React.useCallback(
    async (input: PickerLoadInput): Promise<PickerPage> => {
      if (input.signal?.aborted) {
        throw new DOMException("Aborted", "AbortError");
      }
      const exact = exactPickerId(input.q);
      const query = (input.q ?? "").trim().toLowerCase();
      const matched = directory.filter((actor) => {
        if (exact) return actor.id.toLowerCase() === exact;
        if (!query) return true;
        return (
          actor.name.toLowerCase().includes(query) ||
          (actor.email ?? "").toLowerCase().includes(query) ||
          actor.id.toLowerCase().includes(query)
        );
      });
      const offset = Number.parseInt((input.cursor ?? "").replace(/^actor:/, ""), 10) || 0;
      const limit = input.limit ?? 20;
      const page = matched.slice(offset, offset + limit);
      const next = offset + page.length;
      return {
        items: page.map(toOption),
        nextCursor: next < matched.length ? `actor:${next}` : null,
      };
    },
    [directory, toOption],
  );

  const resolve = React.useCallback(
    async (
      selectedId: string,
      _input: PickerLoadInput,
      selection: { kind: string },
    ): Promise<PickerOption | null> => {
      const wantedKind: ReceiverKind = selection.kind === "agent" ? "agent" : "user";
      const lower = selectedId.toLowerCase();
      const local = directory.find(
        (actor) => actor.id.toLowerCase() === lower && actor.kind === wantedKind,
      );
      if (local) return toOption(local);
      if (!wsId) return null;
      const order: ReceiverKind[] = [wantedKind, wantedKind === "user" ? "agent" : "user"];
      for (const kind of order) {
        try {
          const page = await loadPickerPage(kind, {
            workspaceId: wsId,
            q: selectedId,
            limit: 50,
            signal: _input.signal,
          });
          const found = page.items.find((item) => item.id.toLowerCase() === lower);
          if (found) return found;
        } catch {
          // Fall through to the next directory; an unresolved id stays visible as unavailable.
        }
      }
      return null;
    },
    [directory, toOption, wsId],
  );

  return (
    <div className={className}>
      <EntityPicker
        id={id}
        kind="user"
        workspaceId={wsId}
        value={
          value?.id
            ? {
                kind: value.kind,
                id: value.id,
                ...(value.name ? { label: value.name } : {}),
                ...(value.email ? { hint: value.email } : {}),
              }
            : null
        }
        onChange={(next) => {
          if (!next || Array.isArray(next)) {
            onChange(null);
            return;
          }
          onChange({
            kind: next.kind === "agent" ? "agent" : "user",
            id: next.id,
            name: next.label ?? null,
            email: next.hint ?? null,
          });
        }}
        load={load}
        resolve={resolve}
        cacheKey={pickerSourceFingerprint(`actors:${isLoading ? "loading" : "ready"}`, directory)}
        disabled={disabled}
        clearable={allowClear}
        placeholder={placeholder ?? t(($) => $.actorPicker.placeholder)}
        aria-label={ariaLabel ?? placeholder ?? t(($) => $.actorPicker.placeholder)}
      />
    </div>
  );
}
