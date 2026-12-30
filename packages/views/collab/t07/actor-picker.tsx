"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, ChevronDown, X as XIcon } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import type { Agent, MemberWithUser } from "@multica/core/types";
import type { Receiver, ReceiverKind } from "@multica/core/collab/t07/schema";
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

function ActorPickerOption({
  option,
  selected,
  onSelect,
}: {
  option: CollabActorOption;
  selected: boolean;
  onSelect: (option: CollabActorOption) => void;
}) {
  return (
    <button
      type="button"
      role="option"
      aria-selected={selected}
      aria-label={option.email ? `${option.name} ${option.email}` : option.name}
      onClick={() => onSelect(option)}
      className={cn(
        "flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-label transition-colors hover:bg-accent",
        selected && "bg-accent/60 font-medium",
      )}
    >
      <ActorBadge kind={option.kind} />
      <span className="min-w-0 flex-1">
        <span className="block truncate">{option.name}</span>
        {option.email ? (
          <span className="block truncate text-caption text-muted-foreground">
            {option.email}
          </span>
        ) : null}
      </span>
      {selected ? <Check className="size-3.5 shrink-0" /> : null}
    </button>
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
  const { people, agents, resolveActor, isLoading } = useCollabActorDirectory();
  const [open, setOpen] = React.useState(false);
  const [filter, setFilter] = React.useState("");

  const selectedId = value?.id ?? "";
  const resolved = value ? resolveActor(value.kind, value.id) : null;
  const selectedName = resolved?.name ?? value?.name ?? null;

  const normalized = filter.trim().toLowerCase();
  const matches = React.useCallback(
    (option: CollabActorOption) =>
      !normalized ||
      option.name.toLowerCase().includes(normalized) ||
      (option.email ?? "").toLowerCase().includes(normalized) ||
      option.id.toLowerCase().includes(normalized),
    [normalized],
  );
  const filteredPeople = people.filter(matches);
  const filteredAgents = agents.filter(matches);
  const hasMatches = filteredPeople.length > 0 || filteredAgents.length > 0;

  function commit(option: CollabActorOption) {
    onChange({
      kind: option.kind,
      id: option.id,
      name: option.name,
      email: option.email,
    });
    setOpen(false);
    setFilter("");
  }

  const trigger = (
    <button
      type="button"
      id={id}
      role="combobox"
      aria-label={ariaLabel}
      aria-expanded={open}
      aria-haspopup="listbox"
      disabled={disabled}
      className={cn(
        "flex h-[var(--button-height-default)] w-full min-w-0 items-center justify-between gap-2 rounded-input border border-input bg-background px-3 text-left text-body text-foreground transition-colors hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50",
      )}
    >
      {value?.id ? (
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          <ActorBadge kind={value.kind} />
          {selectedName ? (
            <span className="min-w-0 truncate">{selectedName}</span>
          ) : (
            <span className="min-w-0 break-all font-mono text-caption">{selectedId}</span>
          )}
        </span>
      ) : (
        <span className="min-w-0 flex-1 truncate text-muted-foreground">
          {placeholder ?? t(($) => $.actorPicker.placeholder)}
        </span>
      )}
      <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
    </button>
  );

  return (
    <div className={cn("flex min-w-0 items-center gap-1", className)}>
      <Popover
        open={open}
        onOpenChange={(next) => {
          if (disabled) return;
          setOpen(next);
          if (!next) setFilter("");
        }}
      >
        <PopoverTrigger render={trigger} />
        <PopoverContent align="start" className="w-80 max-w-[calc(100vw-2rem)] p-1">
          <Input
            autoFocus
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            placeholder={t(($) => $.actorPicker.searchPlaceholder)}
            aria-label={t(($) => $.actorPicker.searchPlaceholder)}
            disabled={disabled}
          />
          <div className="max-h-64 overflow-y-auto" role="listbox" aria-label={ariaLabel ?? placeholder ?? t(($) => $.actorPicker.placeholder)}>
            {isLoading && !hasMatches ? (
              <p className="px-2 py-3 text-caption text-muted-foreground">
                {t(($) => $.actorPicker.loading)}
              </p>
            ) : !hasMatches ? (
              <p className="px-2 py-3 text-caption text-muted-foreground">
                {t(($) => $.actorPicker.empty)}
              </p>
            ) : (
              <>
                {filteredPeople.length > 0 ? (
                  <section aria-label={t(($) => $.actorPicker.peopleGroup)}>
                    <p className="px-2 pb-1 pt-2 text-caption font-medium text-muted-foreground">
                      {t(($) => $.actorPicker.peopleGroup)}
                    </p>
                    {filteredPeople.map((option) => (
                      <ActorPickerOption
                        key={`user:${option.id}`}
                        option={option}
                        selected={value?.kind === "user" && selectedId === option.id}
                        onSelect={commit}
                      />
                    ))}
                  </section>
                ) : null}
                {filteredAgents.length > 0 ? (
                  <section aria-label={t(($) => $.actorPicker.agentsGroup)}>
                    <p className="px-2 pb-1 pt-2 text-caption font-medium text-muted-foreground">
                      {t(($) => $.actorPicker.agentsGroup)}
                    </p>
                    {filteredAgents.map((option) => (
                      <ActorPickerOption
                        key={`agent:${option.id}`}
                        option={option}
                        selected={value?.kind === "agent" && selectedId === option.id}
                        onSelect={commit}
                      />
                    ))}
                  </section>
                ) : null}
              </>
            )}
          </div>
        </PopoverContent>
      </Popover>
      {allowClear && value?.id && !disabled ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={t(($) => $.actorPicker.clear)}
          onClick={() => onChange(null)}
        >
          <XIcon />
        </Button>
      ) : null}
    </div>
  );
}
