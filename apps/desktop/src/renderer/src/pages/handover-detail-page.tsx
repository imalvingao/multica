import { useParams } from "react-router-dom";
import { HandoverDetailPage as HandoverDetail } from "@multica/views/handovers";

export function HandoverDetailPage() {
  const { id } = useParams<{ id: string }>();

  if (!id) return null;
  return <HandoverDetail handoverId={id} />;
}
