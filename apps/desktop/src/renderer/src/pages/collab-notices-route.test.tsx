import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";
import { CollabNoticesLegacyRoute } from "./collab-notices-route";

function LegacyRouter({
  initialEntry,
  replacements,
}: {
  initialEntry: string;
  replacements: string[];
}) {
  const [entry, setEntry] = useState(initialEntry);
  const url = new URL(entry, "https://app.example.test");
  const adapter: NavigationAdapter = {
    pathname: url.pathname,
    searchParams: new URLSearchParams(url.search),
    hash: url.hash,
    push: (path: string) => setEntry(path),
    replace: (path: string) => {
      replacements.push(path);
      setEntry(path);
    },
    back: vi.fn(),
    getShareableUrl: (path: string) => `https://app.example.test${path}`,
  };
  return (
    <NavigationProvider value={adapter}>
      <MemoryRouter key={entry} initialEntries={[entry]}>
        <Routes>
          <Route path="/:workspaceSlug/collab/notices" element={<CollabNoticesLegacyRoute />} />
          <Route path="/:workspaceSlug/notices" element={<div data-testid="notices-view" />} />
        </Routes>
      </MemoryRouter>
    </NavigationProvider>
  );
}

describe("desktop legacy collab notices route", () => {
  it("redirects to the top-level notices entry", async () => {
    const replacements: string[] = [];
    render(<LegacyRouter initialEntry="/acme/collab/notices" replacements={replacements} />);
    expect(await screen.findByTestId("notices-view")).toBeInTheDocument();
    expect(replacements).toEqual(["/acme/notices"]);
  });

  it("keeps the notices query string while redirecting", async () => {
    const replacements: string[] = [];
    render(
      <LegacyRouter
        initialEntry="/acme/collab/notices?status=unread&tag=a&tag=b"
        replacements={replacements}
      />,
    );
    expect(await screen.findByTestId("notices-view")).toBeInTheDocument();
    expect(replacements).toEqual(["/acme/notices?status=unread&tag=a&tag=b"]);
  });
});
