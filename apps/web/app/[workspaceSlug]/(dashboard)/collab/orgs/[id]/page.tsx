"use client";

import { use } from "react";
import { CollabOrgDetailPage } from "@multica/views/collab";

export default function CollabOrgDetailRoute({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return <CollabOrgDetailPage orgId={id} />;
}
