"use client";

import { useActorName } from "@multica/core/workspace/hooks";
import { deriveReceiverRows, type Handover } from "@multica/core/collab/t10";
import { useT } from "../../i18n";
import { formatHandoverTime } from "../format";
import { ReceiverStatusBadge } from "./status-badge";

export function ReceiverList({
  handover,
  compact = false,
}: {
  handover: Handover;
  compact?: boolean;
}) {
  const { t } = useT("handovers");
  const { getActorName } = useActorName();
  const rows = deriveReceiverRows(handover);

  if (rows.length === 0) {
    return (
      <p className="text-label text-muted-foreground" data-slot="receiver-list-empty">
        {t(($) => $.detail.receivers_empty)}
      </p>
    );
  }

  return (
    <ul
      data-slot="handover-receiver-list"
      className={compact ? "space-y-1" : "divide-y rounded-md border"}
    >
      {rows.map((row) => {
        const name = getActorName(
          row.receiver.kind === "agent" ? "agent" : "member",
          row.receiver.id,
        );
        const pending = handover.remaining_receivers.some(
          (receiver) =>
            receiver.kind === row.receiver.kind && receiver.id === row.receiver.id,
        );
        return (
          <li
            key={`${row.receiver.kind}:${row.receiver.id}`}
            data-slot="handover-receiver-row"
            data-receiver-kind={row.receiver.kind}
            data-receiver-status={row.status}
            data-pending={pending ? "true" : "false"}
            className={compact ? "flex items-center gap-1.5 text-label" : "flex flex-col gap-1 px-3 py-2"}
          >
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="min-w-0 truncate text-body font-medium">{name}</span>
              <span className="text-caption text-muted-foreground">{row.receiver.kind}</span>
              <ReceiverStatusBadge status={row.status} />
            </div>
            {!compact && row.reason ? (
              <p className="text-label text-muted-foreground" data-slot="receiver-reason">
                {row.reason}
              </p>
            ) : null}
            {!compact && row.decided_by ? (
              <p className="text-caption text-muted-foreground" data-slot="receiver-decision">
                {t(($) => $.detail.decided_by, {
                  name: getActorName("member", row.decided_by ?? ""),
                  time: formatHandoverTime(row.decided_at),
                })}
              </p>
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}
