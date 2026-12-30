import { splitSyncStatusKey, type SplitSyncStatusKey } from "@multica/core/collab/split";
import type { useT } from "../../i18n";

export type SplitTranslate = ReturnType<typeof useT<"collab_split">>["t"];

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
