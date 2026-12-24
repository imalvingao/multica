"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowLeftRight, Pause, Play, Send, Shield } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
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
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  useAgentTransferAction,
  useCreateScopeChangeRequest,
  usePauseAgent,
  useResumeAgent,
} from "@multica/core/tenant/mutations";
import { agentTransfersOptions } from "@multica/core/tenant/queries";
import { useAuthStore } from "@multica/core/auth";
import type { Agent } from "@multica/core/types";
import { useT } from "../../i18n";
import {
  AgentLifecycleBadge,
  ErrorNotice,
  ScopeBadge,
  useTenantErrorText,
} from "../../tenant/shared";

const SCOPE_TYPES = ["tenant", "workspace", "project", "personal"] as const;

/**
 * Agent scope, lifecycle and transfer controls (multi-tenant D7). Scope
 * changes always go through a request approved by the target-scope manager;
 * personal agents are bound to their enterprise and move via transfer.
 */
export function AgentGovernancePanel({
  agent,
  canManage,
}: {
  agent: Agent;
  canManage: boolean;
}) {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const currentUserId = useAuthStore((s) => s.user?.id ?? "");
  const pause = usePauseAgent();
  const resume = useResumeAgent();
  const transfersQuery = useQuery(agentTransfersOptions(agent.id));
  const transferAction = useAgentTransferAction();
  const [scopeOpen, setScopeOpen] = useState(false);
  const [transferOpen, setTransferOpen] = useState(false);
  const [pauseOpen, setPauseOpen] = useState(false);
  const [pauseReason, setPauseReason] = useState("");
  const [error, setError] = useState<unknown>(null);

  const pendingTransfers = (transfersQuery.data ?? []).filter(
    (transfer) => transfer.status === "pending",
  );

  async function handleTransferDecision(
    action: "accept" | "reject",
    transferId: string,
  ) {
    setError(null);
    try {
      await transferAction.mutateAsync({ action, agentId: agent.id, transferId });
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setError(err);
    }
  }

  const lifecycle = agent.lifecycle_status ?? "active";
  const scopeType = agent.scope_type ?? "workspace";
  const isPersonal = scopeType === "personal";
  const active = lifecycle === "active";

  async function handleResume() {
    setError(null);
    try {
      await resume.mutateAsync(agent.id);
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setError(err);
    }
  }

  async function handlePause() {
    setError(null);
    try {
      await pause.mutateAsync({ agentId: agent.id, reason: pauseReason.trim() || undefined });
      setPauseOpen(false);
      setPauseReason("");
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          <Shield className="size-4" />
          {t(($) => $.workspace.governanceTitle)}
          <ScopeBadge scope={scopeType} />
          <AgentLifecycleBadge status={lifecycle} />
        </CardTitle>
        <CardDescription>{t(($) => $.workspace.agentScopeDesc)}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <dl className="grid gap-2 text-body sm:grid-cols-3">
          <div className="rounded-card border border-border p-2.5">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.workspace.visibilityLabel)}
            </dt>
            <dd>{t(($) => $.scope.visible)}</dd>
          </div>
          <div className="rounded-card border border-border p-2.5">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.workspace.invokableLabel)}
            </dt>
            <dd>{active ? t(($) => $.scope.invokable) : t(($) => $.scope.unavailable)}</dd>
          </div>
          <div className="rounded-card border border-border p-2.5">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.workspace.manageableLabel)}
            </dt>
            <dd>
              {canManage ? t(($) => $.scope.manageable) : t(($) => $.scope.unavailable)}
            </dd>
          </div>
        </dl>

        {isPersonal ? (
          <Alert>
            <AlertDescription>{t(($) => $.workspace.personalAgentTenantNote)}</AlertDescription>
          </Alert>
        ) : null}
        <p className="text-caption text-muted-foreground">
          {t(($) => $.workspace.offboardingNote)}
        </p>

        {error ? <ErrorNotice error={error} /> : null}

        {pendingTransfers.length > 0 ? (
          <div className="flex flex-col gap-2 rounded-card border border-border p-3">
            <div className="text-label font-medium">{t(($) => $.tenant.pendingTransfers)}</div>
            {pendingTransfers.map((transfer) => {
              const canAccept =
                transfer.can_accept || transfer.to_user_id === currentUserId;
              return (
                <div
                  key={transfer.id}
                  className="flex flex-wrap items-center justify-between gap-2 text-body"
                >
                  <span className="min-w-0 truncate">
                    {transfer.from_user_name || transfer.from_user_id || "—"} →{" "}
                    {transfer.to_user_name || transfer.to_user_id || "—"}
                  </span>
                  <div className="flex items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={transferAction.isPending}
                      onClick={() => void handleTransferDecision("reject", transfer.id)}
                    >
                      {t(($) => $.tenant.rejectTransfer)}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      disabled={!canAccept || transferAction.isPending}
                      onClick={() => void handleTransferDecision("accept", transfer.id)}
                    >
                      {t(($) => $.tenant.acceptTransfer)}
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        ) : null}

        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!canManage}
            onClick={() => setScopeOpen(true)}
          >
            <ArrowLeftRight className="size-4" />
            {t(($) => $.tenant.requestScopeChange)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!canManage}
            onClick={() => setTransferOpen(true)}
          >
            <Send className="size-4" />
            {t(($) => $.tenant.transferAgent)}
          </Button>
          {canManage && active ? (
            <Button type="button" size="sm" variant="ghost" onClick={() => setPauseOpen(true)}>
              <Pause className="size-4" />
              {t(($) => $.tenant.pauseAgent)}
            </Button>
          ) : canManage ? (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={resume.isPending}
              onClick={() => void handleResume()}
            >
              <Play className="size-4" />
              {t(($) => $.tenant.resumeAgent)}
            </Button>
          ) : null}
        </div>
      </CardContent>

      <ScopeRequestDialog
        agentId={agent.id}
        currentScope={scopeType}
        open={scopeOpen}
        onOpenChange={setScopeOpen}
        onError={setError}
      />
      <TransferAgentDialog
        agentId={agent.id}
        open={transferOpen}
        onOpenChange={setTransferOpen}
        onError={setError}
      />

      <Dialog open={pauseOpen} onOpenChange={setPauseOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.pauseTitle)}</DialogTitle>
            <DialogDescription>{agent.name}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="agent-pause-reason">{t(($) => $.tenant.pauseReason)}</Label>
            <Textarea
              id="agent-pause-reason"
              value={pauseReason}
              onChange={(e) => setPauseReason(e.target.value)}
            />
          </div>
          {error ? <p className="text-caption text-destructive">{errorText(error)}</p> : null}
          <DialogFooter>
            <Button variant="outline" onClick={() => setPauseOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button onClick={() => void handlePause()} disabled={pause.isPending}>
              {t(($) => $.tenant.pauseAgent)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Card>
  );
}

function ScopeRequestDialog({
  agentId,
  currentScope,
  open,
  onOpenChange,
  onError,
}: {
  agentId: string;
  currentScope: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onError: (error: unknown) => void;
}) {
  const { t } = useT("tenant");
  const createRequest = useCreateScopeChangeRequest();
  const [scopeType, setScopeType] = useState<string>(
    currentScope === "tenant" ? "workspace" : "tenant",
  );
  const [scopeId, setScopeId] = useState("");
  const [reason, setReason] = useState("");
  const [error, setError] = useState<unknown>(null);

  async function handleSubmit() {
    setError(null);
    if (!scopeId.trim()) return;
    try {
      await createRequest.mutateAsync({
        agentId,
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
      onError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.scopeChangeTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.tenant.selfApprovalNote)}</DialogDescription>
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
            <Label htmlFor="agent-scope-target-id">{t(($) => $.tenant.targetScopeId)}</Label>
            <Input
              id="agent-scope-target-id"
              value={scopeId}
              onChange={(e) => setScopeId(e.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.tenant.targetScopeIdHint)}
            </p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="agent-scope-reason">{t(($) => $.tenant.reason)}</Label>
            <Textarea
              id="agent-scope-reason"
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
            {t(($) => $.tenant.requestScopeChange)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function TransferAgentDialog({
  agentId,
  open,
  onOpenChange,
  onError,
}: {
  agentId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onError: (error: unknown) => void;
}) {
  const { t } = useT("tenant");
  const transfer = useAgentTransferAction();
  const [toUserId, setToUserId] = useState("");
  const [reason, setReason] = useState("");
  const [error, setError] = useState<unknown>(null);

  async function handleSubmit() {
    setError(null);
    if (!toUserId.trim()) return;
    try {
      await transfer.mutateAsync({
        action: "create",
        agentId,
        to_user_id: toUserId.trim(),
        reason: reason.trim() || undefined,
      });
      toast.success(t(($) => $.tenant.settingsSaved));
      onOpenChange(false);
      setToUserId("");
      setReason("");
    } catch (err) {
      setError(err);
      onError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.transferTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.workspace.personalAgentTenantNote)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="agent-transfer-user">{t(($) => $.tenant.transferTo)}</Label>
            <Input
              id="agent-transfer-user"
              value={toUserId}
              onChange={(e) => setToUserId(e.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="agent-transfer-reason">{t(($) => $.tenant.reason)}</Label>
            <Textarea
              id="agent-transfer-reason"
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
          <Button onClick={() => void handleSubmit()} disabled={!toUserId.trim() || transfer.isPending}>
            {t(($) => $.tenant.transferAgent)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
