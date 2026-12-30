import { redirect } from "next/navigation";
import { collabEntryHref } from "@multica/core/collab/nav";

/** Unknown collab subroutes fall back to the shared entry destination. */
export default async function CollabUnknownRoutePage({
  params,
}: {
  params: Promise<{ workspaceSlug: string; unknown: string[] }>;
}) {
  const { workspaceSlug } = await params;
  redirect(collabEntryHref(workspaceSlug));
}
