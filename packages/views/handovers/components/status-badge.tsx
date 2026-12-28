"use client";

import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { useT } from "../../i18n";

const VARIANT: Record<string, BadgeProps["variant"]> = {
  pending: "warning",
  partially_accepted: "info",
  accepted: "success",
  rejected: "destructive",
  revoked: "neutral",
  invalidated: "neutral",
  unknown: "neutral",
};

export function HandoverStatusBadge({
  status,
  size = "md",
}: {
  status: string;
  size?: BadgeProps["size"];
}) {
  const { t } = useT("handovers");
  const normalized = VARIANT[status] ? status : "unknown";
  const label =
    status === "pending"
      ? t(($) => $.status.pending)
      : status === "partially_accepted"
        ? t(($) => $.status.partially_accepted)
        : status === "accepted"
          ? t(($) => $.status.accepted)
          : status === "rejected"
            ? t(($) => $.status.rejected)
            : status === "revoked"
              ? t(($) => $.status.revoked)
              : t(($) => $.status.unknown);
  return (
    <Badge
      variant={VARIANT[status] ?? "neutral"}
      size={size}
      dot
      data-slot="handover-status-badge"
      data-status={normalized}
    >
      {label}
    </Badge>
  );
}

export function ReceiverStatusBadge({
  status,
}: {
  status: string;
}) {
  const { t } = useT("handovers");
  const normalized = VARIANT[status] ? status : "unknown";
  const label =
    status === "pending"
      ? t(($) => $.receiver_status.pending)
      : status === "accepted"
        ? t(($) => $.receiver_status.accepted)
        : status === "rejected"
          ? t(($) => $.receiver_status.rejected)
          : status === "invalidated"
            ? t(($) => $.receiver_status.invalidated)
            : status === "revoked"
              ? t(($) => $.receiver_status.revoked)
              : t(($) => $.receiver_status.unknown);
  return (
    <Badge
      variant={VARIANT[status] ?? "neutral"}
      size="sm"
      dot
      data-slot="receiver-status-badge"
      data-status={normalized}
    >
      {label}
    </Badge>
  );
}
