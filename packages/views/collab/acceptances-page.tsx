"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, Plus, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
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
  ACCEPTANCE_KINDS,
  ACCEPTANCE_PROOF_TYPES,
  ACCEPTANCE_RESULTS,
  ACCEPTANCE_VIEWS,
  COLLAB_UUID_PATTERN,
  acceptanceDecideEligibility,
  acceptanceHistoryFor,
  acceptanceIsFallbackSource,
  acceptanceProofOf,
  acceptanceRequiresReason,
  buildFlowProgress,
  collabAcceptanceListOptions,
  collabAcceptanceOptions,
  collabGateListOptions,
  collabKeys,
  collabTemplateListOptions,
  createIdempotencyKey,
  isCollabDeniedError,
  isCollabRevConflictError,
  makeAcceptanceSubject,
  useCreateCollabAcceptance,
  useDecideCollabAcceptance,
  type AcceptanceDecisionResult,
  type AcceptanceKind,
  type AcceptanceListView,
  type AcceptanceProof,
  type AcceptanceProofType,
  type AcceptanceRecord,
  type AcceptanceResult,
  type CollabAcceptanceDecideInput,
  type CollabScopeKind,
  type FlowProgress,
  type FlowProgressStep,
} from "@multica/core/collab";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { tenantQueryKey, useCurrentTenantId } from "@multica/core/tenant/store";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useT } from "../i18n";
import { useOptionalNavigation } from "../navigation";
import { TenantConsoleShell } from "../tenant/shell";
import {
  acceptanceKindBadgeVariant,
  acceptanceResultBadgeVariant,
  shortAcceptanceId,
  useAcceptanceErrorText,
} from "./acceptance-helpers";
import {
  availableScopes,
  defaultScopeKind,
  identityFor,
  useCollabText,
} from "./helpers";
import { shortId } from "./gate-helpers";
import {
  EntityPicker,
  OpenCombobox,
  multiValue,
  pickedId,
  pickedIds,
  pickerScopeFromIds,
  singleValue,
} from "./pickers";
import { pickerSourceFingerprint } from "./pickers/fingerprint";
import type { PickerLoadInput, PickerOption, PickerPage, PickerScope } from "@multica/core/collab/pickers";

type LooseText = (key: string, options?: Record<string, unknown>) => string;
type BadgeVariant = NonNullable<BadgeProps["variant"]>;

const WORKSPACE_ONLY_PROJECT = "__workspace_only__";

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

function recordUsesFallbackChain(
  record: Pick<AcceptanceRecord, "kind" | "source" | "fallback_source">,
): boolean {
  return (
    record.kind === "final_acceptance" &&
    (acceptanceIsFallbackSource(record.source) ||
      acceptanceIsFallbackSource(record.fallback_source))
  );
}

function userLabel(userId: string | null | undefined): string {
  const value = (userId ?? "").trim();
  if (!value) return "—";
  return value.length > 12 ? value.slice(0, 8) : value;
}

export interface CollabAcceptancesPageProps {
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  /** Identity kind for the signed-in actor; agents can view but never decide. */
  actorKind?: "user" | "agent";
  permissionVersion?: string | number | null;
  canRead?: boolean;
  projectOptions?: Array<{ id: string; label: string }>;
  selectedProjectId?: string | null;
  projectListLoading?: boolean;
  onProjectChange?: (projectId: string | null) => void;
  onPermissionRefresh?: () => void | Promise<void>;
  /** Deep-link selection from a notice jump (`?acceptance_id=`). */
  initialSelectedId?: string | null;
}

interface DecideTarget {
  record: AcceptanceRecord;
  result: AcceptanceDecisionResult;
}

