"use client";

import { CollabShell } from "@multica/views/collab";

export default function CollabLayout({ children }: { children: React.ReactNode }) {
  return <CollabShell>{children}</CollabShell>;
}
