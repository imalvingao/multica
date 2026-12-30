"use client";

import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

/**
 * Navigation badge for handovers waiting on the current actor. Renders nothing
 * at zero so the nav row stays quiet.
 */
export function HandoverPendingBadge({
  count,
  max = 99,
  className,
}: {
  count: number;
  max?: number;
  className?: string;
}) {
  const { t } = useT("handovers");
  if (!Number.isFinite(count) || count <= 0) return null;
  const label = t(($) => $.badge.label, { count });
  return (
    <span
      data-slot="handover-pending-badge"
      role="status"
      aria-label={label}
      title={label}
      className={cn(
        "inline-flex h-4.5 min-w-5 shrink-0 items-center justify-center rounded-full bg-brand px-1.5 text-micro font-medium leading-none text-brand-foreground tabular-nums",
        className,
      )}
    >
      {count > max ? `${max}+` : count}
    </span>
  );
}
