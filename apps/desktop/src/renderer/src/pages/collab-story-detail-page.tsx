import { useParams } from "react-router-dom";
import { StoryDetailPage } from "@multica/views/collab/t07";

export function CollabStoryDetailPage() {
  const { id } = useParams<{ id: string }>();
  if (!id) return null;
  return <StoryDetailPage storyId={id} />;
}
