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

describe("collab nav registry (integrated T-01b..T-14b)", () => {
  it("registers every integrated collab destination with permission metadata", () => {
    expect(COLLAB_NAV_DESTINATIONS.map((destination) => destination.key)).toEqual([
      "overview",
      "requirements",
      "epics",
      "stories",
      "reviews",
      "checks",
      "acceptances",
      "changes",
      "baselines",
      "templates",
      "context",
      "history",
      "audit",
      "sync",
      "bindings",
      "orgs",
      "iterations",
      "releases",
    ]);
    for (const destination of COLLAB_NAV_DESTINATIONS) {
      expect(destination.href("acme")).toContain(`/acme/collab/${destination.segment}`);
      expect(destination.labelKey).toBeTruthy();
      expect(destination.permissionKey).toBeTruthy();
    }
  });

  it("points the shared entry at the first registered destination and resolves active routes", () => {
    expect(collabBasePath("acme")).toBe("/acme/collab");
    expect(collabEntryHref("acme")).toBe("/acme/collab/overview");
    expect(collabEntryHref("acme")).toBe(COLLAB_NAV_DESTINATIONS[0]!.href("acme"));
    expect(collabEntryHref("")).toBe("");
    expect(activeCollabDestination("/acme/collab/requirements")?.key).toBe("requirements");
    expect(activeCollabDestination("/acme/collab/epics?project_id=p1")?.key).toBe("epics");
    expect(activeCollabDestination("/acme/collab/unknown")).toBeNull();
  });

  it("recognizes collab paths and forwards only complete project UUIDs", () => {
    expect(isCollabPath("/acme/collab/sync?project_id=abc#top")).toBe(true);
    expect(isCollabPath("/acme/issues")).toBe(false);
    const projectId = "11111111-1111-4111-8111-111111111111";
    expect(parseCollabProjectId(new URLSearchParams({ project_id: projectId }))).toBe(projectId);
    expect(parseCollabProjectId(new URLSearchParams({ project_id: "bad" }))).toBeUndefined();
  });
});
