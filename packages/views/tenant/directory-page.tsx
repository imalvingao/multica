"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Search } from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { tenantDirectoryOptions } from "@multica/core/tenant/queries";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import {
  EmptyBlock,
  ErrorNotice,
  formatDateTime,
  LoadingBlock,
  PageHeader,
} from "./shared";

export function TenantDirectoryPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const [q, setQ] = React.useState("");
  const { data, isLoading, error, refetch } = useQuery(tenantDirectoryOptions(tenantId));
  const items = (data ?? []).filter((entry) => {
    const term = q.trim().toLowerCase();
    if (!term) return true;
    return (
      entry.name.toLowerCase().includes(term) ||
      entry.department.toLowerCase().includes(term) ||
      entry.title.toLowerCase().includes(term)
    );
  });

  return (
    <TenantConsoleShell tenantId={tenantId} section="directory">
      {() => (
        <>
          <PageHeader
            title={t(($) => $.tenant.directoryTitle)}
            subtitle={t(($) => $.tenant.directorySubtitle)}
          />
          <div className="relative max-w-sm">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder={t(($) => $.common.search)}
              aria-label={t(($) => $.common.search)}
              className="pl-8"
            />
          </div>
          {isLoading ? (
            <LoadingBlock />
          ) : error ? (
            <ErrorNotice error={error} onRetry={() => void refetch()} />
          ) : items.length === 0 ? (
            <EmptyBlock title={t(($) => $.tenant.directoryEmpty)} />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t(($) => $.common.name)}</TableHead>
                  <TableHead>{t(($) => $.tenant.department)}</TableHead>
                  <TableHead>{t(($) => $.tenant.jobTitle)}</TableHead>
                  <TableHead>{t(($) => $.apply.submittedAt)}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((entry) => (
                  <TableRow key={entry.user_id}>
                    <TableCell className="font-medium">{entry.name || "—"}</TableCell>
                    <TableCell>{entry.department || "—"}</TableCell>
                    <TableCell>{entry.title || "—"}</TableCell>
                    <TableCell className="text-caption text-muted-foreground">
                      {formatDateTime(entry.joined_at)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </>
      )}
    </TenantConsoleShell>
  );
}
