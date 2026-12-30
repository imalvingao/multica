import type { Release, ReleaseKind } from "@multica/core/collab/t07";
import type { CollabT } from "./common";

/** Human-readable release option label shared by parent pickers and summaries. */
export function releaseOptionLabel(release: Pick<Release, "number" | "name">): string {
  return release.name ? `${release.number} — ${release.name}` : release.number;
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
