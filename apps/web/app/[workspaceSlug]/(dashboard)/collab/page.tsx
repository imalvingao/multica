import { redirect } from "next/navigation";
import { collabEntryHref } from "@multica/core/collab/nav";

/** Bare `/collab` lands on the shared entry destination (sync). */
export default async function CollabIndexPage({
  params,
}: {
  params: Promise<{ workspaceSlug: string }>;
}) {
  const { workspaceSlug } = await params;
  redirect(collabEntryHref(workspaceSlug));
}
