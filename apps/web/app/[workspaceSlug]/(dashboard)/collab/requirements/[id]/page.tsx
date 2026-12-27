"use client";

import { use } from "react";
import { CollabRequirementRolesPage } from "@multica/views/collab";

export default function CollabRequirementRolesRoute({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return <CollabRequirementRolesPage requirementId={id} />;
}
