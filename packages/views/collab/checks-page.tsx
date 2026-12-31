"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, Plus, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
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
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useAuthStore } from "@multica/core/auth";
import {
  GATE_PROOF_TYPES,
  GATE_SUBJECT_KINDS,
  collabGateListOptions,
  collabGateOptions,
  collabKeys,
  CollabTemplateRecordSchema,
  createIdempotencyKey,
  COLLAB_UUID_PATTERN,
  gateActualExecutor,
  gateBlockedRoles,
  gateCanReopen,
  gateIsAgentSubmitted,
  gateIsExempt,
  gateIsPaused,
  gateIsPending,
  gateIsSequential,
  gateMissingEvidence,
  gateProofOf,
  gateRoleStatus,
  gateRoleUsers,
  gateSamePersonRestriction,
  gateSelfCheckAllowed,
  gateVoteEligibility,
  gateVoteIsSodOverride,
  isCollabDeniedError,
  isCollabRevConflictError,
  makeGateSubject,
  useReopenCollabGate,
  useSubmitCollabGate,
  useVoteCollabGate,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type CollabScopeKind,
  type GateActor,
  type GateActorKind,
  type GateListView,
  type GateProof,
  type GateProofType,
  type GateRecord,
  type GateRecordResult,
  type GateReturnTarget,
  type GateSubjectKind,
  type GateVoteResult,
} from "@multica/core/collab";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { tenantQueryKey, useCurrentTenantId } from "@multica/core/tenant/store";
import {
  collabRequirementDetailOptions,
  collabTemplateOptions,
  type CollabCacheContext,
} from "@multica/core/collab/t10/queries";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useT } from "../i18n";
import { TenantConsoleShell } from "../tenant/shell";
import {
  availableScopes,
  defaultScopeKind,
  identityFor,
  useCollabText,
} from "./helpers";
import {
  EntityPicker,
  OpenCombobox,
  pickedId,
  pickerScopeFromIds,
  singleValue,
} from "./pickers";
import { pickerSourceFingerprint } from "./pickers/fingerprint";
import type { PickerLoadInput, PickerOption, PickerPage, PickerScope } from "@multica/core/collab/pickers";
import {
  gateResultBadgeVariant,
  gateRoleStatusLabel,
  gateRoleStatusVariant,
  gateVoteBadgeVariant,
  shortId,
  useGateErrorText,
} from "./gate-helpers";

type LooseText = (key: string, options?: Record<string, unknown>) => string;

const WORKSPACE_ONLY_PROJECT = "__workspace_only__";
const RESULT_FILTERS: GateRecordResult[] = [
  "pending",
  "partially_passed",
  "passed",
  "returned",
  "rejected",
  "exempt",
  "paused",
  "superseded",
];

function labelFrom(text: LooseText, key: string, fallback: string): string {
  const value = text(key);
  return value === key ? fallback || "—" : value;
}

function formatTimestamp(value: string | null | undefined): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toISOString().slice(0, 16).replace("T", " ");
}

function actorLabel(actor: GateActor | null | undefined): string {
  if (!actor) return "—";
  const name = actor.name?.trim();
  if (name) return name;
  return actor.id ? shortId(actor.id) : "—";
}

function proofTypeLabel(text: LooseText, proof: GateProof): string {
  return labelFrom(text, `checks.proofTypes.${proof.type}`, proof.type);
}

function sourceLabel(text: LooseText, source: string): string {
  if (!source) return "—";
  return labelFrom(text, `checks.sources.${source}`, source);
}

export interface CollabChecksPageProps {
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  /** Identity kind for the signed-in actor; agents can submit but not vote. */
  actorKind?: GateActorKind;
  permissionVersion?: string | number | null;
  canRead?: boolean;
  projectOptions?: Array<{ id: string; label: string }>;
  selectedProjectId?: string | null;
  projectListLoading?: boolean;
  onProjectChange?: (projectId: string | null) => void;
  onPermissionRefresh?: () => void | Promise<void>;
}

interface VoteTarget {
  record: GateRecord;
  action: GateVoteResult;
}

