import { PlatformAuditPage } from "@multica/views/platform-console";

export default async function PlatformAuditRoutePage({
  searchParams,
}: {
  searchParams: Promise<{ tenant_id?: string }>;
}) {
  const { tenant_id } = await searchParams;
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformAuditPage initialTenantId={tenant_id} />
    </div>
  );
}
