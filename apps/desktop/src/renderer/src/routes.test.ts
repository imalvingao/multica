import type { RouteObject } from "react-router-dom";
import { describe, expect, it } from "vitest";
import { parseTabSubject } from "@multica/core/paths";
import { appRoutes } from "./routes";

function collect(routes: RouteObject[]): RouteObject[] {
  return routes.flatMap((route) => [route, ...collect(route.children ?? [])]);
}

const workspaceRoute = collect(appRoutes).find(
  (route) => route.path === ":workspaceSlug",
);
const workspacePaths = (workspaceRoute?.children ?? [])
  .map((route) => route.path)
  .filter((path): path is string => !!path);

describe("appRoutes titles", () => {
  it("carries no route-level titles", () => {
    for (const route of collect(appRoutes)) {
      expect(route.handle, route.path ?? "(index)").toBeUndefined();
    }
  });

  it.each(workspacePaths)("resolves /:slug/%s to a localized tab subject", (path) => {
    const url = `/acme/${path.replace(/:[A-Za-z]+/g, "x1")}`;
    expect(parseTabSubject(url).kind).not.toBe("unknown");
  });

  it("finds the workspace routes", () => {
    expect(workspacePaths.length).toBeGreaterThan(20);
  });

  it("registers the collab layout and its index, sync, and history routes", () => {
    const collab = workspaceRoute?.children?.find((route) => route.path === "collab");
    expect(collab).toBeDefined();
    expect(collab?.children?.[0]?.index).toBe(true);
    expect((collab?.children ?? []).map((route) => route.path)).toEqual([
      undefined,
      "sync",
      "history",
      "*",
    ]);
    expect(parseTabSubject("/acme/collab")).toEqual({ kind: "page", page: "collab" });
    expect(parseTabSubject("/acme/collab/sync")).toEqual({ kind: "page", page: "collab" });
    expect(parseTabSubject("/acme/collab/history")).toEqual({ kind: "page", page: "collab" });
  });
});
