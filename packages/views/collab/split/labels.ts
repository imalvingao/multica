import {
  splitPolicyDevStatuses,
  splitSyncStatusKey,
  type SplitSyncStatusKey,
} from "@multica/core/collab/split";
import type { BadgeProps } from "@multica/ui/components/ui/badge";
import type { useT } from "../../i18n";

export type SplitTranslation = ReturnType<typeof useT<"collab_split">>;
export type SplitTranslate = SplitTranslation["t"];

/** Localized label for story, epic and development-status tokens. */
export function splitStateLabel(t: SplitTranslate, state: string | null | undefined): string {
  const value = (state ?? "").trim();
  switch (value) {
    case "draft":
      return t(($) => $.state.draft);
    case "todo":
      return t(($) => $.state.todo);
    case "in_progress":
      return t(($) => $.state.in_progress);
    case "pending":
      return t(($) => $.state.pending);
    case "active":
      return t(($) => $.state.active);
    case "blocked":
      return t(($) => $.state.blocked);
    case "done":
      return t(($) => $.state.done);
    default:
      return value || "—";
  }
}

export function splitNodeKindLabel(t: SplitTranslate, kind: string | null | undefined): string {
  const value = (kind ?? "").trim();
  switch (value) {
    case "requirement":
      return t(($) => $.node.requirement);
    case "epic":
      return t(($) => $.node.epic);
    case "story":
      return t(($) => $.node.story);
    case "issue":
      return t(($) => $.node.issue);
    case "sub_issue":
      return t(($) => $.node.sub_issue);
    case "run":
      return t(($) => $.node.run);
    default:
      return value || "—";
  }
}

export function splitSyncStatusLabel(
  t: SplitTranslate,
  status: string | null | undefined,
): string {
  const key = splitSyncStatusKey(status);
  switch (key) {
    case "synced":
      return t(($) => $.sync.synced);
    case "pending":
      return t(($) => $.sync.pending);
    case "failed":
      return t(($) => $.sync.failed);
    case "disabled":
      return t(($) => $.sync.disabled);
    default:
      return t(($) => $.sync.unknown);
  }
}

export function splitSyncStatusKeyOrUnknown(
  status: string | null | undefined,
): SplitSyncStatusKey | "unknown" {
  return splitSyncStatusKey(status) ?? "unknown";
}

type BadgeVariant = NonNullable<BadgeProps["variant"]>;

const DEV_STATUS_VARIANTS: Record<string, BadgeVariant> = {
  pending: "neutral",
  in_progress: "info",
  active: "info",
  blocked: "warning",
  done: "success",
};

const SYNC_STATUS_VARIANTS: Record<string, BadgeVariant> = {
  synced: "success",
  pending: "info",
  failed: "destructive",
  disabled: "neutral",
  unknown: "neutral",
};

/** Development-status value label; unknown values are shown verbatim. */
export function splitDevStatusLabel(
  t: SplitTranslate,
  value: string | null | undefined,
): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  if ((splitPolicyDevStatuses() as readonly string[]).includes(trimmed)) {
    return splitStateLabel(t, trimmed);
  }
  return trimmed;
}

export function splitDevStatusVariant(value: string | null | undefined): BadgeVariant {
  return DEV_STATUS_VARIANTS[(value ?? "").trim()] ?? "neutral";
}

export function splitSyncVariant(status: string | null | undefined): BadgeVariant {
  return SYNC_STATUS_VARIANTS[splitSyncStatusKeyOrUnknown(status)] ?? "neutral";
}
