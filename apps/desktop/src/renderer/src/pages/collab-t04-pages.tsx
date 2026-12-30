import { useParams } from "react-router-dom";
import {
  CollabOrgDetailPage,
  CollabRequirementRolesPage,
} from "@multica/views/collab/t04";

export function CollabOrgDetailRoute() {
  const { id } = useParams<{ id: string }>();

  if (!id) return null;
  return <CollabOrgDetailPage orgId={id} />;
}

export function CollabRequirementRolesRoute() {
  const { id } = useParams<{ id: string }>();

  if (!id) return null;
  return <CollabRequirementRolesPage requirementId={id} />;
}
