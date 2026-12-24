"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowLeft, Check, X } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { ApiError } from "@multica/core/api/errors";
import { paths } from "@multica/core/paths";
import { platformApplicationOptions } from "@multica/core/tenant/queries";
import {
  useApprovePlatformApplication,
  useRejectPlatformApplication,
} from "@multica/core/tenant/mutations";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  TenantStatusBadge,
  formatDateTime,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

export function PlatformApplicationDetailPage({ applicationId }: { applicationId: string }) {
  const { t } = useT("tenant");
  const { push } = useNavigation();
  const { data, isLoading, error, refetch } = useQuery(platformApplicationOptions(applicationId));
  const approve = useApprovePlatformApplication();
  const reject = useRejectPlatformApplication();
  const [approveOpen, setApproveOpen] = React.useState(false);
  const [rejectOpen, setRejectOpen] = React.useState(false);
  const [note, setNote] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [actionError, setActionError] = React.useState<unknown>(null);

  const back = (
    <AppLink href={paths.platformApplications()} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-3.5" />
      {t(($) => $.platform.applications.title)}
    </AppLink>
  );

  if (isLoading) {
    return (
      <PlatformGate>
        <PlatformShell section="applications">
          <LoadingBlock />
        </PlatformShell>
      </PlatformGate>
    );
  }

  if (error) {
    const notFound = error instanceof ApiError && error.status === 404;
    return (
      <PlatformGate>
        <PlatformShell section="applications">
          <div className="flex flex-col gap-4">
            {back}
            {notFound ? (
              <EmptyBlock
                title={t(($) => $.platform.tenantDetail.notFoundTitle)}
                description={t(($) => $.platform.tenantDetail.notFoundDesc)}
              />
            ) : (
              <ErrorNotice error={error} onRetry={() => void refetch()} />
            )}
          </div>
        </PlatformShell>
      </PlatformGate>
    );
  }

  if (!data) return null;

  async function handleApprove() {
    setActionError(null);
    try {
      const result = await approve.mutateAsync({ id: applicationId, note: note.trim() || undefined });
      toast.success(t(($) => $.platform.applications.approveSuccess));
      setApproveOpen(false);
      setNote("");
      if (result.tenant.id) {
        push(paths.platformTenant(result.tenant.id));
      } else {
        void refetch();
      }
    } catch (err) {
      setActionError(err);
    }
  }

  async function handleReject() {
    setActionError(null);
    try {
      await reject.mutateAsync({ id: applicationId, reason: reason.trim() });
      toast.success(t(($) => $.platform.applications.rejectSuccess));
      setRejectOpen(false);
      setReason("");
      void refetch();
    } catch (err) {
      setActionError(err);
    }
  }

  const actionable = data.status === "pending_review" || data.status === "pending_admin";

  return (
    <PlatformGate>
      <PlatformShell section="applications">
        <PageHeader
          back={back}
          title={t(($) => $.platform.applications.detailTitle)}
          subtitle={data.company_name}
          actions={
            actionable ? (
              <>
                <Button
                  size="sm"
                  onClick={() => setApproveOpen(true)}
                  disabled={approve.isPending || reject.isPending}
                >
                  <Check />
                  {t(($) => $.platform.applications.approve)}
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  onClick={() => setRejectOpen(true)}
                  disabled={approve.isPending || reject.isPending}
                >
                  <X />
                  {t(($) => $.platform.applications.reject)}
                </Button>
              </>
            ) : undefined
          }
        />
        {actionError ? <ErrorNotice error={actionError} /> : null}
        <Card>
          <CardHeader>
            <CardTitle className="flex flex-wrap items-center gap-2">
              {data.company_name}
              <TenantStatusBadge status={data.status} />
            </CardTitle>
            <CardDescription>
              {data.created_at ? `${t(($) => $.apply.submittedAt)}: ${formatDateTime(data.submitted_at ?? data.created_at)}` : null}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-5">
            <dl className="grid gap-3 sm:grid-cols-2">
              <div>
                <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactName)}</dt>
                <dd>{data.contact_name || "—"}</dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactEmail)}</dt>
                <dd className="flex items-center gap-2">
                  {data.contact_email}
                  <Badge variant={data.email_verified ? "success" : "neutral"}>
                    {data.email_verified
                      ? t(($) => $.platform.applications.verified)
                      : t(($) => $.platform.applications.unverified)}
                  </Badge>
                </dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactPhone)}</dt>
                <dd className="flex items-center gap-2">
                  {data.contact_phone}
                  <Badge variant={data.phone_verified ? "success" : "neutral"}>
                    {data.phone_verified
                      ? t(($) => $.platform.applications.verified)
                      : t(($) => $.platform.applications.unverified)}
                  </Badge>
                </dd>
              </div>
              <div>
                <dt className="text-caption text-muted-foreground">{t(($) => $.platform.applications.reviewedAt)}</dt>
                <dd>{formatDateTime(data.reviewed_at)}</dd>
              </div>
              {data.note ? (
                <div className="sm:col-span-2">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.platform.applications.note)}</dt>
                  <dd className="whitespace-pre-wrap">{data.note}</dd>
                </div>
              ) : null}
              {data.review_note ? (
                <div className="sm:col-span-2">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.platform.applications.reviewNote)}</dt>
                  <dd className="whitespace-pre-wrap">{data.review_note}</dd>
                </div>
              ) : null}
            </dl>
            {data.history.length > 0 ? (
              <div>
                <div className="mb-1 text-label font-medium">{t(($) => $.common.status)}</div>
                <ul className="flex flex-col gap-1 text-body">
                  {data.history.map((entry, index) => (
                    <li key={`${entry.at}-${index}`} className="flex flex-wrap gap-2">
                      <span className="font-medium">{entry.status}</span>
                      <span className="text-muted-foreground">{formatDateTime(entry.at)}</span>
                      {entry.note ? <span>{entry.note}</span> : null}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </CardContent>
        </Card>

        <Dialog open={approveOpen} onOpenChange={setApproveOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t(($) => $.platform.applications.approveTitle)}</DialogTitle>
              <DialogDescription>{data.company_name}</DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="platform-approve-note">{t(($) => $.platform.applications.approveNote)}</Label>
              <Textarea id="platform-approve-note" value={note} onChange={(e) => setNote(e.target.value)} />
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setApproveOpen(false)}>
                {t(($) => $.common.cancel)}
              </Button>
              <Button onClick={handleApprove} disabled={approve.isPending}>
                {approve.isPending ? <InlineSpinner /> : null}
                {t(($) => $.platform.applications.approve)}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        <Dialog open={rejectOpen} onOpenChange={setRejectOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t(($) => $.platform.applications.rejectTitle)}</DialogTitle>
              <DialogDescription>{data.company_name}</DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="platform-reject-reason">
                {t(($) => $.platform.applications.rejectReason)}
              </Label>
              <Textarea
                id="platform-reject-reason"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
              />
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setRejectOpen(false)}>
                {t(($) => $.common.cancel)}
              </Button>
              <Button
                variant="destructive"
                onClick={handleReject}
                disabled={!reason.trim() || reject.isPending}
              >
                {reject.isPending ? <InlineSpinner /> : null}
                {t(($) => $.platform.applications.reject)}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </PlatformShell>
    </PlatformGate>
  );
}
