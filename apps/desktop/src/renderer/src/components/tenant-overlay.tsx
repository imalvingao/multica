import { DragStrip } from "@multica/views/platform";
import { TenantSurfaceView } from "@multica/views/tenant";
import type { WindowOverlay } from "@/stores/window-overlay-store";

type TenantOverlayData = Extract<WindowOverlay, { type: "apply" | "tenants" }>;

/**
 * Full-window host for the self-service apply wizard, enterprise console and
 * platform console. Desktop navigation routes `/apply`, `/tenants/*` and
 * `/platform/*` here instead of into the workspace tab store, matching the
 * architecture's Web/Desktop shared surface requirement while keeping those
 * routes outside workspace-scoped tabs. The route-to-view table lives in
 * `@multica/views/tenant` (`TenantSurfaceView`), shared with Web.
 */
export function TenantOverlayContent({ overlay }: { overlay: TenantOverlayData }) {
  const path = overlay.type === "apply" ? "/apply" : overlay.path;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DragStrip />
      <div className="min-h-0 flex-1 overflow-y-auto bg-background">
        <TenantSurfaceView path={path} />
      </div>
    </div>
  );
}
