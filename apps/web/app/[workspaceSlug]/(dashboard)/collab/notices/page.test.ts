// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

const redirectMock = vi.hoisted(() => vi.fn());

vi.mock("next/navigation", () => ({ redirect: redirectMock }));

import LegacyCollabNoticesPage from "./page";

describe("web legacy collab notices route", () => {
  it("redirects /collab/notices to the top-level notices entry", async () => {
    redirectMock.mockClear();
    await LegacyCollabNoticesPage({ params: Promise.resolve({ workspaceSlug: "acme" }) });
    expect(redirectMock).toHaveBeenCalledWith("/acme/notices");
  });

  it("encodes the workspace slug and preserves query parameters", async () => {
    redirectMock.mockClear();
    await LegacyCollabNoticesPage({
      params: Promise.resolve({ workspaceSlug: "my team" }),
      searchParams: Promise.resolve({ status: "unread", tag: ["a", "b"], empty: undefined }),
    });
    expect(redirectMock).toHaveBeenCalledWith(
      "/my%20team/notices?status=unread&tag=a&tag=b",
    );
  });
});
