"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowLeftRight, Pause, Play, Send } from "@multica/ui/icons";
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
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useAuthStore } from "@multica/core/auth";
import {
  useAgentTransferAction,
  useCreateScopeChangeRequest,
  useDecideScopeChangeRequest,
  usePauseAgent,
  useResumeAgent,
} from "@multica/core/tenant/mutations";
import {
  tenantAgentsOptions,
  tenantPendingTransfersOptions,
  tenantScopeChangeRequestsOptions,
} from "@multica/core/tenant/queries";
import type { TenantAgentSummary } from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import {
  AgentLifecycleBadge,
  EmptyBlock,
  ErrorNotice,
  formatDateTime,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  ScopeBadge,
  useTenantErrorText,
} from "./shared";

const SCOPE_TYPES = ["tenant", "workspace", "project", "personal"] as const;

export function TenantAgentsPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="agents">
      {({ isAdmin }) => <AgentsBody tenantId={tenantId} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function AgentsBody({
  tenantId,
  isAdmin,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const currentUserId = useAuthStore((s) => s.user?.id ?? "");
  const [scopeFilter, setScopeFilter] = React.useState("all");
  const agents = useQuery({
    ...tenantAgentsOptions(tenantId, scopeFilter === "all" ? undefined : scopeFilter),
    enabled: isAdmin,
  });
  const requests = useQuery({
    ...tenantScopeChangeRequestsOptions(tenantId, "pending"),
    enabled: isAdmin,
  });
  const transfers = useQuery({
    ...tenantPendingTransfersOptions(tenantId),
    enabled: isAdmin,
  });
  const decide = useDecideScopeChangeRequest(tenantId);
  const transferAction = useAgentTransferAction();
  const resume = useResumeAgent();
  const errorText = useTenantErrorText();
  const [actionError, setActionError] = React.useState<unknown>(null);
  const [pauseTarget, setPauseTarget] = React.useState<TenantAgentSummary | null>(null);
  const [scopeTarget, setScopeTarget] = React.useState<TenantAgentSummary | null>(null);

  if (!isAdmin) {
    return (
      <EmptyBlock
        title={t(($) => $.tenant.forbiddenTitle)}
        description={t(($) => $.tenant.forbiddenDesc)}
      />
    );
  }

  const items = agents.data?.items ?? [];
  const pendingRequests = requests.data ?? [];
  const pendingTransfers = transfers.data ?? [];

  async function handleDecision(requestId: string, agentId: string, approve: boolean) {
    setActionError(null);
    try {
      await decide.mutateAsync({ agentId, requestId, approve });
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setActionError(err);
    }
  }

  async function handleTransfer(
    action: "accept" | "reject",
    agentId: string,
    transferId: string,
  ) {
    setActionError(null);
    try {
      await transferAction.mutateAsync({ action, agentId, transferId });
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setActionError(err);
    }
  }

  async function handleResume(agentId: string) {
    setActionError(null);
    try {
      await resume.mutateAsync(agentId);
    } catch (err) {
      setActionError(err);
    }
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.agentsTitle)}
        subtitle={t(($) => $.tenant.agentsSubtitle)}
      />
      {actionError ? (
        <p className="text-caption text-destructive">{errorText(actionError)}</p>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <Select
          items={[
            { value: "all", label: t(($) => $.common.all) },
            ...SCOPE_TYPES.map((scope) => ({
              value: scope,
              label: t(($) => $.scope[scope]),
            })),
          ]}
          value={scopeFilter}
          onValueChange={(value) => setScopeFilter(String(value ?? "all"))}
        >
          <SelectTrigger className="w-44" aria-label={t(($) => $.tenant.scopeFilter)}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{t(($) => $.common.all)}</SelectItem>
            {SCOPE_TYPES.map((scope) => (
              <SelectItem key={scope} value={scope}>
                {t(($) => $.scope[scope])}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="text-caption text-muted-foreground">
          {t(($) => $.tenant.scopeChangeRequests)}: {agents.data?.pending_scope_change_count ?? 0} ·{" "}
          {t(($) => $.tenant.pendingTransfers)}: {agents.data?.pending_transfer_count ?? 0}
        </span>
      </div>

      {agents.isLoading ? (
        <LoadingBlock />
      ) : agents.error ? (
        <ErrorNotice error={agents.error} onRetry={() => void agents.refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock title={t(($) => $.tenant.agentsEmpty)} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.common.name)}</TableHead>
              <TableHead>{t(($) => $.tenant.scopeFilter)}</TableHead>
              <TableHead>{t(($) => $.common.status)}</TableHead>
              <TableHead>{t(($) => $.platform.tenants.colCreated)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((agent) => (
              <TableRow key={agent.id}>
                <TableCell className="font-medium">{agent.name || agent.id}</TableCell>
                <TableCell>
                  <ScopeBadge scope={agent.scope_type} />
                </TableCell>
                <TableCell>
                  <AgentLifecycleBadge status={agent.lifecycle_status} />
                </TableCell>
                <TableCell className="text-caption text-muted-foreground">
                  {formatDateTime(agent.created_at)}
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => setScopeTarget(agent)}
                    >
                      <ArrowLeftRight className="size-4" />
                      {t(($) => $.tenant.requestScopeChange)}
                    </Button>
                    {agent.lifecycle_status === "paused_pending_transfer" ||
                    agent.lifecycle_status === "suspended" ? (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => void handleResume(agent.id)}
                        disabled={resume.isPending}
                      >
                        <Play className="size-4" />
                        {t(($) => $.tenant.resumeAgent)}
                      </Button>
                    ) : agent.lifecycle_status === "active" ? (
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => setPauseTarget(agent)}
                      >
                        <Pause className="size-4" />
                        {t(($) => $.tenant.pauseAgent)}
                      </Button>
                    ) : null}
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.tenant.scopeChangeRequests)}</CardTitle>
          <CardDescription>{t(($) => $.tenant.selfApprovalNote)}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {requests.isLoading ? (
            <LoadingBlock />
          ) : requests.error ? (
            <ErrorNotice error={requests.error} onRetry={() => void requests.refetch()} />
          ) : pendingRequests.length === 0 ? (
            <p className="text-body text-muted-foreground">
              {t(($) => $.tenant.scopeChangeRequestsEmpty)}
            </p>
          ) : (
            pendingRequests.map((request) => {
              // Older servers omit `can_decide`/`self_request`; an admin may
              // decide any request except their own (the server re-checks
              // target-scope rights and rejects self-approval).
              const selfRequest =
                (request.self_request ?? false) ||
                (!!request.requested_by && request.requested_by === currentUserId);
              const canDecide = !selfRequest && (request.can_decide ?? true);
              return (
              <div
                key={request.id}
                className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-3"
              >
                <div className="flex flex-col gap-0.5">
                  <span className="text-body font-medium">
                    {request.agent_name || request.agent_id}
                  </span>
                  <span className="text-caption text-muted-foreground">
                    {request.from_scope_type} → {request.to_scope_type} ({request.to_scope_id})
                  </span>
                  {request.reason ? (
                    <span className="text-caption">{request.reason}</span>
                  ) : null}
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    size="sm"
                    disabled={!canDecide || decide.isPending}
                    onClick={() => void handleDecision(request.id, request.agent_id, true)}
                  >
                    {t(($) => $.tenant.approveScopeChange)}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={!canDecide || decide.isPending}
                    onClick={() => void handleDecision(request.id, request.agent_id, false)}
                  >
                    {t(($) => $.tenant.rejectScopeChange)}
                  </Button>
                </div>
              </div>
              );
            })
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.tenant.pendingTransfers)}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {transfers.isLoading ? (
            <LoadingBlock />
          ) : transfers.error ? (
            <ErrorNotice error={transfers.error} onRetry={() => void transfers.refetch()} />
          ) : pendingTransfers.length === 0 ? (
            <p className="text-body text-muted-foreground">{t(($) => $.common.empty)}</p>
          ) : (
            pendingTransfers.map((transfer) => {
              const canAccept =
                transfer.can_accept || transfer.to_user_id === currentUserId;
              return (
              <div
                key={transfer.id}
                className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-3"
              >
                <div className="flex flex-col gap-0.5">
                  <span className="text-body font-medium">
                    {transfer.agent_name || transfer.agent_id}
                  </span>
                  <span className="text-caption text-muted-foreground">
                    {transfer.from_user_name || transfer.from_user_id} →{" "}
                    {transfer.to_user_name || transfer.to_user_id}
                  </span>
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    size="sm"
                    disabled={!canAccept || transferAction.isPending}
                    onClick={() => void handleTransfer("accept", transfer.agent_id, transfer.id)}
                  >
                    {t(($) => $.tenant.acceptTransfer)}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={transferAction.isPending}
                    onClick={() => void handleTransfer("reject", transfer.agent_id, transfer.id)}
                  >
                    {t(($) => $.tenant.rejectTransfer)}
                  </Button>
                </div>
              </div>
              );
            })
          )}
        </CardContent>
      </Card>

      <PauseAgentDialog
        agent={pauseTarget}
        onClose={() => setPauseTarget(null)}
        onError={setActionError}
      />
      {scopeTarget ? (
        <ScopeChangeDialog
          agent={scopeTarget}
          open={!!scopeTarget}
          onOpenChange={(open) => !open && setScopeTarget(null)}
        />
      ) : null}
    </>
  );
}

function PauseAgentDialog({
  agent,
  onClose,
  onError,
}: {
  agent: TenantAgentSummary | null;
  onClose: () => void;
  onError: (error: unknown) => void;
}) {
  const { t } = useT("tenant");
  const pause = usePauseAgent();
  const [reason, setReason] = React.useState("");

  async function handlePause() {
    if (!agent) return;
    try {
      await pause.mutateAsync({ agentId: agent.id, reason: reason.trim() || undefined });
      setReason("");
      onClose();
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      onError(err);
    }
  }

  return (
    <Dialog open={!!agent} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.pauseTitle)}</DialogTitle>
          <DialogDescription>{agent?.name || agent?.id}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="pause-reason">{t(($) => $.tenant.pauseReason)}</Label>
          <Textarea
            id="pause-reason"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
          />
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={() => void handlePause()} disabled={pause.isPending}>
            {pause.isPending ? <InlineSpinner /> : <Pause className="size-4" />}
            {t(($) => $.tenant.pauseAgent)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ScopeChangeDialog({
  agent,
  open,
  onOpenChange,
}: {
  agent: TenantAgentSummary;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  const createRequest = useCreateScopeChangeRequest();
  const [scopeType, setScopeType] = React.useState<string>(agent.scope_type ?? "workspace");
  const [scopeId, setScopeId] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [error, setError] = React.useState<unknown>(null);

  async function handleSubmit() {
    setError(null);
    if (!scopeId.trim()) return;
    try {
      await createRequest.mutateAsync({
        agentId: agent.id,
        to_scope_type: scopeType,
        to_scope_id: scopeId.trim(),
        reason: reason.trim() || undefined,
      });
      toast.success(t(($) => $.workspace.scopeChangeRequested));
      onOpenChange(false);
      setScopeId("");
      setReason("");
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.scopeChangeTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.workspace.agentScopeDesc)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label>{t(($) => $.tenant.targetScope)}</Label>
            <Select
              items={SCOPE_TYPES.map((scope) => ({
                value: scope,
                label: t(($) => $.scope[scope]),
              }))}
              value={scopeType}
              onValueChange={(value) => setScopeType(String(value ?? "workspace"))}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SCOPE_TYPES.map((scope) => (
                  <SelectItem key={scope} value={scope}>
                    {t(($) => $.scope[scope])}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="scope-target-id">{t(($) => $.tenant.targetScopeId)}</Label>
            <Input
              id="scope-target-id"
              value={scopeId}
              onChange={(e) => setScopeId(e.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.tenant.targetScopeIdHint)}
            </p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="scope-reason">{t(($) => $.tenant.reason)}</Label>
            <Textarea
              id="scope-reason"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
            />
          </div>
          {error ? <ErrorNotice error={error} /> : null}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={() => void handleSubmit()} disabled={!scopeId.trim() || createRequest.isPending}>
            {createRequest.isPending ? <InlineSpinner /> : <Send className="size-4" />}
            {t(($) => $.tenant.requestScopeChange)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