export function CollabAcceptancesPage({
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
  initialSelectedId,
}: CollabAcceptancesPageProps) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useAcceptanceErrorText();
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

  const [view, setView] = React.useState<AcceptanceListView>("to_me");
  const [statusFilter, setStatusFilter] = React.useState<"all" | AcceptanceResult>("all");
  const [kindFilter, setKindFilter] = React.useState<"all" | AcceptanceKind>("all");
  const resolvedInitialSelectedId = initialSelectedId?.trim() || null;
  const [selectedId, setSelectedId] = React.useState<string | null>(resolvedInitialSelectedId);
  React.useEffect(() => {
    if (resolvedInitialSelectedId) setSelectedId(resolvedInitialSelectedId);
  }, [resolvedInitialSelectedId]);
  const [decideTarget, setDecideTarget] = React.useState<DecideTarget | null>(null);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [flowInput, setFlowInput] = React.useState("");
  const [flowSubjectId, setFlowSubjectId] = React.useState("");
  const [flowValidation, setFlowValidation] = React.useState<string | null>(null);

  const listParams = React.useMemo(
    () => ({
      view,
      status:
        view !== "to_me" && statusFilter !== "all" ? statusFilter : undefined,
      kind: kindFilter !== "all" ? kindFilter : undefined,
      enabled: !permissionBlocked,
    }),
    [view, statusFilter, kindFilter, permissionBlocked],
  );
  const listQuery = useQuery(collabAcceptanceListOptions(identity, scope, listParams));
  const detailQuery = useQuery(
    collabAcceptanceOptions(identity, scope, selectedId ?? "", !!selectedId && !permissionBlocked),
  );
  const records = React.useMemo(() => listQuery.data ?? [], [listQuery.data]);
  const selectedRecord = React.useMemo(() => {
    if (!selectedId) return null;
    return (
      detailQuery.data ?? records.find((record) => record.id === selectedId) ?? null
    );
  }, [selectedId, detailQuery.data, records]);
  const selectedHistory = React.useMemo(() => {
    if (!selectedRecord) return [];
    const history = acceptanceHistoryFor(records, selectedRecord);
    if (history.every((item) => item.id !== selectedRecord.id)) {
      return [...history, selectedRecord].sort((a, b) => a.round - b.round);
    }
    return history;
  }, [records, selectedRecord]);

  const flowEnabled = !!flowSubjectId && !permissionBlocked;
  const progressTemplatesQuery = useQuery(
    collabTemplateListOptions(identity, scope, { enabled: flowEnabled || createOpen }),
  );
  const progressGatesQuery = useQuery({
    ...collabGateListOptions(identity, scope, {
      view: "all",
      subjectId: flowSubjectId || undefined,
      enabled: flowEnabled,
    }),
  });
  const progressAcceptancesQuery = useQuery(
    collabAcceptanceListOptions(identity, scope, {
      view: "all",
      subjectId: flowSubjectId || undefined,
      enabled: flowEnabled,
    }),
  );
  const progressTemplate = React.useMemo(() => {
    const templates = progressTemplatesQuery.data ?? [];
    return (
      templates.find((template) => template.type === "requirement") ??
      templates.find((template) => template.type === "") ??
      templates[0] ??
      null
    );
  }, [progressTemplatesQuery.data]);
  const progress = React.useMemo<FlowProgress | null>(() => {
    if (!flowSubjectId) return null;
    return buildFlowProgress({
      template: progressTemplate,
      gates: progressGatesQuery.data ?? [],
      acceptances: progressAcceptancesQuery.data ?? [],
      subjectId: flowSubjectId,
    });
  }, [
    flowSubjectId,
    progressTemplate,
    progressGatesQuery.data,
    progressAcceptancesQuery.data,
  ]);
  const progressLoading =
    flowEnabled &&
    (progressGatesQuery.isLoading ||
      progressAcceptancesQuery.isLoading ||
      progressTemplatesQuery.isLoading);
  const progressError =
    progressGatesQuery.error ?? progressAcceptancesQuery.error ?? progressTemplatesQuery.error;

  const createMutation = useCreateCollabAcceptance(identity, scope);
  const decideMutation = useDecideCollabAcceptance(identity, scope);
  const pending = createMutation.isPending || decideMutation.isPending;

  const previousScopeKeyRef = React.useRef(scopeKeyStr);
  React.useEffect(() => {
    if (previousScopeKeyRef.current === scopeKeyStr) return;
    previousScopeKeyRef.current = scopeKeyStr;
    setSelectedId(resolvedInitialSelectedId);
    setDecideTarget(null);
    setCreateOpen(false);
    setStatusFilter("all");
    setKindFilter("all");
    setPermissionDenied(false);
    setFlowSubjectId("");
    setFlowValidation(null);
  }, [scopeKeyStr, resolvedInitialSelectedId]);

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
    if (flowSubjectId) {
      void progressGatesQuery.refetch();
      void progressAcceptancesQuery.refetch();
    }
  }

  async function handleDecide(
    record: AcceptanceRecord,
    input: CollabAcceptanceDecideInput,
  ): Promise<void> {
    try {
      const saved = await decideMutation.mutateAsync({
        id: record.id,
        input,
        rev: record.rev,
        idempotencyKey: createIdempotencyKey(),
      });
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setSelectedId(saved.id);
      setDecideTarget(null);
      toast.success(
        input.result === "passed"
          ? t(($) => $.acceptances.actions.decisionSuccessPassed)
          : input.result === "returned"
            ? t(($) => $.acceptances.actions.decisionSuccessReturned)
            : t(($) => $.acceptances.actions.decisionSuccessRejected),
      );
    } catch (err) {
      if (isCollabRevConflictError(err)) {
        void listQuery.refetch();
        void detailQuery.refetch();
      }
      throw err;
    }
  }

  async function handleCreate(input: {
    subjectId: string;
    key?: string;
    kind: AcceptanceKind;
    name?: string;
    criteria?: string;
    roles?: string[];
    assignees?: string[];
    proof?: AcceptanceProof | null;
  }): Promise<void> {
    const created = await createMutation.mutateAsync({
      input: {
        scope,
        subject: makeAcceptanceSubject(input.subjectId),
        key: input.key,
        kind: input.kind,
        name: input.name,
        criteria: input.criteria,
        roles: input.roles,
        assignees: input.assignees,
        proof: input.proof,
      },
      idempotencyKey: createIdempotencyKey(),
    });
    if (scopeKeyRef.current !== scopeKeyStr) return;
    setCreateOpen(false);
    setView("all");
    setStatusFilter("all");
    setKindFilter("all");
    setSelectedId(created.id);
    toast.success(t(($) => $.acceptances.actions.createSuccess));
  }

  function showFlowForSubject(subjectId: string) {
    const value = subjectId.trim();
    setFlowInput(value);
    setFlowValidation(null);
    setFlowSubjectId(value);
  }

  function lookupFlow() {
    const value = flowInput.trim();
    if (!value) {
      setFlowValidation(t(($) => $.acceptances.flow.validationRequired));
      return;
    }
    if (!COLLAB_UUID_PATTERN.test(value)) {
      setFlowValidation(t(($) => $.acceptances.flow.validationInvalid));
      return;
    }
    setFlowValidation(null);
    setFlowSubjectId(value);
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
  const roleSuggestions = React.useMemo(() => {
    const set = new Set<string>();
    for (const template of progressTemplatesQuery.data ?? []) {
      for (const acceptance of template.acceptances ?? []) {
        for (const role of acceptance.roles ?? []) if (role.trim()) set.add(role.trim());
      }
      for (const gate of template.gates ?? []) {
        for (const role of gate.roles ?? []) if (role.trim()) set.add(role.trim());
      }
    }
    for (const record of records) {
      for (const role of record.roles ?? []) if (role.trim()) set.add(role.trim());
    }
    return [...set];
  }, [progressTemplatesQuery.data, records]);
  const statusItems = [
    { value: "all", label: t(($) => $.acceptances.allStatuses) },
    ...ACCEPTANCE_RESULTS.map((result) => ({
      value: result,
      label: text(`acceptances.results.${result}`),
    })),
  ];
  const kindItems = [
    { value: "all", label: t(($) => $.acceptances.allKinds) },
    ...ACCEPTANCE_KINDS.map((kind) => ({
      value: kind,
      label: text(`acceptances.kinds.${kind}`),
    })),
  ];
  const empty = records.length === 0;
  const emptyTitle =
    view === "to_me"
      ? t(($) => $.acceptances.emptyPending)
      : view === "submitted"
        ? t(($) => $.acceptances.emptySubmitted)
        : view === "pending"
          ? t(($) => $.acceptances.emptyActive)
          : t(($) => $.acceptances.emptyAll);
  const emptyDescription =
    view === "to_me"
      ? t(($) => $.acceptances.emptyPendingDesc)
      : view === "submitted"
        ? t(($) => $.acceptances.emptySubmittedDesc)
        : view === "pending"
          ? t(($) => $.acceptances.emptyActiveDesc)
          : t(($) => $.acceptances.emptyAllDesc);

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="font-heading text-title font-semibold">
            {t(($) => $.acceptances.title)}
          </h1>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.subtitle)}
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
                id="acceptance-project-context"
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
                data-testid="acceptance-project-picker"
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

      {actorKind === "agent" ? (
        <Alert>
          <AlertTitle>{t(($) => $.acceptances.alerts.agentReadonlyTitle)}</AlertTitle>
          <AlertDescription>{t(($) => $.acceptances.alerts.agentReadonlyDesc)}</AlertDescription>
        </Alert>
      ) : null}

      {permissionBlocked ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.acceptances.alerts.permissionDeniedTitle)}</AlertTitle>
          <AlertDescription>
            <span>{t(($) => $.acceptances.alerts.permissionDeniedDesc)}</span>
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
        <>
          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="flex flex-col gap-1">
                  <CardTitle>{t(($) => $.acceptances.listTitle)}</CardTitle>
                  <CardDescription>{t(($) => $.acceptances.listDescription)}</CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="outline" onClick={refreshAll}>
                    <RefreshCw className="size-4" />
                    {t(($) => $.acceptances.refresh)}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={pending}
                    onClick={() => setCreateOpen(true)}
                  >
                    <Plus className="size-4" />
                    {t(($) => $.acceptances.create)}
                  </Button>
                </div>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                <Tabs
                  value={view}
                  onValueChange={(value) => {
                    const next = value as AcceptanceListView;
                    setView(next);
                    if (next === "to_me") setStatusFilter("all");
                  }}
                >
                  <TabsList>
                    {ACCEPTANCE_VIEWS.map((item) => (
                      <TabsTrigger key={item} value={item}>
                        {text(`acceptances.views.${item}`)}
                      </TabsTrigger>
                    ))}
                  </TabsList>
                </Tabs>
                <div className="flex flex-wrap items-center gap-2">
                  <div className="flex items-center gap-2">
                    <span className="text-caption text-muted-foreground">
                      {t(($) => $.acceptances.kindFilter)}
                    </span>
                    <Select
                      items={kindItems}
                      value={kindFilter}
                      onValueChange={(value) =>
                        setKindFilter(String(value ?? "all") as "all" | AcceptanceKind)
                      }
                    >
                      <SelectTrigger
                        aria-label={t(($) => $.acceptances.kindFilter)}
                        className="w-44"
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
                  {view !== "to_me" ? (
                    <div className="flex items-center gap-2">
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.acceptances.statusFilter)}
                      </span>
                      <Select
                        items={statusItems}
                        value={statusFilter}
                        onValueChange={(value) =>
                          setStatusFilter(String(value ?? "all") as "all" | AcceptanceResult)
                        }
                      >
                        <SelectTrigger
                          aria-label={t(($) => $.acceptances.statusFilter)}
                          className="w-40"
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
              </div>
            </CardHeader>
            <CardContent>
              {listQuery.isLoading ? (
                <p className="text-caption text-muted-foreground" role="status">
                  {t(($) => $.acceptances.loading)}
                </p>
              ) : listQuery.error ? (
                <Alert variant="destructive">
                  <AlertCircle />
                  <AlertTitle>{t(($) => $.acceptances.loadError)}</AlertTitle>
                  <AlertDescription>
                    <span>{errorText(listQuery.error)}</span>
                    <Button
                      size="sm"
                      variant="outline"
                      className="ml-2"
                      onClick={() => void listQuery.refetch()}
                    >
                      {t(($) => $.acceptances.retry)}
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
                      <TableHead>{t(($) => $.acceptances.columns.subject)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.acceptance)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.round)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.result)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.assignees)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.source)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.updated)}</TableHead>
                      <TableHead>{t(($) => $.acceptances.columns.actions)}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {records.map((record) => {
                      const eligibility = acceptanceDecideEligibility(record, {
                        id: resolvedUserId ?? "",
                        kind: actorKind,
                      });
                      return (
                        <TableRow key={record.id}>
                          <TableCell>
                            <div className="flex flex-col gap-1">
                              <span className="font-medium">
                                {labelFrom(
                                  text,
                                  `acceptances.subjectKinds.${record.subject.kind}`,
                                  record.subject.kind,
                                )}
                              </span>
                              <span className="font-mono text-caption text-muted-foreground">
                                {record.subject.id}
                              </span>
                            </div>
                          </TableCell>
                          <TableCell>
                            <div className="flex flex-col items-start gap-1">
                              <span className="font-medium">{record.name || record.key}</span>
                              <div className="flex flex-wrap items-center gap-1">
                                <Badge variant={acceptanceKindBadgeVariant(record.kind)}>
                                  {text(`acceptances.kinds.${record.kind}`)}
                                </Badge>
                                {record.key ? (
                                  <span className="font-mono text-caption text-muted-foreground">
                                    {record.key}
                                  </span>
                                ) : null}
                              </div>
                            </div>
                          </TableCell>
                          <TableCell className="tabular-nums">{record.round}</TableCell>
                          <TableCell>
                            <Badge variant={acceptanceResultBadgeVariant(record.status)}>
                              {text(`acceptances.results.${record.status}`)}
                            </Badge>
                          </TableCell>
                          <TableCell>
                            {record.assignees.length === 0 ? (
                              <span className="text-caption text-muted-foreground">—</span>
                            ) : (
                              <div className="flex flex-wrap gap-1">
                                {record.assignees.map((assignee) => (
                                  <Badge
                                    key={assignee}
                                    variant="neutral"
                                    className="font-mono"
                                    title={assignee}
                                  >
                                    {userLabel(assignee)}
                                  </Badge>
                                ))}
                              </div>
                            )}
                          </TableCell>
                          <TableCell>
                            <div className="flex flex-col items-start gap-1">
                              <span className="text-caption">
                                {labelFrom(
                                  text,
                                  `acceptances.sources.${record.source}`,
                                  record.source || "—",
                                )}
                              </span>
                              {recordUsesFallbackChain(record) ? (
                                <Badge variant="info">
                                  {t(($) => $.acceptances.badges.fallback)}
                                </Badge>
                              ) : null}
                            </div>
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
                                {t(($) => $.acceptances.actions.view)}
                              </Button>
                              {eligibility.allowed ? (
                                <>
                                  <Button
                                    size="sm"
                                    onClick={() =>
                                      setDecideTarget({ record, result: "passed" })
                                    }
                                  >
                                    {t(($) => $.acceptances.actions.decidePass)}
                                  </Button>
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    onClick={() =>
                                      setDecideTarget({ record, result: "returned" })
                                    }
                                  >
                                    {t(($) => $.acceptances.actions.decideReturn)}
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

          <FlowProgressCard
            pickerScope={pickerScope}
            workspaceId={workspaceId}
            input={flowInput}
            validation={flowValidation}
            loading={progressLoading}
            error={progressError}
            progress={progress}
            errorText={errorText}
            onInputChange={setFlowInput}
            onLookup={lookupFlow}
            onRetry={() => {
              void progressGatesQuery.refetch();
              void progressAcceptancesQuery.refetch();
            }}
          />
        </>
      )}

      <Dialog
        open={!!selectedId}
        onOpenChange={(open) => {
          if (!open) setSelectedId(null);
        }}
      >
        <DialogContent className="max-h-[85%] max-w-3xl overflow-y-auto">
          {selectedRecord ? (
            <AcceptanceDetailBody
              record={selectedRecord}
              history={selectedHistory}
              loading={detailQuery.isFetching && !detailQuery.data}
              detailError={detailQuery.error}
              onRetryDetail={() => void detailQuery.refetch()}
              actorId={resolvedUserId}
              actorKind={actorKind}
              onDecide={(result) =>
                setDecideTarget({ record: selectedRecord, result })
              }
              onShowFlow={() => {
                showFlowForSubject(selectedRecord.subject.id);
                setSelectedId(null);
              }}
              onClose={() => setSelectedId(null)}
            />
          ) : detailQuery.isLoading ? (
            <p className="text-caption text-muted-foreground" role="status">
              {t(($) => $.acceptances.detail.loading)}
            </p>
          ) : detailQuery.error ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.acceptances.detail.loadError)}</AlertTitle>
              <AlertDescription>
                <span>{errorText(detailQuery.error)}</span>
              </AlertDescription>
            </Alert>
          ) : null}
        </DialogContent>
      </Dialog>

      {decideTarget ? (
        <DecideDialog
          key={`${decideTarget.record.id}:${decideTarget.result}:${decideTarget.record.rev}`}
          record={decideTarget.record}
          action={decideTarget.result}
          pending={decideMutation.isPending}
          onClose={() => setDecideTarget(null)}
          onSubmit={(input) => handleDecide(decideTarget.record, input)}
        />
      ) : null}

      <CreateAcceptanceDialog
        key={createOpen ? "open" : "closed"}
        open={createOpen}
        actorKind={actorKind}
        scope={pickerScope}
        workspaceId={workspaceId}
        roleSuggestions={roleSuggestions}
        pending={createMutation.isPending}
        onClose={() => setCreateOpen(false)}
        onSubmit={handleCreate}
      />
    </div>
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
    <div className="flex flex-col gap-1">
      <span className="text-caption text-muted-foreground">{label}</span>
      <span className="text-label break-words">{children}</span>
    </div>
  );
}

