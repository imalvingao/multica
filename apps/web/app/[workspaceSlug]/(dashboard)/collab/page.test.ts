// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

const redirectMock = vi.hoisted(() => vi.fn());

vi.mock("next/navigation", () => ({ redirect: redirectMock }));

import CollabIndexPage from "./page";

describe("web collab index route", () => {
  it.each([
    ["acme", "/acme/collab/overview"],
    ["my team", "/my%20team/collab/overview"],
  ])("redirects bare /%s/collab to the shared entry destination", async (workspaceSlug, target) => {
    redirectMock.mockClear();
    await CollabIndexPage({ params: Promise.resolve({ workspaceSlug }) });
    expect(redirectMock).toHaveBeenCalledWith(target);
  });
});
