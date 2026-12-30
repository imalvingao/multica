import { describe, expect, it } from "vitest";
import type { RouteObject } from "react-router-dom";
import { parseTabSubject } from "@multica/core/paths";
import { COLLAB_NAV_DESTINATIONS } from "@multica/core/collab/nav";
import { appRoutes } from "./routes";

function collect(routes: RouteObject[]): RouteObject[] {
  return routes.flatMap((route) => [route, ...collect(route.children ?? [])]);
}

const workspaceRoute = collect(appRoutes).find((route) => route.path === ":workspaceSlug");
const workspaceChildren = workspaceRoute?.children ?? [];
const collabLayout = workspaceChildren.find((route) => route.path === "collab");
const collabPaths = new Set((collabLayout?.children ?? []).map((route) => route.path));

describe("desktop collab route registration", () => {
  it("exposes every shared collab destination below the collab layout route", () => {
    expect(collabLayout?.element).toBeTruthy();
    for (const destination of COLLAB_NAV_DESTINATIONS) {
      expect(collabPaths.has(destination.segment), destination.key).toBe(true);
    }
    expect(collabPaths.has("notices")).toBe(true);
  });

  it("registers the top-level notices route and keeps the legacy collab URL as a redirect", () => {
    expect(workspaceChildren.some((route) => route.path === "notices")).toBe(true);
    expect(collect(workspaceChildren).some((route) => route.path === "notices")).toBe(true);
    expect(collabPaths.has("notices")).toBe(true);
  });

  it("registers every integrated slice detail, comparison and handover route", () => {
    for (const path of [
      "new",
      "requirements/:id",
      "requirement-history",
      "stories/:id",
      "iterations/new",
      "iterations/:id",
      "releases/new",
      "releases/:id",
      "epics/:id",
      "baselines/compare",
      "baselines/:id",
      "changes/:id",
      "orgs/:id",
    ]) {
      expect(collabPaths.has(path), path).toBe(true);
    }
    expect(workspaceChildren.some((route) => route.path === "handovers")).toBe(true);
    expect(workspaceChildren.some((route) => route.path === "handovers/:id")).toBe(true);
  });

  it("resolves collab and handover URLs to real tab subjects", () => {
    for (const url of [
      "/acme/collab",
      "/acme/collab/templates",
      "/acme/collab/requirements",
      "/acme/collab/requirements/req-1",
      "/acme/collab/iterations/iter-1",
      "/acme/collab/releases/rel-1",
      "/acme/collab/epics/epic-1",
      "/acme/collab/baselines/compare",
      "/acme/notices",
      "/acme/collab/notices",
      "/acme/handovers",
      "/acme/handovers/ho-1",
    ]) {
      expect(parseTabSubject(url).kind, url).not.toBe("unknown");
    }
  });
});
