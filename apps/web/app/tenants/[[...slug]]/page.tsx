import { notFound } from "next/navigation";
import { resolveTenantSurfacePath } from "@multica/core/tenant/entries";
import { TenantSurfaceView } from "@multica/views/tenant";

/**
 * Catch-all entry for `/tenants` and `/tenants/[tenantId]/[section]`. The
 * URL grammar and page selection live in the shared tenant surface registry
 * (`TenantSurfaceView`), also used by Desktop's window overlay.
 */
export default async function TenantCatchAllRoutePage({
  params,
}: {
  params: Promise<{ slug?: string[] }>;
}) {
  const { slug = [] } = await params;
  const path = `/${["tenants", ...slug].map(encodeURIComponent).join("/")}`;
  if (!resolveTenantSurfacePath(path)) notFound();
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantSurfaceView path={path} />
    </div>
  );
}