function ProofLine({ proof }: { proof: AcceptanceProof }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Badge variant="neutral">{proof.type}</Badge>
      <span className="font-mono text-caption break-all">{proof.ref}</span>
      {proof.note ? (
        <span className="text-caption text-muted-foreground">{proof.note}</span>
      ) : null}
    </div>
  );
}

function AcceptanceDetailBody({
  record,
  history,
  loading,
  detailError,
  onRetryDetail,
  actorId,
  actorKind,
  onDecide,
  onShowFlow,
  onClose,
}: {
  record: AcceptanceRecord;
  history: AcceptanceRecord[];
  loading: boolean;
  detailError: unknown;
  onRetryDetail: () => void;
  actorId: string | null | undefined;
  actorKind: "user" | "agent";
  onDecide: (result: AcceptanceDecisionResult) => void;
  onShowFlow: () => void;
  onClose: () => void;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useAcceptanceErrorText();
  const eligibility = acceptanceDecideEligibility(record, {
    id: actorId ?? "",
    kind: actorKind,
  });
  const isUserFinal = record.kind === "user_final";
  const isFinal = record.kind === "final_acceptance";
  const usesFallbackChain = recordUsesFallbackChain(record);
  const yesNo = (value: boolean) =>
    value ? t(($) => $.acceptances.detail.yes) : t(($) => $.acceptances.detail.no);
  const sourceLabel = (value: string) =>
    labelFrom(text, `acceptances.sources.${value}`, value || "—");

  return (
    <>
      <DialogHeader>
        <DialogTitle>{record.name || record.key}</DialogTitle>
        <DialogDescription>
          {labelFrom(
            text,
            `acceptances.kinds.${record.kind}`,
            record.kind,
          )}{" "}
          · {record.key}
        </DialogDescription>
      </DialogHeader>

      {loading ? (
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.acceptances.detail.loading)}
        </p>
      ) : null}
      {detailError ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertDescription>
            <span>{errorText(detailError)}</span>
            <Button size="sm" variant="outline" className="ml-2" onClick={onRetryDetail}>
              {t(($) => $.acceptances.retry)}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      {isUserFinal ? (
        <Alert>
          <AlertTitle>{t(($) => $.acceptances.alerts.userFinalTitle)}</AlertTitle>
          <AlertDescription>{t(($) => $.acceptances.alerts.userFinalDesc)}</AlertDescription>
        </Alert>
      ) : null}

      {isFinal && usesFallbackChain ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.acceptances.detail.fallbackNote)}
        </p>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={acceptanceResultBadgeVariant(record.status)}>
          {text(`acceptances.results.${record.status}`)}
        </Badge>
        <Badge variant={acceptanceKindBadgeVariant(record.kind)}>
          {text(`acceptances.kinds.${record.kind}`)}
        </Badge>
        {isUserFinal ? (
          <Badge variant="category">{t(($) => $.acceptances.badges.userFinalSeparate)}</Badge>
        ) : null}
        <span className="font-mono text-caption text-muted-foreground">{record.id}</span>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <DetailField label={t(($) => $.acceptances.detail.subject)}>
          {labelFrom(text, `acceptances.subjectKinds.${record.subject.kind}`, record.subject.kind)}{" "}
          · <span className="font-mono">{record.subject.id}</span>
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.key)}>
          {record.key || "—"}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.round)}>
          {record.round}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.decisionSource)}>
          {labelFrom(
            text,
            `acceptances.decisionSources.${record.decision_source}`,
            record.decision_source,
          )}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.template)}>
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
        <DetailField label={t(($) => $.acceptances.detail.evidenceRequired)}>
          {yesNo(record.evidence_required)}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.source)}>
          {sourceLabel(record.source)}
        </DetailField>
        {usesFallbackChain ? (
          <DetailField label={t(($) => $.acceptances.detail.fallbackSource)}>
            {sourceLabel(record.fallback_source)}
            <Badge variant="info" className="ml-1">
              {t(($) => $.acceptances.badges.fallback)}
            </Badge>
          </DetailField>
        ) : null}
        <DetailField label={t(($) => $.acceptances.detail.actualAcceptor)}>
          {record.actual_acceptor ? (
            <span className="font-mono" title={record.actual_acceptor}>
              {shortAcceptanceId(record.actual_acceptor)}
            </span>
          ) : (
            t(($) => $.acceptances.detail.notRecorded)
          )}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.decidedAt)}>
          {formatTimestamp(record.decided_at)}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.returnTo)}>
          {record.return_to || "resubmit"}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.returnedTo)}>
          {record.returned_to || "—"}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.previousRound)}>
          {record.previous_acceptance_id ? (
            <span className="font-mono">{record.previous_acceptance_id}</span>
          ) : (
            "—"
          )}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.baseline)}>
          {record.baseline_id ? (
            <>
              <span className="font-mono">{record.baseline_id}</span>
              {record.baseline_no > 0 ? ` · #${record.baseline_no}` : ""}
            </>
          ) : (
            "—"
          )}
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.createdBy)}>
          <span className="font-mono" title={record.created_by}>
            {shortAcceptanceId(record.created_by)}
          </span>{" "}
          <Badge variant="neutral">
            {text(`checks.actorKinds.${record.created_by_kind}`)}
          </Badge>
        </DetailField>
        <DetailField label={t(($) => $.acceptances.detail.createdAt)}>
          {formatTimestamp(record.created_at)}
        </DetailField>
      </div>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">
          {t(($) => $.acceptances.detail.criteria)}
        </h3>
        <p className="text-caption whitespace-pre-wrap">
          {record.criteria || t(($) => $.acceptances.detail.notRecorded)}
        </p>
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">
          {t(($) => $.acceptances.detail.assignees)}
        </h3>
        {record.assignees.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.detail.noAssignees)}
          </p>
        ) : (
          <div className="flex flex-wrap gap-1">
            {record.assignees.map((assignee) => (
              <Badge key={assignee} variant="neutral" className="font-mono" title={assignee}>
                {userLabel(assignee)}
              </Badge>
            ))}
          </div>
        )}
        {record.roles.length > 0 ? (
          <div className="flex flex-wrap items-center gap-1">
            <span className="text-caption text-muted-foreground">
              {t(($) => $.acceptances.detail.roles)}:
            </span>
            {record.roles.map((role) => (
              <Badge key={role} variant="outline">
                {role}
              </Badge>
            ))}
          </div>
        ) : null}
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">{t(($) => $.acceptances.detail.proof)}</h3>
        {record.proof && record.proof.ref.trim() ? (
          <ProofLine proof={record.proof} />
        ) : (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.detail.noProof)}
          </p>
        )}
      </section>

      {record.reason ? (
        <section className="flex flex-col gap-2">
          <h3 className="text-label font-medium">
            {t(($) => $.acceptances.detail.reason)}
          </h3>
          <p className="text-caption whitespace-pre-wrap">{record.reason}</p>
        </section>
      ) : null}

      <section className="flex flex-col gap-2">
        <h3 className="text-label font-medium">
          {t(($) => $.acceptances.detail.history)}
        </h3>
        {history.length <= 1 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.detail.noHistory)}
          </p>
        ) : (
          <ul className="flex flex-col gap-2">
            {history.map((item) => (
              <li
                key={item.id}
                className="flex flex-col gap-1 rounded-input border border-border p-2"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="neutral">R{item.round}</Badge>
                  <Badge variant={acceptanceResultBadgeVariant(item.status)}>
                    {text(`acceptances.results.${item.status}`)}
                  </Badge>
                  {item.id === record.id ? (
                    <Badge variant="outline">
                      {t(($) => $.acceptances.detail.currentRound)}
                    </Badge>
                  ) : null}
                  {item.decided_by ? (
                    <span className="font-mono text-caption">{shortAcceptanceId(item.decided_by)}</span>
                  ) : null}
                  {item.decided_at ? (
                    <span className="text-caption text-muted-foreground">
                      {formatTimestamp(item.decided_at)}
                    </span>
                  ) : null}
                </div>
                {item.reason ? <p className="text-caption">{item.reason}</p> : null}
                {item.proof && item.proof.ref.trim() ? (
                  <ProofLine proof={item.proof} />
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </section>

      <DialogFooter>
        <Button variant="outline" onClick={onShowFlow}>
          {t(($) => $.acceptances.detail.showFlow)}
        </Button>
        <Button variant="outline" onClick={onClose}>
          {t(($) => $.acceptances.detail.close)}
        </Button>
        {eligibility.allowed ? (
          <>
            <Button variant="outline" onClick={() => onDecide("returned")}>
              {t(($) => $.acceptances.actions.decideReturn)}
            </Button>
            <Button variant="destructive" onClick={() => onDecide("rejected")}>
              {t(($) => $.acceptances.actions.decideReject)}
            </Button>
            <Button onClick={() => onDecide("passed")}>
              {t(($) => $.acceptances.actions.decidePass)}
            </Button>
          </>
        ) : null}
      </DialogFooter>
    </>
  );
}

function DecideDialog({
  record,
  action,
  pending,
  onClose,
  onSubmit,
}: {
  record: AcceptanceRecord;
  action: AcceptanceDecisionResult;
  pending: boolean;
  onClose: () => void;
  onSubmit: (input: CollabAcceptanceDecideInput) => Promise<void>;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useAcceptanceErrorText();
  const [opinion, setOpinion] = React.useState("");
  const [proofType, setProofType] = React.useState<AcceptanceProofType>("link");
  const [proofRef, setProofRef] = React.useState("");
  const [proofNote, setProofNote] = React.useState("");
  const [validation, setValidation] = React.useState<string | null>(null);
  const [error, setError] = React.useState<unknown>(null);
  const reasonRequired = acceptanceRequiresReason(action);
  const proofRequired =
    record.evidence_required && !(record.proof && record.proof.ref.trim());
  const proofTypeItems = ACCEPTANCE_PROOF_TYPES.map((type) => ({
    value: type,
    label: labelFrom(text, `checks.proofTypes.${type}`, type),
  }));
  const title =
    action === "passed"
      ? t(($) => $.acceptances.actions.decidePassTitle)
      : action === "returned"
        ? t(($) => $.acceptances.actions.decideReturnTitle)
        : t(($) => $.acceptances.actions.decideRejectTitle);

  async function submit() {
    setValidation(null);
    setError(null);
    if (reasonRequired && !opinion.trim()) {
      setValidation(t(($) => $.acceptances.actions.opinionRequiredError));
      return;
    }
    if (proofRequired && !proofRef.trim()) {
      setValidation(t(($) => $.acceptances.actions.evidenceRequiredError));
      return;
    }
    const input: CollabAcceptanceDecideInput = {
      result: action,
      reason: opinion.trim() || undefined,
    };
    if (proofRef.trim()) {
      input.proof = acceptanceProofOf(proofType, proofRef, proofNote);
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
            {t(($) => $.acceptances.actions.decideDesc, {
              name: record.name || record.key,
            })}
          </DialogDescription>
        </DialogHeader>
        {record.kind === "user_final" ? (
          <Alert>
            <AlertTitle>{t(($) => $.acceptances.alerts.userFinalTitle)}</AlertTitle>
            <AlertDescription>
              {t(($) => $.acceptances.actions.userConfirmHint)}
            </AlertDescription>
          </Alert>
        ) : null}
        {action === "returned" || action === "rejected" ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.actions.returnHint, {
              target: record.return_to || "resubmit",
            })}
          </p>
        ) : null}
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-decide-opinion">
              {reasonRequired
                ? t(($) => $.acceptances.actions.opinion)
                : t(($) => $.acceptances.actions.opinionOptional)}
            </Label>
            <Textarea
              id="acceptance-decide-opinion"
              value={opinion}
              onChange={(event) => setOpinion(event.target.value)}
              rows={3}
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="acceptance-decide-proof-type">
                {t(($) => $.acceptances.actions.proofType)}
              </Label>
              <Select
                items={proofTypeItems}
                value={proofType}
                onValueChange={(value) =>
                  setProofType(String(value ?? "link") as AcceptanceProofType)
                }
              >
                <SelectTrigger
                  id="acceptance-decide-proof-type"
                  aria-label={t(($) => $.acceptances.actions.proofType)}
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
              <Label htmlFor="acceptance-decide-proof-ref">
                {t(($) => $.acceptances.actions.proofRef)}
              </Label>
              <Input
                id="acceptance-decide-proof-ref"
                value={proofRef}
                onChange={(event) => setProofRef(event.target.value)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-decide-proof-note">
              {t(($) => $.acceptances.actions.proofNote)}
            </Label>
            <Input
              id="acceptance-decide-proof-note"
              value={proofNote}
              onChange={(event) => setProofNote(event.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.acceptances.actions.proofHint)}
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
            {t(($) => $.acceptances.actions.cancel)}
          </Button>
          <Button
            variant={action === "rejected" ? "destructive" : "default"}
            disabled={pending}
            onClick={() => void submit()}
          >
            {pending
              ? t(($) => $.acceptances.actions.submitting)
              : t(($) => $.acceptances.actions.submitDecision)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

interface CreateAcceptanceDraft {
  subjectId: string;
  key?: string;
  kind: AcceptanceKind;
  name?: string;
  criteria?: string;
  roles?: string[];
  assignees?: string[];
  proof?: AcceptanceProof | null;
}

function CreateAcceptanceDialog({
  open,
  actorKind,
  scope,
  workspaceId,
  roleSuggestions,
  pending,
  onClose,
  onSubmit,
}: {
  open: boolean;
  actorKind: "user" | "agent";
  scope: PickerScope | null;
  workspaceId?: string | null;
  roleSuggestions: string[];
  pending: boolean;
  onClose: () => void;
  onSubmit: (input: CreateAcceptanceDraft) => Promise<void>;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useAcceptanceErrorText();
  const [subjectId, setSubjectId] = React.useState("");
  const [key, setKey] = React.useState("");
  const [kind, setKind] = React.useState<AcceptanceKind>("stage_acceptance");
  const [name, setName] = React.useState("");
  const [criteria, setCriteria] = React.useState("");
  const [roles, setRoles] = React.useState<string[]>([]);
  const [assignees, setAssignees] = React.useState<string[]>([]);
  const [proofType, setProofType] = React.useState<AcceptanceProofType>("link");
  const [proofRef, setProofRef] = React.useState("");
  const [proofNote, setProofNote] = React.useState("");
  const [validation, setValidation] = React.useState<string | null>(null);
  const [error, setError] = React.useState<unknown>(null);

  const kindItems = ACCEPTANCE_KINDS.map((value) => ({
    value,
    label: text(`acceptances.kinds.${value}`),
  }));
  const proofTypeItems = ACCEPTANCE_PROOF_TYPES.map((type) => ({
    value: type,
    label: labelFrom(text, `checks.proofTypes.${type}`, type),
  }));

  async function submit() {
    setValidation(null);
    setError(null);
    const trimmedSubject = subjectId.trim();
    if (!trimmedSubject) {
      setValidation(t(($) => $.acceptances.actions.subjectIdRequired));
      return;
    }
    if (!COLLAB_UUID_PATTERN.test(trimmedSubject)) {
      setValidation(t(($) => $.acceptances.actions.subjectIdInvalid));
      return;
    }
    const roleList = roles.map((item) => item.trim()).filter(Boolean);
    const assigneeList = assignees.map((item) => item.trim()).filter(Boolean);
    if (kind === "stage_acceptance" && roleList.length === 0 && assigneeList.length === 0) {
      setValidation(t(($) => $.acceptances.actions.kindHints.stage_acceptance));
      return;
    }
    const draft: CreateAcceptanceDraft = {
      subjectId: trimmedSubject,
      key: key.trim() || undefined,
      kind,
      name: name.trim() || undefined,
      criteria: criteria.trim() || undefined,
      roles: roleList.length > 0 ? roleList : undefined,
      assignees: assigneeList.length > 0 ? assigneeList : undefined,
    };
    if (proofRef.trim()) {
      draft.proof = acceptanceProofOf(proofType, proofRef, proofNote);
    }
    try {
      await onSubmit(draft);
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
      <DialogContent className="max-h-[85%] max-w-2xl overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t(($) => $.acceptances.actions.createTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.acceptances.actions.createDesc)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-3">
          {actorKind === "agent" ? (
            <Alert>
              <AlertTitle>{t(($) => $.acceptances.alerts.agentCreateTitle)}</AlertTitle>
              <AlertDescription>
                {t(($) => $.acceptances.alerts.agentCreateDesc)}
              </AlertDescription>
            </Alert>
          ) : null}
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-create-subject">
              {t(($) => $.acceptances.actions.subjectId)}
            </Label>
            <EntityPicker
              id="acceptance-create-subject"
              kind="requirement"
              scope={scope}
              workspaceId={workspaceId}
              value={singleValue("requirement", subjectId)}
              onChange={(next) => setSubjectId(pickedId(next))}
              placeholder={t(($) => $.acceptances.actions.subjectIdPlaceholder)}
              aria-label={t(($) => $.acceptances.actions.subjectId)}
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="acceptance-create-kind">
                {t(($) => $.acceptances.actions.kind)}
              </Label>
              <Select
                items={kindItems}
                value={kind}
                onValueChange={(value) =>
                  setKind(String(value ?? "stage_acceptance") as AcceptanceKind)
                }
              >
                <SelectTrigger
                  id="acceptance-create-kind"
                  aria-label={t(($) => $.acceptances.actions.kind)}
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
              <Label htmlFor="acceptance-create-key">
                {t(($) => $.acceptances.actions.key)}
              </Label>
              <Input
                id="acceptance-create-key"
                value={key}
                placeholder={t(($) => $.acceptances.actions.keyPlaceholder)}
                onChange={(event) => setKey(event.target.value)}
              />
            </div>
          </div>
          <p className="text-caption text-muted-foreground">
            {text(`acceptances.actions.kindHints.${kind}`)}
          </p>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="acceptance-create-name">
                {t(($) => $.acceptances.actions.name)}
              </Label>
              <Input
                id="acceptance-create-name"
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="acceptance-create-roles">
                {t(($) => $.acceptances.actions.roles)}
              </Label>
              <OpenCombobox
                id="acceptance-create-roles"
                multiple
                value={roles}
                onChange={(next) =>
                  setRoles(Array.isArray(next) ? next : next ? [next] : [])
                }
                options={[...new Set([...roleSuggestions, ...roles])]}
                aria-label={t(($) => $.acceptances.actions.roles)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-create-assignees">
              {t(($) => $.acceptances.actions.assignees)}
            </Label>
            <EntityPicker
              id="acceptance-create-assignees"
              kind="user"
              multiple
              scope={scope}
              workspaceId={workspaceId}
              value={multiValue("user", assignees)}
              onChange={(next) => setAssignees(pickedIds(next))}
              aria-label={t(($) => $.acceptances.actions.assignees)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.acceptances.actions.assigneesHint)}
            </p>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-create-criteria">
              {t(($) => $.acceptances.actions.criteria)}
            </Label>
            <Textarea
              id="acceptance-create-criteria"
              value={criteria}
              onChange={(event) => setCriteria(event.target.value)}
              rows={2}
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1">
              <Label htmlFor="acceptance-create-proof-type">
                {t(($) => $.acceptances.actions.proofType)}
              </Label>
              <Select
                items={proofTypeItems}
                value={proofType}
                onValueChange={(value) =>
                  setProofType(String(value ?? "link") as AcceptanceProofType)
                }
              >
                <SelectTrigger
                  id="acceptance-create-proof-type"
                  aria-label={t(($) => $.acceptances.actions.proofType)}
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
              <Label htmlFor="acceptance-create-proof-ref">
                {t(($) => $.acceptances.actions.proofRef)}
              </Label>
              <Input
                id="acceptance-create-proof-ref"
                value={proofRef}
                onChange={(event) => setProofRef(event.target.value)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="acceptance-create-proof-note">
              {t(($) => $.acceptances.actions.proofNote)}
            </Label>
            <Input
              id="acceptance-create-proof-note"
              value={proofNote}
              onChange={(event) => setProofNote(event.target.value)}
            />
          </div>
          {validation || error ? (
            <Alert variant="destructive">
              <AlertDescription>{validation ?? errorText(error)}</AlertDescription>
            </Alert>
          ) : null}
        </div>
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={onClose}>
            {t(($) => $.acceptances.actions.cancel)}
          </Button>
          <Button disabled={pending} onClick={() => void submit()}>
            {pending
              ? t(($) => $.acceptances.actions.submitting)
              : t(($) => $.acceptances.actions.submitCreate)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function flowStepKindLabel(text: LooseText, step: FlowProgressStep): string {
  return labelFrom(text, `acceptances.flow.stepKinds.${step.kind}`, step.kind);
}

function flowStateBadgeVariant(step: FlowProgressStep): NonNullable<BadgeVariant> {
  if (step.state === "not_started") return "neutral";
  if (step.state === "blocked") return "destructive";
  if (step.kind === "user_final") {
    return step.state === "passed" ? "success" : "category";
  }
  return acceptanceResultBadgeVariant(step.state as AcceptanceResult);
}

function FlowProgressCard({
  pickerScope,
  workspaceId,
  input,
  validation,
  loading,
  error,
  progress,
  errorText,
  onInputChange,
  onLookup,
  onRetry,
}: {
  pickerScope: PickerScope | null;
  workspaceId?: string | null;
  input: string;
  validation: string | null;
  loading: boolean;
  error: unknown;
  progress: FlowProgress | null;
  errorText: (error: unknown) => string;
  onInputChange: (value: string) => void;
  onLookup: () => void;
  onRetry: () => void;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const sourceLabel = (value: string | undefined) =>
    value ? labelFrom(text, `acceptances.sources.${value}`, value) : "—";

  const internalSteps = progress
    ? progress.steps.filter((step) => step.kind !== "user_final")
    : [];
  const internalDone = internalSteps.filter(
    (step) => step.state === "passed" || step.state === "exempt",
  ).length;

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t(($) => $.acceptances.flow.title)}</CardTitle>
        <CardDescription>{t(($) => $.acceptances.flow.description)}</CardDescription>
        <div className="flex flex-wrap items-end gap-2 pt-2">
          <div className="flex flex-1 flex-col gap-1">
            <Label htmlFor="acceptance-flow-subject">
              {t(($) => $.acceptances.flow.subjectLabel)}
            </Label>
            <EntityPicker
              id="acceptance-flow-subject"
              kind="requirement"
              scope={pickerScope}
              workspaceId={workspaceId}
              value={singleValue("requirement", input)}
              onChange={(next) => onInputChange(pickedId(next))}
              placeholder={t(($) => $.acceptances.actions.subjectIdPlaceholder)}
              aria-label={t(($) => $.acceptances.flow.subjectLabel)}
            />
          </div>
          <Button onClick={onLookup}>{t(($) => $.acceptances.flow.lookup)}</Button>
        </div>
        {validation ? (
          <p className="text-caption text-destructive" role="alert">
            {validation}
          </p>
        ) : null}
      </CardHeader>
      <CardContent>
        {!progress && !loading ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptances.flow.empty)}
          </p>
        ) : null}
        {loading ? (
          <p className="text-caption text-muted-foreground" role="status">
            {t(($) => $.acceptances.flow.loading)}
          </p>
        ) : null}
        {error ? (
          <Alert variant="destructive">
            <AlertCircle />
            <AlertTitle>{t(($) => $.acceptances.flow.loadError)}</AlertTitle>
            <AlertDescription>
              <span>{errorText(error)}</span>
              <Button size="sm" variant="outline" className="ml-2" onClick={onRetry}>
                {t(($) => $.acceptances.retry)}
              </Button>
            </AlertDescription>
          </Alert>
        ) : null}
        {progress && !loading && !error ? (
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="outline">
                {t(($) => $.acceptances.flow.summary, {
                  done: internalDone,
                  total: internalSteps.length,
                })}
              </Badge>
              {progress.usesDefaultFlow ? (
                <Badge variant="neutral">{t(($) => $.acceptances.flow.defaultFlow)}</Badge>
              ) : null}
              {progress.internalStagesComplete ? (
                <Badge variant="success">
                  {t(($) => $.acceptances.flow.internalComplete)}
                </Badge>
              ) : null}
            </div>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.acceptances.flow.unitTestsNote)}
            </p>
            <ol className="flex flex-col gap-2">
              {progress.steps.map((step) => {
                const current = progress.currentStepId === step.id;
                return (
                  <li
                    key={step.id}
                    className="flex flex-col gap-1 rounded-input border border-border p-3"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-caption text-muted-foreground">
                        {step.key}
                      </span>
                      <span className="font-medium">{step.name}</span>
                      <Badge variant={flowStateBadgeVariant(step)}>
                        {text(`acceptances.flow.states.${step.state}`)}
                      </Badge>
                      {current ? (
                        <Badge variant="info">
                          {t(($) => $.acceptances.flow.currentStep)}
                        </Badge>
                      ) : null}
                      {step.kind === "user_final" ? (
                        <Badge variant="category">
                          {t(($) => $.acceptances.badges.userFinalSeparate)}
                        </Badge>
                      ) : null}
                      {step.round > 0 ? (
                        <span className="text-caption text-muted-foreground">
                          {t(($) => $.acceptances.flow.round, { round: step.round })}
                        </span>
                      ) : null}
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-caption text-muted-foreground">
                        {flowStepKindLabel(text, step)}
                      </span>
                      {step.roles.length > 0 ? (
                        <span className="text-caption text-muted-foreground">
                          · {step.roles.join(", ")}
                        </span>
                      ) : null}
                    </div>
                    {step.kind === "final_acceptance" ||
                    step.kind === "user_final" ||
                    step.isFallback ? (
                      <div className="flex flex-wrap items-center gap-2">
                        {step.source ? (
                          <span className="text-caption text-muted-foreground">
                            {t(($) => $.acceptances.flow.source, {
                              source: sourceLabel(step.source),
                            })}
                          </span>
                        ) : null}
                        {step.kind === "final_acceptance" &&
                        step.isFallback &&
                        step.fallbackSource ? (
                          <span className="text-caption text-muted-foreground">
                            {t(($) => $.acceptances.flow.fallback, {
                              source: sourceLabel(step.fallbackSource),
                            })}
                          </span>
                        ) : null}
                        {step.actualAcceptor ? (
                          <span className="font-mono text-caption">
                            {t(($) => $.acceptances.flow.actualAcceptor, {
                              acceptor: userLabel(step.actualAcceptor),
                            })}
                          </span>
                        ) : null}
                      </div>
                    ) : null}
                    {step.kind === "user_final" ? (
                      <p className="text-caption text-muted-foreground">
                        {step.state === "passed"
                          ? t(($) => $.acceptances.flow.userFinalConfirmed)
                          : t(($) => $.acceptances.flow.userFinalUnconfirmed)}
                      </p>
                    ) : null}
                    {step.kind === "final_acceptance" ? (
                      <p className="text-caption text-muted-foreground">
                        {t(($) => $.acceptances.flow.finalIndependent)}
                      </p>
                    ) : null}
                  </li>
                );
              })}
            </ol>
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}

export function TenantCollabAcceptancesPage({ tenantId }: { tenantId: string }) {
  const queryClient = useQueryClient();
  return (
    <TenantConsoleShell tenantId={tenantId} section="collabAcceptances">
      {({ isAdmin }) => (
        <CollabAcceptancesPage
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

export function WorkspaceCollabAcceptancesPage() {
  const navigation = useOptionalNavigation();
  const initialSelectedId =
    navigation?.searchParams.get("acceptance_id")?.trim() || null;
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
          {t(($) => $.acceptances.title)}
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
      <CollabAcceptancesPage
        key={selectedProject?.id ?? WORKSPACE_ONLY_PROJECT}
        tenantId={tenantId}
        workspaceId={workspace.id}
        projectId={selectedProject?.id ?? null}
        userId={member.userId}
        projectOptions={projectOptions}
        selectedProjectId={selectedProject?.id ?? null}
        projectListLoading={projectsQuery.isLoading}
        onProjectChange={(nextProjectId) => setProjectId(nextProjectId)}
        initialSelectedId={initialSelectedId}
        onPermissionRefresh={() => {
          void queryClient.invalidateQueries({
            queryKey: workspaceKeys.members(workspace.id),
          });
        }}
      />
    </div>
  );
}
