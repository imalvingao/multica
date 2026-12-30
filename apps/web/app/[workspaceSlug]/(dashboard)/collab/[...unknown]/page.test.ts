// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

const redirectMock = vi.hoisted(() => vi.fn());

vi.mock("next/navigation", () => ({ redirect: redirectMock }));

import CollabUnknownRoutePage from "./page";

describe("web collab unknown subroute", () => {
  it("redirects an unknown subroute to the shared entry destination", async () => {
    await CollabUnknownRoutePage({
      params: Promise.resolve({ workspaceSlug: "acme", unknown: ["unknown"] }),
    });
    expect(redirectMock).toHaveBeenCalledWith("/acme/collab/overview");
  });
});