export function CollabChecksPage({
  tenantId,
  workspaceId,
  projectId,
  userId,
  actorKind = "user",
  permissionVersion,
  canRead = true,
  projectOptions,
  selectedProjectId,
  projectListLoading,
  onProjectChange,
  onPermissionRefresh,
}: CollabChecksPageProps) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useGateErrorText();
  const queryClient = useQueryClient();
  const authUserId = useAuthStore((s) => s.user?.id ?? null);
  const resolvedUserId = userId ?? authUserId;

  const scopes = React.useMemo(
    () => availableScopes(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const initialKind = defaultScopeKind(workspaceId, projectId);
  const [scopeKind, setScopeKind] = React.useState<CollabScopeKind>(initialKind);
  const scope = React.useMemo(
    () => scopes.find((item) => item.kind === scopeKind) ?? scopes[0]!,
    [scopes, scopeKind],
  );
  const pickerScope = React.useMemo(
    () => pickerScopeFromIds(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const scopeKeyStr = `${scope.kind}:${scope.tenant_id}:${scope.workspace_id ?? ""}:${scope.project_id ?? ""}`;
  const scopeKeyRef = React.useRef(scopeKeyStr);
  scopeKeyRef.current = scopeKeyStr;

  const [permissionEpoch, setPermissionEpoch] = React.useState(0);
  const [permissionDenied, setPermissionDenied] = React.useState(false);
  const permissionBlocked = !canRead || permissionDenied;

  const identity = React.useMemo(
    () =>
      identityFor(
        resolvedUserId,
        tenantId,
        workspaceId,
        projectId,
        permissionVersion,
        permissionEpoch,
      ),
    [resolvedUserId, tenantId, workspaceId, projectId, permissionVersion, permissionEpoch],
  );

  const [view, setView] = React.useState<GateListView>("to_me");
  const [statusFilter, setStatusFilter] = React.useState<"all" | GateRecordResult>("all");
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [voteTarget, setVoteTarget] = React.useState<VoteTarget | null>(null);
  const [reopenTarget, setReopenTarget] = React.useState<GateRecord | null>(null);
  const [submitOpen, setSubmitOpen] = React.useState(false);

  const listParams = React.useMemo(
    () => ({
      view,
      status:
        view !== "to_me" && statusFilter !== "all" ? statusFilter : undefined,
      enabled: !permissionBlocked,
    }),
    [view, statusFilter, permissionBlocked],
  );
  const listQuery = useQuery(collabGateListOptions(identity, scope, listParams));
  const detailQuery = useQuery(
    collabGateOptions(identity, scope, selectedId ?? "", !!selectedId && !permissionBlocked),
  );
  const records = React.useMemo(() => listQuery.data ?? [], [listQuery.data]);
  const selectedRecord = React.useMemo(() => {
    if (!selectedId) return null;
    return (
      detailQuery.data ?? records.find((record) => record.id === selectedId) ?? null
    );
  }, [selectedId, detailQuery.data, records]);

  const submitMutation = useSubmitCollabGate(identity, scope);
  const voteMutation = useVoteCollabGate(identity, scope);
  const reopenMutation = useReopenCollabGate(identity, scope);
  const pending =
    submitMutation.isPending || voteMutation.isPending || reopenMutation.isPending;

  React.useEffect(() => {
    setSelectedId(null);
    setVoteTarget(null);
    setReopenTarget(null);
    setSubmitOpen(false);
    setStatusFilter("all");
    setPermissionDenied(false);
  }, [scopeKeyStr]);

  React.useEffect(() => {
    if (isCollabDeniedError(listQuery.error)) setPermissionDenied(true);
  }, [listQuery.error]);

  function refreshPermissions() {
    setPermissionDenied(false);
    setPermissionEpoch((value) => value + 1);
    void queryClient.invalidateQueries({ queryKey: collabKeys.all() });
    void onPermissionRefresh?.();
  }

  function refreshAll() {
    void listQuery.refetch();
    if (selectedId) void detailQuery.refetch();
  }

  async function handleVote(record: GateRecord, input: CollabGateVoteInput): Promise<void> {
    try {
      const saved = await voteMutation.mutateAsync({
        id: record.id,
        input,
        rev: record.rev,
        idempotencyKey: createIdempotencyKey(),
      });
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setSelectedId(saved.id);
      setVoteTarget(null);
      toast.success(
        input.result === "pass"
          ? t(($) => $.checks.actions.voteSuccessPass)
          : input.result === "return"
            ? t(($) => $.checks.actions.voteSuccessReturn)
            : t(($) => $.checks.actions.voteSuccessReject),
      );
    } catch (err) {
      if (isCollabRevConflictError(err)) {
        void listQuery.refetch();
        void detailQuery.refetch();
      }
      throw err;
    }
  }

  async function handleSubmit(input: GateSubmitDraft): Promise<void> {
    const created = await submitMutation.mutateAsync({
      input: { ...input, scope },
      idempotencyKey: createIdempotencyKey(),
    });
    if (scopeKeyRef.current !== scopeKeyStr) return;
    setSubmitOpen(false);
    setSelectedId(created.id);
    setView("all");
    toast.success(t(($) => $.checks.actions.submitSuccess));
  }

  async function handleReopen(record: GateRecord): Promise<void> {
    try {
      const saved = await reopenMutation.mutateAsync({
        id: record.id,
        rev: record.rev,
        idempotencyKey: createIdempotencyKey(),
      });
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setReopenTarget(null);
      setSelectedId(saved.id);
      toast.success(t(($) => $.checks.actions.reopenSuccess));
    } catch (err) {
      if (isCollabRevConflictError(err)) {
        void listQuery.refetch();
        void detailQuery.refetch();
      }
      throw err;
    }
  }

  const scopeLabel = text(`scopeLabel.${scope.kind}`);
  const scopeItems = scopes.map((item) => ({
    value: item.kind,
    label: text(`scopeLabel.${item.kind}`),
  }));
  const projectPickerOptions = React.useMemo<PickerOption[]>(
    () =>
      (projectOptions ?? []).map((project) => ({
        kind: "project",
        id: project.id,
        label: project.label,
      })),
    [projectOptions],
  );
  const loadProjects = React.useCallback(
    async (input: PickerLoadInput): Promise<PickerPage> => {
      const q = (input.q ?? "").trim().toLowerCase();
      const list = projectPickerOptions.filter(
        (option) =>
          !q ||
          option.label.toLowerCase().includes(q) ||
          option.id.toLowerCase().includes(q),
      );
      const limit = input.limit ?? 20;
      const offset = Math.max(0, Number.parseInt(input.cursor ?? "0", 10) || 0);
      return {
        items: list.slice(offset, offset + limit),
        nextCursor: offset + limit < list.length ? String(offset + limit) : null,
      };
    },
    [projectPickerOptions],
  );
  const resolveProject = React.useCallback(
    async (id: string): Promise<PickerOption | null> =>
      projectPickerOptions.find((option) => option.id === id) ?? null,
    [projectPickerOptions],
  );
  const statusItems = [
    { value: "all", label: t(($) => $.checks.allStatuses) },
    ...RESULT_FILTERS.map((result) => ({
      value: result,
      label: text(`checks.results.${result}`),
    })),
  ];
  const empty = records.length === 0;
  const emptyTitle =
    view === "to_me"
      ? t(($) => $.checks.emptyPending)
      : view === "submitted"
        ? t(($) => $.checks.emptySubmitted)
        : view === "pending"
          ? t(($) => $.checks.emptyActive)
          : t(($) => $.checks.emptyAll);
  const emptyDescription =
    view === "to_me"
      ? t(($) => $.checks.emptyPendingDesc)
      : view === "submitted"
        ? t(($) => $.checks.emptySubmittedDesc)
        : view === "pending"
          ? t(($) => $.checks.emptyActiveDesc)
          : t(($) => $.checks.emptyAllDesc);

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="font-heading text-title font-semibold">
            {t(($) => $.checks.title)}
          </h1>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.checks.subtitle)}
          </p>
          {scopes.length === 1 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.scopeFixed, { scope: scopeLabel })}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {onProjectChange ? (
            <div className="flex items-center gap-2">
              <span className="text-caption text-muted-foreground">
                {t(($) => $.projectContext)}
              </span>
              <EntityPicker
                id="check-project-context"
                kind="project"
                scope={pickerScope}
                workspaceId={workspaceId}
                value={singleValue("project", selectedProjectId)}
                onChange={(next) => onProjectChange(pickedId(next) || null)}
                load={loadProjects}
                resolve={resolveProject}
                cacheKey={pickerSourceFingerprint(`projects:${projectListLoading ? "loading" : "ready"}`, projectPickerOptions)}
                placeholder={t(($) => $.projectContextWorkspaceOnly)}
                aria-label={t(($) => $.projectContext)}
                disabled={projectListLoading}
                className="w-64"
                data-testid="check-project-picker"
              />
            </div>
          ) : null}
          {scopes.length > 1 ? (
            <div className="flex items-center gap-2">
              <span className="text-caption text-muted-foreground">
                {t(($) => $.scope)}
              </span>
              <Select
                items={scopeItems}
                value={scope.kind}
                onValueChange={(value) =>
                  setScopeKind(String(value ?? scope.kind) as CollabScopeKind)
                }
              >
                <SelectTrigger aria-label={t(($) => $.scope)} className="w-52">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {scopeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          ) : null}
        </div>
      </div>

      {permissionBlocked ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.checks.alerts.permissionDeniedTitle)}</AlertTitle>
          <AlertDescription>
            <span>{t(($) => $.checks.alerts.permissionDeniedDesc)}</span>
            <Button
              size="sm"
              variant="outline"
              className="ml-2"
              onClick={refreshPermissions}
            >
              <RefreshCw className="size-4" />
              {t(($) => $.refreshPermissions)}
            </Button>
          </AlertDescription>
        </Alert>
      ) : (
        <Card>
          <CardHeader>
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="flex flex-col gap-1">
                <CardTitle>{t(($) => $.checks.listTitle)}</CardTitle>
                <CardDescription>{t(($) => $.checks.listDescription)}</CardDescription>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button size="sm" variant="outline" onClick={refreshAll}>
                  <RefreshCw className="size-4" />
                  {t(($) => $.checks.refresh)}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={pending}
                  onClick={() => setSubmitOpen(true)}
                >
                  <Plus className="size-4" />
                  {t(($) => $.checks.submit)}
                </Button>
              </div>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <Tabs
                value={view}
                onValueChange={(value) => {
                  const next = value as GateListView;
                  setView(next);
                  if (next === "to_me") setStatusFilter("all");
                }}
              >
                <TabsList>
                  <TabsTrigger value="to_me">
                    {t(($) => $.checks.views.to_me)}
                  </TabsTrigger>
                  <TabsTrigger value="pending">
                    {t(($) => $.checks.views.pending)}
                  </TabsTrigger>
                  <TabsTrigger value="submitted">
                    {t(($) => $.checks.views.submitted)}
                  </TabsTrigger>
                  <TabsTrigger value="all">{t(($) => $.checks.views.all)}</TabsTrigger>
                </TabsList>
              </Tabs>
              {view !== "to_me" ? (
                <div className="flex items-center gap-2">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.checks.statusFilter)}
                  </span>
                  <Select
                    items={statusItems}
                    value={statusFilter}
                    onValueChange={(value) =>
                      setStatusFilter(String(value ?? "all") as "all" | GateRecordResult)
                    }
                  >
                    <SelectTrigger
                      aria-label={t(($) => $.checks.statusFilter)}
                      className="w-44"
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {statusItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              ) : null}
            </div>
          </CardHeader>
          <CardContent>
            {listQuery.isLoading ? (
              <p className="text-caption text-muted-foreground" role="status">
                {t(($) => $.checks.loading)}
              </p>
            ) : listQuery.error ? (
              <Alert variant="destructive">
                <AlertCircle />
                <AlertTitle>{t(($) => $.checks.loadError)}</AlertTitle>
                <AlertDescription>
                  <span>{errorText(listQuery.error)}</span>
                  <Button
                    size="sm"
                    variant="outline"
                    className="ml-2"
                    onClick={() => void listQuery.refetch()}
                  >
                    {t(($) => $.checks.retry)}
                  </Button>
                </AlertDescription>
              </Alert>
            ) : empty ? (
              <div className="flex flex-col items-start gap-1 py-2">
                <p className="text-label font-medium">{emptyTitle}</p>
                <p className="text-caption text-muted-foreground">{emptyDescription}</p>
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t(($) => $.checks.columns.subject)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.stage)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.round)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.result)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.submittedBy)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.checkers)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.updated)}</TableHead>
                    <TableHead>{t(($) => $.checks.columns.actions)}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {records.map((record) => {
                    const eligibility = gateVoteEligibility(record, {
                      id: resolvedUserId ?? "",
                      kind: actorKind,
                    });
                    const blockedRoles = gateBlockedRoles(record);
                    const agentSubmitted = gateIsAgentSubmitted(record);
                    return (
                      <TableRow key={record.id}>
                        <TableCell>
                          <div className="flex flex-col gap-1">
                            <span className="font-medium">
                              {record.subject_title.trim() || shortId(record.subject.id)}
                            </span>
                            <span className="font-mono text-caption text-muted-foreground">
                              {labelFrom(
                                text,
                                `checks.subjectKinds.${record.subject.kind}`,
                                record.subject.kind,
                              )}{" "}
                              · {record.subject.id}
                            </span>
                            <div className="flex flex-wrap items-center gap-1">
                              {agentSubmitted ? (
                                <Badge variant="info">
                                  {t(($) => $.checks.badges.agentSubmitted)}
                                </Badge>
                              ) : null}
                              {gateIsExempt(record) ? (
                                <Badge variant="info">
                                  {t(($) => $.checks.badges.exempt)}
                                </Badge>
                              ) : null}
                              {blockedRoles.length > 0 ? (
                                <Badge variant="destructive">
                                  {t(($) => $.checks.badges.blocked)}
                                </Badge>
                              ) : null}
                            </div>
                          </div>
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-col">
                            <span>{record.stage_name || record.stage}</span>
                            <span className="font-mono text-caption text-muted-foreground">
                              {record.stage}
                            </span>
                          </div>
                        </TableCell>
                        <TableCell className="tabular-nums">{record.round}</TableCell>
                        <TableCell>
                          <Badge variant={gateResultBadgeVariant(record.result)}>
                            {text(`checks.results.${record.result}`)}
                          </Badge>
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-col items-start gap-1">
                            <span>{actorLabel(record.submitted_by)}</span>
                            {agentSubmitted ? (
                              <Badge variant="neutral">
                                {t(($) => $.checks.actorKinds.agent)}
                              </Badge>
                            ) : null}
                          </div>
                        </TableCell>
                        <TableCell>
                          {record.roles.length === 0 ? (
                            <span className="text-caption text-muted-foreground">—</span>
                          ) : (
                            <div className="flex flex-col items-start gap-1">
                              {record.roles.map((role) => (
                                <div key={role.role} className="flex items-center gap-1">
                                  <span className="text-caption">{role.role}</span>
                                  <Badge
                                    size="sm"
                                    variant={gateRoleStatusVariant(
                                      gateRoleStatus(record, role),
                                    )}
                                  >
                                    {gateRoleStatusLabel(text, record, role)}
                                  </Badge>
                                </div>
                              ))}
                            </div>
                          )}
                        </TableCell>
                        <TableCell className="text-caption text-muted-foreground">
                          {formatTimestamp(record.updated_at)}
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-wrap items-center gap-1">
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => setSelectedId(record.id)}
                            >
                              {t(($) => $.checks.actions.view)}
                            </Button>
                            {eligibility.allowed ? (
                              <>
                                <Button
                                  size="sm"
                                  onClick={() =>
                                    setVoteTarget({ record, action: "pass" })
                                  }
                                >
                                  {t(($) => $.checks.actions.pass)}
                                </Button>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  onClick={() =>
                                    setVoteTarget({ record, action: "return" })
                                  }
                                >
                                  {t(($) => $.checks.actions.return)}
                                </Button>
                              </>
                            ) : null}
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
      )}

      <Dialog
        open={!!selectedId}
        onOpenChange={(open) => {
          if (!open) setSelectedId(null);
        }}
      >
        <DialogContent className="max-h-[85%] max-w-3xl overflow-y-auto">
          {selectedRecord ? (
            <GateDetailBody
              record={selectedRecord}
              loading={detailQuery.isFetching && !detailQuery.data}
              detailError={detailQuery.error}
              onRetryDetail={() => void detailQuery.refetch()}
              actorId={resolvedUserId}
              actorKind={actorKind}
              onVote={(action) =>
                setVoteTarget({ record: selectedRecord, action })
              }
              onReopen={() => setReopenTarget(selectedRecord)}
              onClose={() => setSelectedId(null)}
            />
          ) : detailQuery.isLoading ? (
            <p className="text-caption text-muted-foreground" role="status">
              {t(($) => $.checks.detail.loading)}
            </p>
          ) : detailQuery.error ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.checks.detail.loadError)}</AlertTitle>
              <AlertDescription>
                <span>{errorText(detailQuery.error)}</span>
              </AlertDescription>
            </Alert>
          ) : null}
        </DialogContent>
      </Dialog>

      {voteTarget ? (
        <VoteDialog
          key={`${voteTarget.record.id}:${voteTarget.action}`}
          record={voteTarget.record}
          action={voteTarget.action}
          actorId={resolvedUserId}
          pending={voteMutation.isPending}
          onClose={() => setVoteTarget(null)}
          onSubmit={(input) => handleVote(voteTarget.record, input)}
        />
      ) : null}

      {reopenTarget ? (
        <ReopenDialog
          key={reopenTarget.id}
          record={reopenTarget}
          pending={reopenMutation.isPending}
          onClose={() => setReopenTarget(null)}
          onSubmit={() => handleReopen(reopenTarget)}
        />
      ) : null}

      <SubmitGateDialog
        key={submitOpen ? "open" : "closed"}
        open={submitOpen}
        actorKind={actorKind}
        scope={pickerScope}
        workspaceId={workspaceId}
        cacheContext={identity}
        pending={submitMutation.isPending}
        onClose={() => setSubmitOpen(false)}
        onSubmit={handleSubmit}
      />
    </div>
  );
}

