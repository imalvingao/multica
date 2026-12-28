import { notFound, redirect } from "next/navigation";
import { resolveTenantSurfacePath } from "@multica/core/tenant/entries";
import { TenantSurfaceView } from "@multica/views/tenant";

/**
 * Catch-all entry for `/platform` and `/platform/*`. `/platform` keeps its
 * redirect to the tenant list. Page selection is shared with Desktop through
 * `TenantSurfaceView`.
 */
export default async function PlatformCatchAllRoutePage({
  params,
  searchParams,
}: {
  params: Promise<{ slug?: string[] }>;
  searchParams: Promise<{ tenant_id?: string }>;
}) {
  const { slug = [] } = await params;
  if (slug.length === 0) redirect("/platform/tenants");
  const path = `/${["platform", ...slug].map(encodeURIComponent).join("/")}`;
  const route = resolveTenantSurfacePath(path);
  if (!route || !route.kind.startsWith("platform-")) notFound();
  const { tenant_id } = await searchParams;
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantSurfaceView path={path} initialAuditTenantId={tenant_id} />
    </div>
  );
}
