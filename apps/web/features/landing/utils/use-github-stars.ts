"use client";

// Self-contained build: GitHub star fetching is disabled — the landing header
// never contacts api.github.com. The button degrades to its plain label.

export { formatStarCount } from "@multica/core/github/stars";

export function useGithubStars(): number | null {
  return null;
}
