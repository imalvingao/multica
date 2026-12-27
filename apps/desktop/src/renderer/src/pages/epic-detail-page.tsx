import { useParams } from "react-router-dom";
import { EpicDetailPage as SharedEpicDetailPage } from "@multica/views/collab";

export function EpicDetailPage() {
  const { id } = useParams<{ id: string }>();

  if (!id) return null;
  return <SharedEpicDetailPage epicId={id} />;
}
