import type { Release, ReleaseKind } from "@multica/core/collab/t07";
import {
  exactPickerId,
  loadPickerPage,
  resolvePickerOption,
  type PickerLoadInput,
  type PickerOption,
  type PickerPage,
  type PickerScope,
} from "@multica/core/collab/pickers";
import type { CollabT } from "./common";

/** Human-readable release option label shared by parent pickers and summaries. */
export function releaseOptionLabel(release: Pick<Release, "number" | "name">): string {
  return release.name ? `${release.number} — ${release.name}` : release.number;
}

/** Convert a release row into a shared picker option. */
export function releaseParentPickerOption(
  release: Pick<Release, "id" | "number" | "name">,
): PickerOption {
  return {
    kind: "release",
    id: release.id,
    label: releaseOptionLabel(release),
  };
}

/**
 * Parent picker loader. The scope-scoped parent list prefetch is used for the
 * first candidate page (empty query); typed searches and overflow page through
 * the shared release picker endpoint so pagination stays available.
 */
export async function loadReleaseParentPage(
  options: Array<Pick<Release, "id" | "number" | "name">>,
  input: PickerLoadInput,
): Promise<PickerPage> {
  const exact = exactPickerId(input.q);
  const query = (input.q ?? "").trim().toLowerCase();
  if (!query && options.length > 0) {
    const offset = Number.parseInt((input.cursor ?? "").replace(/^rp:/, ""), 10) || 0;
    const limit = input.limit ?? 20;
    const page = options.slice(offset, offset + limit);
    const next = offset + page.length;
    return {
      items: page.map(releaseParentPickerOption),
      nextCursor: next < options.length ? `rp:${next}` : null,
    };
  }
  if (query) {
    const matched = options.filter((item) => {
      if (exact) return item.id.toLowerCase() === exact;
      return (
        releaseOptionLabel(item).toLowerCase().includes(query) ||
        item.id.toLowerCase().includes(query)
      );
    });
    if (matched.length > 0) {
      const offset = Number.parseInt((input.cursor ?? "").replace(/^rp:/, ""), 10) || 0;
      const limit = input.limit ?? 20;
      const page = matched.slice(offset, offset + limit);
      const next = offset + page.length;
      return {
        items: page.map(releaseParentPickerOption),
        nextCursor: next < matched.length ? `rp:${next}` : null,
      };
    }
  }
  return loadPickerPage("release", input);
}

export async function resolveReleaseParentOption(
  options: Array<Pick<Release, "id" | "number" | "name">>,
  scope: PickerScope | null,
  id: string,
): Promise<PickerOption | null> {
  const lower = id.toLowerCase();
  const local = options.find((item) => item.id.toLowerCase() === lower);
  if (local) return releaseParentPickerOption(local);
  if (!scope) return null;
  return resolvePickerOption("release", id, { scope });
}

export type ReleaseParentDisplay =
  | { kind: "none" }
  | { kind: "hidden" }
  | { kind: "loading" }
  | { kind: "unresolved" }
  | { kind: "resolved"; release: Pick<Release, "number" | "name"> };

/**
 * Resolves a stored release parent for display without ever falling back to a
 * raw UUID. Patch and temporary releases require a parent on write, so a null
 * parent on those kinds means the server filtered a hidden reference.
 */
export function resolveReleaseParent({
  parent,
  releaseKind,
  options,
  loading,
  loaded,
  selfId,
}: {
  parent: string | null;
  releaseKind: ReleaseKind;
  options: Array<Pick<Release, "id" | "number" | "name">>;
  loading: boolean;
  loaded: boolean;
  selfId?: string;
}): ReleaseParentDisplay {
  if (!parent) {
    return { kind: releaseKind === "major" ? "none" : "hidden" };
  }
  const found = options.find((item) => item.id === parent && item.id !== selfId);
  if (found) return { kind: "resolved", release: found };
  if (!loaded || loading) return { kind: "loading" };
  return { kind: "unresolved" };
}

export function releaseParentText(t: CollabT, display: ReleaseParentDisplay): string {
  switch (display.kind) {
    case "none":
      return t(($) => $.releases.parent_none);
    case "hidden":
      return t(($) => $.releases.parent_hidden);
    case "loading":
      return t(($) => $.common.loading);
    case "unresolved":
      return t(($) => $.releases.parent_unresolved);
    case "resolved":
      return releaseOptionLabel(display.release);
  }
}
