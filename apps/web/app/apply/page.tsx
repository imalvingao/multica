import { paths } from "@multica/core/paths";
import { TenantSurfaceView } from "@multica/views/tenant";

export default function ApplyRoutePage() {
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantSurfaceView path={paths.apply()} />
    </div>
  );
}
