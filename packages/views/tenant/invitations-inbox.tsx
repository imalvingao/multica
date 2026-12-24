"use client";

import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Building2, Mail } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import {
  useAcceptTenantInvitation,
  useDeclineTenantInvitation,
} from "@multica/core/tenant/mutations";
import { myTenantInvitationsOptions } from "@multica/core/tenant/queries";
import type { TenantInvitation } from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import { RoleBadge, useTenantErrorText } from "./shared";

/** Pending enterprise invitations shown alongside workspace invitations. */
export function TenantInvitationsInbox() {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const { data: invitations = [], isLoading } = useQuery(myTenantInvitationsOptions());
  const accept = useAcceptTenantInvitation();
  const decline = useDeclineTenantInvitation();

  if (isLoading || invitations.length === 0) return null;

  function handleAccept(invitation: TenantInvitation) {
    accept.mutate(invitation.id, {
      onSuccess: () => toast.success(t(($) => $.tenant.acceptSuccess)),
      onError: (err) => toast.error(errorText(err)),
    });
  }

  function handleDecline(invitation: TenantInvitation) {
    decline.mutate(invitation.id, {
      onError: (err) => toast.error(errorText(err)),
    });
  }

  return (
    <Card className="w-full max-w-lg">
      <CardContent className="flex flex-col gap-3 py-6">
        <h2 className="flex items-center gap-2 text-title font-semibold">
          <Mail className="size-4" />
          {t(($) => $.tenant.myInvitationsTitle)}
        </h2>
        <ul className="flex flex-col gap-2">
          {invitations.map((invitation) => {
            const busy = accept.isPending || decline.isPending;
            return (
              <li
                key={invitation.id}
                className="flex flex-wrap items-center gap-3 rounded-md border border-border bg-card p-3"
              >
                <Building2 className="size-4 shrink-0 text-muted-foreground" />
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium">
                    {invitation.tenant_name || invitation.tenant_id}
                  </div>
                  <div className="flex items-center gap-2 text-caption text-muted-foreground">
                    <RoleBadge role={invitation.role} />
                    <span>{invitation.invitee_email}</span>
                  </div>
                </div>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={() => handleDecline(invitation)}
                >
                  {t(($) => $.tenant.decline)}
                </Button>
                <Button size="sm" disabled={busy} onClick={() => handleAccept(invitation)}>
                  {t(($) => $.tenant.accept)}
                </Button>
              </li>
            );
          })}
        </ul>
      </CardContent>
    </Card>
  );
}