type GateSubmitDraft = Omit<CollabGateSubmitInput, "scope">;

function GateAlertList({
  record,
  actorId,
  actorKind,
}: {
  record: GateRecord;
  actorId: string | null | undefined;
  actorKind: GateActorKind;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const alerts: Array<{ key: string; title: string; description?: string }> = [];

  if (actorKind === "agent") {
    alerts.push({
      key: "agent-identity",
      title: t(($) => $.checks.alerts.agentIdentity),
    });
  }
  if (gateIsExempt(record)) {
    const basis =
      record.basis.trim() ||
      record.allow_basis.trim() ||
      record.source.trim();
    alerts.push({
      key: "exempt",
      title: t(($) => $.checks.alerts.exemptTitle),
      description: t(($) => $.checks.alerts.exemptBasis, {
        basis: sourceLabel(text, basis),
      }),
    });
  }
  if (gateIsPaused(record)) {
    alerts.push({
      key: "paused",
      title: t(($) => $.checks.alerts.pausedTitle),
      description: t(($) => $.checks.alerts.pausedDesc),
    });
  }
  if (gateIsSequential(record) && gateIsPending(record)) {
    alerts.push({
      key: "sequential",
      title: t(($) => $.checks.alerts.sequentialTitle),
      description: t(($) => $.checks.alerts.sequentialDesc),
    });
  }
  for (const blocked of gateBlockedRoles(record)) {
    alerts.push({
      key: `blocked-${blocked.role}`,
      title: t(($) => $.checks.alerts.blockedRoleTitle, { role: blocked.role }),
      description:
        blocked.reason === "ROLE_FORBIDDEN"
          ? t(($) => $.checks.alerts.forbidden, { role: blocked.role })
          : t(($) => $.checks.alerts.unmapped, { role: blocked.role }),
    });
  }
  if (gateSamePersonRestriction(record)) {
    const executorName =
      record.submitted_by?.kind === "user"
        ? actorLabel(record.submitted_by)
        : shortId(gateActualExecutor(record));
    alerts.push({
      key: "sod",
      title: t(($) => $.checks.alerts.sodBlocked, {
        name: executorName,
      }),
    });
  }
  if (gateSelfCheckAllowed(record)) {
    alerts.push({
      key: "sod-off",
      title: t(($) => $.checks.alerts.sodOff),
    });
  }
  if (gateIsAgentSubmitted(record)) {
    alerts.push({
      key: "agent-submitted",
      title: t(($) => $.checks.alerts.agentSubmitted),
    });
  }
  if (gateMissingEvidence(record)) {
    alerts.push({
      key: "evidence",
      title: t(($) => $.checks.alerts.evidenceMissing),
    });
  }
  if (gateIsPending(record)) {
    const eligibility = gateVoteEligibility(record, {
      id: actorId ?? "",
      kind: actorKind,
    });
    if (!eligibility.allowed) {
      if (eligibility.reason === "already_voted") {
        alerts.push({
          key: "already-voted",
          title: t(($) => $.checks.alerts.alreadyVoted),
        });
      } else if (eligibility.reason === "not_resolver") {
        alerts.push({
          key: "not-resolver",
          title: t(($) => $.checks.alerts.notResolver),
        });
      } else if (eligibility.reason === "sequential") {
        alerts.push({
          key: "sequential-wait",
          title: t(($) => $.checks.alerts.sequentialWait),
        });
      }
    }
  }

  if (alerts.length === 0) return null;
  return (
    <div className="flex flex-col gap-2">
      {alerts.map((alert) => (
        <Alert
          key={alert.key}
          variant={
            alert.key.startsWith("blocked-") || alert.key === "sod"
              ? "destructive"
              : "default"
          }
        >
          <AlertTitle>{alert.title}</AlertTitle>
          {alert.description ? (
            <AlertDescription>{alert.description}</AlertDescription>
          ) : null}
        </Alert>
      ))}
    </div>
  );
}

function GateDetailBody({
  record,
  loading,
  detailError,
  onRetryDetail,
  actorId,
  actorKind,
  onVote,
  onReopen,
  onClose,
  readOnly = false,
}: {
  record: GateRecord;
  loading: boolean;
  detailError: unknown;
  onRetryDetail: () => void;
  actorId: string | null | undefined;
  actorKind: GateActorKind;
  onVote: (action: GateVoteResult) => void;
  onReopen: () => void;
  onClose: () => void;
  readOnly?: boolean;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useGateErrorText();
  const eligibility = gateVoteEligibility(record, {
    id: actorId ?? "",
    kind: actorKind,
  });
  const snapshot = record.snapshot;
  const agentSubmitted = gateIsAgentSubmitted(record);
  const subjectTitle = record.subject_title.trim() || shortId(record.subject.id);
  const yesNo = (value: boolean) =>
    value ? t(($) => $.checks.detail.yes) : t(($) => $.checks.detail.no);

  return (
    <>
      <DialogHeader>
        <DialogTitle>{subjectTitle}</DialogTitle>
        <DialogDescription>
          {record.stage_name || record.stage} · {record.stage}
        </DialogDescription>
      </DialogHeader>

      {loading ? (
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.checks.detail.loading)}
        </p>
      ) : null}
      {detailError ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertDescription>
            <span>{errorText(detailError)}</span>
            <Button size="sm" variant="outline" className="ml-2" onClick={onRetryDetail}>
              {t(($) => $.checks.retry)}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      <GateAlertList record={record} actorId={actorId} actorKind={actorKind} />

      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={gateResultBadgeVariant(record.result)}>
          {text(`checks.results.${record.result}`)}
        </Badge>
        {agentSubmitted ? (
          <Badge variant="info">{t(($) => $.checks.badges.agentSubmitted)}</Badge>
        ) : null}
        {gateIsExempt(record) ? (
          <Badge variant="info">{t(($) => $.checks.badges.exempt)}</Badge>
        ) : null}
        <span className="font-mono text-caption text-muted-foreground">
          {record.id}
        </span>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <DetailField label={t(($) => $.checks.detail.subject)}>
          {labelFrom(text, `checks.subjectKinds.${record.subject.kind}`, record.subject.kind)} ·{" "}
          <span className="font-mono">{record.subject.id}</span>
        </DetailField>
        <DetailField label={t(($) => $.checks.detail.stage)}>
          {record.stage_name || record.stage}{" "}
          <span className="font-mono text-caption text-muted-foreground">
            ({record.stage})
          </span>
        </DetailField>
        <DetailField label={t(($) => $.checks.detail.template)}>
          {record.template_id ? (
            <>
              <span className="font-mono">{shortId(record.template_id)}</span>
              {record.template_version > 0 ? (
                <>
                  {" "}
                  ·{" "}
                  {t(($) => $.list.versionRev, {
                    version: record.template_version,
                    rev: record.template_rev,
                  })}
                </>
              ) : null}
            </>
          ) : (
            "—"
          )}
        </DetailField>
        <DetailField label={t(($) => $.checks.detail.source)}>
          {sourceLabel(text, record.source || (gateIsExempt(record) ? "exempt" : ""))}
          {record.basis && record.basis !== record.source ? (
            <>
              {" "}
              · {t(($) => $.checks.detail.resolutionBasis)}:{" "}
              {sourceLabel(text, record.basis)}
            </>
          ) : null}
        </DetailField>
        <DetailField label={t(($) => $.checks.detail.submittedBy)}>
          <span>{actorLabel(record.submitted_by)}</span>
          {agentSubmitted ? (
            <Badge variant="neutral" className="ml-1">
              {t(($) => $.checks.actorKinds.agent)}
            </Badge>
          ) : null}
          {record.submitted_at ? (
            <span className="ml-1 text-caption text-muted-foreground">
              {formatTimestamp(record.submitted_at)}
            </span>
          ) : null}
        </DetailField>
        {record.submitted_by_user ? (
          <DetailField label={t(($) => $.checks.detail.effectiveUser)}>
            <span className="font-mono">{record.submitted_by_user}</span>
          </DetailField>
        ) : null}
        <DetailField label={t(($) => $.checks.detail.actualExecutor)}>
          {record.actual_executor_user_id ? (
            <span className="font-mono">{record.actual_executor_user_id}</span>
          ) : (
            t(($) => $.checks.detail.notRecorded)
          )}
        </DetailField>
        <DetailField label={t(($) => $.checks.detail.actualChecker)}>
          {record.decided_by ? (
            <>
              <span className="font-mono">{shortId(record.decided_by)}</span>
              {record.decided_at ? (
                <span className="ml-1 text-caption text-muted-foreground">
                  {formatTimestamp(record.decided_at)}
                </span>
              ) : null}
            </>
          ) : (
            "—"
          )}
        </DetailField>
        {record.next_stage ? (
          <DetailField label={t(($) => $.checks.detail.nextStage)}>
            {record.next_stage}
          </DetailField>
        ) : null}
        {record.return_to ? (
          <DetailField label={t(($) => $.checks.detail.returnTo)}>
            {labelFrom(
              text,
              `gatesTab.returnToOptions.${record.return_to}`,
              record.return_to,
            )}
          </DetailField>
        ) : null}
        {record.returned_stage ? (
          <DetailField label={t(($) => $.checks.detail.returnedStage)}>
            {record.returned_stage}
          </DetailField>
        ) : null}
        {record.previous_gate_id ? (
          <DetailField label={t(($) => $.checks.detail.previousRound)}>
            <span className="font-mono">{record.previous_gate_id}</span>
          </DetailField>
        ) : null}
        <DetailField label={t(($) => $.checks.detail.round)}>
          {record.round}
        </DetailField>
        {record.reason ? (
          <DetailField label={t(($) => $.checks.detail.reason)}>
            {record.reason}
          </DetailField>
        ) : null}
      </div>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">{t(($) => $.checks.detail.config)}</h3>
        <div className="grid gap-2 sm:grid-cols-2">
          <DetailField label={t(($) => $.checks.detail.countersignMode)}>
            {labelFrom(
              text,
              `gatesTab.countersignModeOptions.${snapshot.countersign_mode}`,
              snapshot.countersign_mode,
            )}
          </DetailField>
          <DetailField label={t(($) => $.checks.detail.evidenceRequired)}>
            {yesNo(snapshot.evidence_required)}
          </DetailField>
          <DetailField label={t(($) => $.checks.detail.allowExempt)}>
            {yesNo(snapshot.allow_exempt)}
          </DetailField>
          <DetailField label={t(($) => $.checks.detail.separationOfDuties)}>
            {yesNo(snapshot.separation_of_duties)}
          </DetailField>
          <DetailField label={t(($) => $.checks.detail.handoverRequired)}>
            {yesNo(snapshot.handover_required)}
          </DetailField>
          <DetailField label={t(($) => $.checks.detail.returnTarget)}>
            {labelFrom(
              text,
              `gatesTab.returnToOptions.${snapshot.return_to}`,
              snapshot.return_to,
            )}
          </DetailField>
        </div>
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">{t(($) => $.checks.detail.roles)}</h3>
        {record.roles.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.checks.detail.noRoles)}
          </p>
        ) : (
          <div className="flex flex-col gap-2">
            {record.roles.map((role) => {
              const users = gateRoleUsers(role);
              const status = gateRoleStatus(record, role);
              return (
                <div
                  key={role.role}
                  className="flex flex-col gap-2 rounded-input border border-border p-3"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <span className="font-medium">{role.role}</span>
                      <Badge variant={gateRoleStatusVariant(status)}>
                        {gateRoleStatusLabel(text, record, role)}
                      </Badge>
                    </div>
                    <span className="text-caption text-muted-foreground">
                      {t(($) => $.checks.detail.roleSource)}:{" "}
                      {sourceLabel(text, role.source || "none")}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-1">
                    <span className="text-caption text-muted-foreground">
                      {t(($) => $.checks.detail.roleResolution)}:
                    </span>
                    {users.length === 0 ? (
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.checks.detail.noChecker)}
                      </span>
                    ) : (
                      users.map((user) => (
                        <Badge key={user} variant="neutral" className="font-mono">
                          {shortId(user)}
                        </Badge>
                      ))
                    )}
                  </div>
                  {role.votes.length === 0 ? (
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.checks.detail.noVotes)}
                    </p>
                  ) : (
                    <ul className="flex flex-col gap-1">
                      {role.votes.map((vote, index) => (
                        <li
                          key={`${vote.actor_id}-${vote.round}-${index}`}
                          className="flex flex-col gap-1 rounded-md border border-border p-2"
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant={gateVoteBadgeVariant(vote.result)}>
                              {text(`checks.voteResults.${vote.result}`)}
                            </Badge>
                            <span className="text-caption">{vote.role || role.role}</span>
                            <span className="text-caption text-muted-foreground">
                              {actorLabel({
                                kind: vote.actor_kind,
                                id: vote.actor_id,
                                name: vote.actor_name,
                              })}
                              {vote.round ? ` · R${vote.round}` : ""}
                            </span>
                            {vote.voted_at ? (
                              <span className="text-caption text-muted-foreground">
                                {formatTimestamp(vote.voted_at)}
                              </span>
                            ) : null}
                          </div>
                          {vote.reason ? (
                            <p className="text-caption">{vote.reason}</p>
                          ) : null}
                          {vote.separation_of_duties_override ? (
                            <p className="text-caption text-muted-foreground">
                              {t(($) => $.checks.detail.sodOverride)}:{" "}
                              {vote.separation_of_duties_override_basis ||
                                "stage_gate.separation_of_duties=false"}
                            </p>
                          ) : null}
                          {vote.return_to ? (
                            <p className="text-caption text-muted-foreground">
                              {t(($) => $.checks.detail.returnTo)}:{" "}
                              {labelFrom(
                                text,
                                `gatesTab.returnToOptions.${vote.return_to}`,
                                vote.return_to,
                              )}
                            </p>
                          ) : null}
                          {vote.proof && vote.proof.ref.trim() ? (
                            <ProofLine proof={vote.proof} />
                          ) : null}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">{t(($) => $.checks.detail.evidence)}</h3>
        {record.evidence.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.checks.detail.noEvidence)}
          </p>
        ) : (
          <ul className="flex flex-col gap-1">
            {record.evidence.map((proof, index) => (
              <li key={`${proof.type}-${proof.ref}-${index}`}>
                <ProofLine proof={proof} />
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">
          {t(($) => $.checks.detail.submissions)}
        </h3>
        {record.submissions.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.checks.detail.noSubmissions)}
          </p>
        ) : (
          <ul className="flex flex-col gap-2">
            {record.submissions.map((submission) => (
              <li
                key={submission.id || `${submission.round}`}
                className="flex flex-col gap-1 rounded-input border border-border p-2"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="neutral">
                    {t(($) => $.checks.detail.submissionRound, {
                      round: submission.round,
                    })}
                  </Badge>
                  <span className="text-caption">
                    {actorLabel(submission.submitted_by)}
                  </span>
                  {submission.submitted_by?.kind === "agent" ? (
                    <Badge variant="info">{t(($) => $.checks.actorKinds.agent)}</Badge>
                  ) : null}
                  {submission.submitted_at ? (
                    <span className="text-caption text-muted-foreground">
                      {formatTimestamp(submission.submitted_at)}
                    </span>
                  ) : null}
                </div>
                {submission.proofs.length === 0 ? (
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.checks.detail.noEvidence)}
                  </span>
                ) : (
                  <ul className="flex flex-col gap-1">
                    {submission.proofs.map((proof, index) => (
                      <li key={`${proof.type}-${proof.ref}-${index}`}>
                        <ProofLine proof={proof} />
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>

      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          {t(($) => $.checks.detail.close)}
        </Button>
        {!readOnly && gateCanReopen(record) ? (
          <Button variant="outline" onClick={onReopen}>
            {t(($) => $.checks.actions.reopen)}
          </Button>
        ) : null}
        {!readOnly && eligibility.allowed ? (
          <>
            <Button variant="outline" onClick={() => onVote("return")}>
              {t(($) => $.checks.actions.return)}
            </Button>
            <Button variant="destructive" onClick={() => onVote("reject")}>
              {t(($) => $.checks.actions.reject)}
            </Button>
            <Button onClick={() => onVote("pass")}>
              {t(($) => $.checks.actions.pass)}
            </Button>
          </>
        ) : null}
      </DialogFooter>
    </>
  );
}

function DetailField({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-caption text-muted-foreground">{label}</span>
      <span className="text-body">{children}</span>
    </div>
  );
}

function ProofLine({ proof }: { proof: GateProof }) {
  const text = useCollabText();
  return (
    <span className="flex flex-wrap items-center gap-1 text-caption">
      <Badge size="sm" variant="outline">
        {proofTypeLabel(text, proof)}
      </Badge>
      <span className="break-all font-mono">{proof.ref}</span>
      {proof.note ? (
        <span className="text-muted-foreground">· {proof.note}</span>
      ) : null}
    </span>
  );
}

function VoteDialog({
  record,
  action,
  actorId,
  pending,
  onClose,
  onSubmit,
}: {
  record: GateRecord;
  action: GateVoteResult;
  actorId: string | null | undefined;
  pending: boolean;
  onClose: () => void;
  onSubmit: (input: CollabGateVoteInput) => Promise<void>;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useGateErrorText();
  const configReturnTo: GateReturnTarget = record.snapshot.return_to;
  const [reason, setReason] = React.useState("");
  const [returnTo, setReturnTo] = React.useState<GateReturnTarget>(configReturnTo);
  const [proofType, setProofType] = React.useState<GateProofType>("link");
  const [proofRef, setProofRef] = React.useState("");
  const [proofNote, setProofNote] = React.useState("");
  const [validation, setValidation] = React.useState<string | null>(null);
  const [error, setError] = React.useState<unknown>(null);

  const sodOverride = gateVoteIsSodOverride(record, actorId);
  const sequential = gateIsSequential(record);
  const reasonRequired = action !== "pass" || sodOverride;
  const returnOptions: GateReturnTarget[] =
    configReturnTo === "previous" ? ["current", "previous"] : ["current"];
  const proofTypeItems = GATE_PROOF_TYPES.map((type) => ({
    value: type,
    label: text(`checks.proofTypes.${type}`),
  }));
  const returnItems = returnOptions.map((target) => ({
    value: target,
    label: text(`gatesTab.returnToOptions.${target}`),
  }));
  const title =
    action === "pass"
      ? t(($) => $.checks.actions.votePassTitle)
      : action === "return"
        ? t(($) => $.checks.actions.voteReturnTitle)
        : t(($) => $.checks.actions.voteRejectTitle);

  async function submit() {
    setValidation(null);
    setError(null);
    if (reasonRequired && !reason.trim()) {
      setValidation(
        sodOverride && action === "pass"
          ? t(($) => $.checks.actions.sodOverrideReasonRequiredError)
          : t(($) => $.checks.actions.commentRequiredError),
      );
      return;
    }
    const input: CollabGateVoteInput = {
      result: action,
      reason: reason.trim() || undefined,
    };
    if (action === "return") input.returnTo = returnTo;
    if (proofRef.trim()) {
      input.proof = gateProofOf(proofType, proofRef, proofNote);
    }
    try {
      await onSubmit(input);
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {t(($) => $.checks.actions.voteDesc, {
              stage: record.stage_name || record.stage,
            })}
          </DialogDescription>
        </DialogHeader>
        {sodOverride ? (
          <Alert>
            <AlertTitle>{t(($) => $.checks.alerts.sodOverride)}</AlertTitle>
            <AlertDescription>
              {t(($) => $.checks.alerts.sodOverrideDesc)}
            </AlertDescription>
          </Alert>
        ) : null}
        {sequential ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.checks.actions.sequentialHint)}
          </p>
        ) : null}
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-1">
            <Label htmlFor="gate-vote-reason">
              {reasonRequired
                ? t(($) => $.checks.actions.comment)
                : t(($) => $.checks.actions.commentOptional)}
            </Label>
            <Textarea
              id="gate-vote-reason"
              value={reason}
              onChange={(event) => setReason(event.target.value)}
              rows={3}
            />
          </div>
          {action === "return" && returnOptions.length > 1 ? (
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-vote-return-to">
                {t(($) => $.checks.actions.returnTo)}
              </Label>
              <Select
                items={returnItems}
                value={returnTo}
                onValueChange={(value) =>
                  setReturnTo(String(value ?? configReturnTo) as GateReturnTarget)
                }
              >
                <SelectTrigger
                  id="gate-vote-return-to"
                  aria-label={t(($) => $.checks.actions.returnTo)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {returnItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          ) : null}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-vote-proof-type">
                {t(($) => $.checks.actions.proofType)}
              </Label>
              <Select
                items={proofTypeItems}
                value={proofType}
                onValueChange={(value) =>
                  setProofType(String(value ?? "link") as GateProofType)
                }
              >
                <SelectTrigger
                  id="gate-vote-proof-type"
                  aria-label={t(($) => $.checks.actions.proofType)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {proofTypeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-vote-proof-ref">
                {t(($) => $.checks.actions.proofRef)}
              </Label>
              <Input
                id="gate-vote-proof-ref"
                value={proofRef}
                onChange={(event) => setProofRef(event.target.value)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="gate-vote-proof-note">
              {t(($) => $.checks.actions.proofNote)}
            </Label>
            <Input
              id="gate-vote-proof-note"
              value={proofNote}
              onChange={(event) => setProofNote(event.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.checks.actions.proofHint)}
            </p>
          </div>
          {validation || error ? (
            <Alert variant="destructive">
              <AlertDescription>{validation ?? errorText(error)}</AlertDescription>
            </Alert>
          ) : null}
        </div>
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={onClose}>
            {t(($) => $.checks.actions.cancel)}
          </Button>
          <Button
            variant={action === "reject" ? "destructive" : "default"}
            disabled={pending}
            onClick={() => void submit()}
          >
            {pending
              ? t(($) => $.checks.actions.submitting)
              : t(($) => $.checks.actions.submitVote)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function SubmitGateDialog({
  open,
  actorKind,
  scope,
  workspaceId,
  cacheContext,
  pending,
  onClose,
  onSubmit,
}: {
  open: boolean;
  actorKind: GateActorKind;
  scope: PickerScope | null;
  workspaceId?: string | null;
  cacheContext: CollabCacheContext;
  pending: boolean;
  onClose: () => void;
  onSubmit: (input: GateSubmitDraft) => Promise<void>;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useGateErrorText();
  const [subjectKind, setSubjectKind] = React.useState<GateSubjectKind>("requirement");
  const [subjectId, setSubjectId] = React.useState("");
  const [stage, setStage] = React.useState("");
  const [actualExecutor, setActualExecutor] = React.useState("");
  const [proofType, setProofType] = React.useState<GateProofType>("link");
  const [proofRef, setProofRef] = React.useState("");
  const [proofNote, setProofNote] = React.useState("");
  const [validation, setValidation] = React.useState<string | null>(null);
  const [error, setError] = React.useState<unknown>(null);

  const cleanSubjectId = subjectId.trim().toLowerCase();
  const subjectValid =
    subjectKind === "requirement" && COLLAB_UUID_PATTERN.test(cleanSubjectId);
  const requirementQuery = useQuery({
    ...collabRequirementDetailOptions(cleanSubjectId, cacheContext),
    enabled: open && subjectValid,
  });
  const requirement = requirementQuery.data?.data ?? null;
  const boundTemplateId = requirement?.template_id?.trim() ?? "";
  const templateQuery = useQuery({
    ...collabTemplateOptions(boundTemplateId, cacheContext),
    enabled: open && subjectValid && !!boundTemplateId,
  });
  const activeStages = React.useMemo(() => {
    const raw = templateQuery.data?.data;
    if (!raw || !boundTemplateId || raw.id !== boundTemplateId) return [];
    const parsed = CollabTemplateRecordSchema.safeParse(raw);
    if (!parsed.success) return [];
    const out: string[] = [];
    const seen = new Set<string>();
    for (const gate of parsed.data.gates) {
      if (gate.enabled === false) continue;
      const stage = gate.stage.trim();
      if (!stage || seen.has(stage)) continue;
      seen.add(stage);
      out.push(stage);
    }
    return out;
  }, [templateQuery.data, boundTemplateId]);
  const stagesLoading =
    subjectValid &&
    (requirementQuery.isLoading ||
      (!!boundTemplateId && templateQuery.isLoading));
  const stagesUnavailable =
    subjectValid &&
    !stagesLoading &&
    (requirementQuery.isError ||
      templateQuery.isError ||
      !requirement ||
      !boundTemplateId ||
      activeStages.length === 0);

  React.useEffect(() => {
    if (!stage) return;
    if (stagesLoading) return;
    if (!activeStages.includes(stage.trim())) setStage("");
  }, [stage, activeStages, stagesLoading]);

  const kindItems = GATE_SUBJECT_KINDS.map((kind) => ({
    value: kind,
    label: text(`checks.subjectKinds.${kind}`),
  }));
  const proofTypeItems = GATE_PROOF_TYPES.map((type) => ({
    value: type,
    label: text(`checks.proofTypes.${type}`),
  }));

  async function submit() {
    setValidation(null);
    setError(null);
    if (!subjectId.trim()) {
      setValidation(t(($) => $.checks.actions.subjectIdRequired));
      return;
    }
    if (!COLLAB_UUID_PATTERN.test(subjectId.trim().toLowerCase())) {
      setValidation(t(($) => $.checks.actions.subjectIdInvalid));
      return;
    }
    if (stagesLoading) {
      setValidation(t(($) => $.checks.actions.stageLoading));
      return;
    }
    if (stagesUnavailable) {
      setValidation(t(($) => $.checks.actions.stageUnavailable));
      return;
    }
    if (!stage.trim()) {
      setValidation(t(($) => $.checks.actions.stageRequired));
      return;
    }
    if (!activeStages.includes(stage.trim())) {
      setValidation(t(($) => $.checks.actions.stageInvalid));
      return;
    }
    if (
      actorKind === "agent" &&
      actualExecutor.trim() &&
      !COLLAB_UUID_PATTERN.test(actualExecutor.trim().toLowerCase())
    ) {
      setValidation(t(($) => $.checks.actions.actualExecutorInvalid));
      return;
    }
    const input: GateSubmitDraft = {
      subject: makeGateSubject(subjectKind, subjectId.trim().toLowerCase()),
      stage: stage.trim(),
    };
    if (actorKind === "agent" && actualExecutor.trim()) {
      input.actualExecutorUserId = actualExecutor.trim().toLowerCase();
    }
    if (proofRef.trim()) {
      input.proof = gateProofOf(proofType, proofRef, proofNote);
    }
    try {
      await onSubmit(input);
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !pending) onClose();
      }}
    >
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.checks.actions.submitTitle)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.checks.actions.submitDesc)}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-submit-kind">
                {t(($) => $.checks.actions.subjectKind)}
              </Label>
              <Select
                items={kindItems}
                value={subjectKind}
                onValueChange={(value) =>
                  setSubjectKind(String(value ?? "requirement") as GateSubjectKind)
                }
              >
                <SelectTrigger
                  id="gate-submit-kind"
                  aria-label={t(($) => $.checks.actions.subjectKind)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {kindItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-submit-subject">
                {t(($) => $.checks.actions.subjectId)}
              </Label>
              <EntityPicker
                id="gate-submit-subject"
                kind="requirement"
                scope={scope}
                workspaceId={workspaceId}
                value={singleValue("requirement", subjectId)}
                onChange={(next) => {
                  setSubjectId(pickedId(next));
                  setStage("");
                  setValidation(null);
                }}
                aria-label={t(($) => $.checks.actions.subjectId)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="gate-submit-stage">
              {t(($) => $.checks.actions.stage)}
            </Label>
            <OpenCombobox
              key={`gate-submit-stage-${subjectId}`}
              id="gate-submit-stage"
              value={stage}
              onChange={(next) => {
                setStage(Array.isArray(next) ? next[0] ?? "" : next);
                setValidation(null);
              }}
              options={activeStages}
              allowCustom={false}
              disabled={
                pending ||
                !subjectValid ||
                stagesLoading ||
                stagesUnavailable ||
                activeStages.length === 0
              }
              placeholder={
                !subjectValid
                  ? t(($) => $.checks.actions.stageSelectRequirement)
                  : stagesLoading
                    ? t(($) => $.checks.actions.stageLoading)
                    : stagesUnavailable
                      ? t(($) => $.checks.actions.stageUnavailable)
                      : t(($) => $.checks.actions.stageSelectPlaceholder)
              }
              aria-label={t(($) => $.checks.actions.stage)}
            />
            {stagesUnavailable ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.checks.actions.stageUnavailable)}
              </p>
            ) : null}
          </div>
          {actorKind === "agent" ? (
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-submit-actual-executor">
                {t(($) => $.checks.actions.actualExecutor)}
              </Label>
              <EntityPicker
                id="gate-submit-actual-executor"
                kind="user"
                scope={scope}
                workspaceId={workspaceId}
                value={singleValue("user", actualExecutor)}
                onChange={(next) => setActualExecutor(pickedId(next))}
                aria-label={t(($) => $.checks.actions.actualExecutor)}
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.checks.actions.actualExecutorHint)}
              </p>
            </div>
          ) : null}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-submit-proof-type">
                {t(($) => $.checks.actions.proofType)}
              </Label>
              <Select
                items={proofTypeItems}
                value={proofType}
                onValueChange={(value) =>
                  setProofType(String(value ?? "link") as GateProofType)
                }
              >
                <SelectTrigger
                  id="gate-submit-proof-type"
                  aria-label={t(($) => $.checks.actions.proofType)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {proofTypeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="gate-submit-proof-ref">
                {t(($) => $.checks.actions.proofRef)}
              </Label>
              <Input
                id="gate-submit-proof-ref"
                value={proofRef}
                onChange={(event) => setProofRef(event.target.value)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="gate-submit-proof-note">
              {t(($) => $.checks.actions.proofNote)}
            </Label>
            <Input
              id="gate-submit-proof-note"
              value={proofNote}
              onChange={(event) => setProofNote(event.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.checks.actions.proofHint)}
            </p>
          </div>
          {validation || error ? (
            <Alert variant="destructive">
              <AlertDescription>{validation ?? errorText(error)}</AlertDescription>
            </Alert>
          ) : null}
        </div>
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={onClose}>
            {t(($) => $.checks.actions.cancel)}
          </Button>
          <Button disabled={pending} onClick={() => void submit()}>
            {pending
              ? t(($) => $.checks.actions.submitting)
              : t(($) => $.checks.actions.submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ReopenDialog({
  record,
  pending,
  onClose,
  onSubmit,
}: {
  record: GateRecord;
  pending: boolean;
  onClose: () => void;
  onSubmit: () => Promise<void>;
}) {
  const { t } = useT("collab");
  const errorText = useGateErrorText();
  const [error, setError] = React.useState<unknown>(null);

  async function submit() {
    setError(null);
    try {
      await onSubmit();
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.checks.actions.reopenTitle)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.checks.actions.reopenDesc, {
              stage: record.stage_name || record.stage,
            })}
          </DialogDescription>
        </DialogHeader>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.checks.actions.reopenHint)}
        </p>
        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{errorText(error)}</AlertDescription>
          </Alert>
        ) : null}
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={onClose}>
            {t(($) => $.checks.actions.cancel)}
          </Button>
          <Button disabled={pending} onClick={() => void submit()}>
            {pending
              ? t(($) => $.checks.actions.submitting)
              : t(($) => $.checks.actions.reopenConfirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export interface CollabGateDetailDialogProps {
  gateId: string | null;
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  permissionVersion?: string | number | null;
  onClose: () => void;
}

/**
 * Read-only stage-gate detail opened from a notice jump link
 * (`/{slug}/collab/reviews?gate_id=...`). Reuses the checks detail body so the
 * deep-linked record matches the one shown on the checks page.
 */
export function CollabGateDetailDialog({
  gateId,
  tenantId,
  workspaceId,
  projectId,
  userId,
  permissionVersion,
  onClose,
}: CollabGateDetailDialogProps) {
  const { t } = useT("collab");
  const errorText = useGateErrorText();
  const authUserId = useAuthStore((s) => s.user?.id ?? null);
  const resolvedUserId = userId ?? authUserId;
  const scopes = React.useMemo(
    () => availableScopes(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const kind = defaultScopeKind(workspaceId, projectId);
  const scope = React.useMemo(
    () => scopes.find((item) => item.kind === kind) ?? scopes[0]!,
    [scopes, kind],
  );
  const identity = React.useMemo(
    () =>
      identityFor(
        resolvedUserId,
        tenantId,
        workspaceId,
        projectId,
        permissionVersion,
        0,
      ),
    [resolvedUserId, tenantId, workspaceId, projectId, permissionVersion],
  );
  const detailQuery = useQuery(
    collabGateOptions(identity, scope, gateId ?? "", !!gateId),
  );

  return (
    <Dialog
      open={!!gateId}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="max-h-[85%] max-w-3xl overflow-y-auto">
        {detailQuery.data ? (
          <GateDetailBody
            record={detailQuery.data}
            loading={detailQuery.isFetching}
            detailError={detailQuery.error}
            onRetryDetail={() => void detailQuery.refetch()}
            actorId={resolvedUserId}
            actorKind="user"
            onVote={() => {}}
            onReopen={() => {}}
            onClose={onClose}
            readOnly
          />
        ) : detailQuery.isLoading ? (
          <p className="text-caption text-muted-foreground" role="status">
            {t(($) => $.checks.detail.loading)}
          </p>
        ) : detailQuery.error ? (
          <Alert variant="destructive">
            <AlertCircle />
            <AlertTitle>{t(($) => $.checks.detail.loadError)}</AlertTitle>
            <AlertDescription>
              <span>{errorText(detailQuery.error)}</span>
            </AlertDescription>
          </Alert>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}

export function TenantCollabChecksPage({ tenantId }: { tenantId: string }) {
  const queryClient = useQueryClient();
  return (
    <TenantConsoleShell tenantId={tenantId} section="collabChecks">
      {({ isAdmin }) => (
        <CollabChecksPage
          tenantId={tenantId}
          canRead={isAdmin}
          onPermissionRefresh={() => {
            void queryClient.invalidateQueries({ queryKey: tenantQueryKey(tenantId) });
          }}
        />
      )}
    </TenantConsoleShell>
  );
}

export function WorkspaceCollabChecksPage() {
  const workspace = useCurrentWorkspace();
  const tenantId = useCurrentTenantId();
  const queryClient = useQueryClient();
  const member = useCurrentMember(workspace?.id ?? "");
  const { t } = useT("collab");
  const [projectId, setProjectId] = React.useState<string | null>(null);

  const projectsQuery = useQuery({
    ...projectListOptions(workspace?.id ?? ""),
    enabled: !!workspace?.id,
  });
  const projects = React.useMemo(
    () => (projectsQuery.data ?? []).filter((project) => !project.archived_at),
    [projectsQuery.data],
  );
  const selectedProject = projects.find((project) => project.id === projectId) ?? null;

  React.useEffect(() => {
    setProjectId(null);
  }, [workspace?.id]);

  if (!workspace || !tenantId) {
    return (
      <div className="mx-auto w-full max-w-6xl px-6 py-10">
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.checks.title)}
        </p>
      </div>
    );
  }

  const projectOptions = projects.map((project) => ({
    id: project.id,
    label: project.title.trim() || project.id,
  }));

  return (
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <CollabChecksPage
        key={selectedProject?.id ?? WORKSPACE_ONLY_PROJECT}
        tenantId={tenantId}
        workspaceId={workspace.id}
        projectId={selectedProject?.id ?? null}
        userId={member.userId}
        projectOptions={projectOptions}
        selectedProjectId={selectedProject?.id ?? null}
        projectListLoading={projectsQuery.isLoading}
        onProjectChange={(nextProjectId) => setProjectId(nextProjectId)}
        onPermissionRefresh={() => {
          void queryClient.invalidateQueries({
            queryKey: workspaceKeys.members(workspace.id),
          });
        }}
      />
    </div>
  );
}
