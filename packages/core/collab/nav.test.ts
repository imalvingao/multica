// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  COLLAB_NAV_DESTINATIONS,
  activeCollabDestination,
  collabBasePath,
  collabEntryHref,
  isCollabPath,
  parseCollabProjectId,
} from "./nav";

describe("collab nav registry", () => {
  it("registers the delivered sync and history destinations under the collab area", () => {
    const sync = COLLAB_NAV_DESTINATIONS.find((destination) => destination.key === "sync");
    expect(sync).toMatchObject({
      segment: "sync",
      labelKey: "nav.sync",
      permissionKey: "sync.read",
    });
    expect(sync?.href("acme")).toBe("/acme/collab/sync");

    const history = COLLAB_NAV_DESTINATIONS.find((destination) => destination.key === "history");
    expect(history).toMatchObject({
      segment: "history",
      labelKey: "nav.history",
      permissionKey: "event.read",
    });
    expect(history?.href("acme")).toBe("/acme/collab/history");
    expect(COLLAB_NAV_DESTINATIONS.map((destination) => destination.key)).toEqual([
      "sync",
      "history",
    ]);
  });

  it("points the shared entry at the first registered destination", () => {
    expect(collabBasePath("acme")).toBe("/acme/collab");
    expect(collabEntryHref("acme")).toBe(COLLAB_NAV_DESTINATIONS[0]!.href("acme"));
    expect(collabEntryHref("acme")).toBe("/acme/collab/sync");
  });

  it("returns an empty address when no workspace slug is available", () => {
    expect(collabBasePath("")).toBe("");
    expect(collabEntryHref("")).toBe("");
  });

  it("recognizes every collaboration subroute as the collab area", () => {
    expect(isCollabPath("/acme/collab")).toBe(true);
    expect(isCollabPath("/acme/collab/sync")).toBe(true);
    expect(isCollabPath("/acme/collab/history")).toBe(true);
    expect(isCollabPath("/acme/collab/sync?project_id=abc#top")).toBe(true);
    expect(isCollabPath("/acme/collab-extra/sync")).toBe(false);
    expect(isCollabPath("/acme/issues")).toBe(false);
    expect(isCollabPath("/acme")).toBe(false);
    expect(isCollabPath("/")).toBe(false);
  });

  it("resolves the active destination from the path", () => {
    expect(activeCollabDestination("/acme/collab/sync")?.key).toBe("sync");
    expect(activeCollabDestination("/acme/collab/sync?project_id=p1")?.key).toBe("sync");
    expect(activeCollabDestination("/acme/collab/history")?.key).toBe("history");
    expect(activeCollabDestination("/acme/collab/history?project_id=p1")?.key).toBe("history");
    expect(activeCollabDestination("/acme/collab")).toBeNull();
    expect(activeCollabDestination("/acme/collab/unknown")).toBeNull();
    expect(activeCollabDestination("/acme/issues")).toBeNull();
  });
});

describe("parseCollabProjectId", () => {
  const projectId = "11111111-1111-4111-8111-111111111111";

  it("forwards a complete UUID and trims surrounding whitespace", () => {
    expect(parseCollabProjectId(new URLSearchParams({ project_id: projectId }))).toBe(projectId);
    expect(
      parseCollabProjectId(new URLSearchParams({ project_id: `  ${projectId.toUpperCase()}  ` })),
    ).toBe(projectId.toUpperCase());
  });

  it("ignores missing, empty or malformed project ids", () => {
    expect(parseCollabProjectId(new URLSearchParams())).toBeUndefined();
    expect(parseCollabProjectId(new URLSearchParams({ project_id: "" }))).toBeUndefined();
    expect(parseCollabProjectId(new URLSearchParams({ project_id: "not-a-uuid" }))).toBeUndefined();
    expect(parseCollabProjectId(new URLSearchParams({ project_id: `${projectId}0` }))).toBeUndefined();
    expect(parseCollabProjectId(null)).toBeUndefined();
  });
});
