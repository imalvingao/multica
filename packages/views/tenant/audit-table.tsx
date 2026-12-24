"use client";

import { Badge } from "@multica/ui/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import type { AuditEvent } from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import { EmptyBlock, formatDateTime } from "./shared";

/** Read-only audit event table shared by the tenant and platform consoles. */
export function AuditEventsTable({
  items,
  emptyTitle,
  showTenant = false,
}: {
  items: AuditEvent[];
  emptyTitle: string;
  showTenant?: boolean;
}) {
  const { t } = useT("tenant");
  if (items.length === 0) return <EmptyBlock title={emptyTitle} />;
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t(($) => $.platform.audit.time)}</TableHead>
          {showTenant ? <TableHead>{t(($) => $.platform.audit.tenant)}</TableHead> : null}
          <TableHead>{t(($) => $.platform.audit.category)}</TableHead>
          <TableHead>{t(($) => $.platform.audit.action)}</TableHead>
          <TableHead>{t(($) => $.platform.audit.actor)}</TableHead>
          <TableHead>{t(($) => $.platform.audit.target)}</TableHead>
          <TableHead>{t(($) => $.platform.audit.result)}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((event) => (
          <TableRow key={event.id}>
            <TableCell className="whitespace-nowrap text-caption text-muted-foreground">
              {formatDateTime(event.occurred_at)}
            </TableCell>
            {showTenant ? (
              <TableCell className="font-mono text-caption">{event.tenant_id ?? "—"}</TableCell>
            ) : null}
            <TableCell>{event.category || "—"}</TableCell>
            <TableCell className="font-medium">{event.action || "—"}</TableCell>
            <TableCell className="text-caption">
              {event.actor_type || "—"}
              {event.actor_id ? ` · ${event.actor_id}` : ""}
            </TableCell>
            <TableCell className="text-caption">
              {event.target_type || "—"}
              {event.target_id ? ` · ${event.target_id}` : ""}
            </TableCell>
            <TableCell>
              <Badge variant={event.result === "success" ? "success" : "warning"}>
                {event.result || "—"}
              </Badge>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
