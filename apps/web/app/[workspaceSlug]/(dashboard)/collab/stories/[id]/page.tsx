"use client";

import { use } from "react";
import { StoryDetailPage } from "@multica/views/collab";

export default function CollabStoryDetailPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return <StoryDetailPage storyId={id} />;
}
