import { redirect } from "next/navigation";
import { paths } from "@multica/core/paths";

type SearchParams = Promise<Record<string, string | string[] | undefined>>;

/** Legacy `/collab/notices` URL redirects to the top-level notices entry. */
export default async function LegacyCollabNoticesPage({
  params,
  searchParams,
}: {
  params: Promise<{ workspaceSlug: string }>;
  searchParams?: SearchParams;
}) {
  const [{ workspaceSlug }, resolvedSearchParams] = await Promise.all([
    params,
    searchParams ?? Promise.resolve<Record<string, string | string[] | undefined>>({}),
  ]);
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(resolvedSearchParams)) {
    if (Array.isArray(value)) {
      for (const entry of value) query.append(key, entry);
    } else if (value !== undefined) {
      query.set(key, value);
    }
  }
  const search = query.toString();
  redirect(`${paths.workspace(workspaceSlug).notices()}${search ? `?${search}` : ""}`);
}
