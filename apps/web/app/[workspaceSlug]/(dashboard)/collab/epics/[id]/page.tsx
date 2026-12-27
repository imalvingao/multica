"use client";

import { use } from "react";
import { EpicDetailPage } from "@multica/views/collab";

export default function EpicDetailRoute({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return <EpicDetailPage epicId={id} />;
}
