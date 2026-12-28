"use client";

import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, ArrowLeftRight, Lock, Plus } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  configNeedsRequirementRoles,
  handoverConfigQueryOptions,
  handoverKeys,
  handoverRequirementRolesQueryOptions,
  mergeRoleUsersIntoConfig,
  type HandoverScope,
  type SubjectRef,
} from "@multica/core/collab/t10";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { useHandoverActorId, useHandoverScope, useSubjectHandoverLock } from "./hooks";
import { useHandoverErrorText } from "./errors";
import { formatHandoverTime } from "./format";
import { HandoverStatusBadge } from "./components/status-badge";
import { CreateHandoverDialog } from "./components/create-handover-dialog";

export interface SubjectHandoverPanelProps {
  subject: SubjectRef;
  /** When set, handovers and the receiver config are read in project scope. */
  projectId?: string | null;
  /** Workflow template type/slug when it differs from `subject.kind`. */
  subjectType?: string | null;
  /** Current workflow state, shown in the template requirement notice. */
  currentState?: string;
  /**
   * Whether the current actor may initiate handovers, when the host knows the
   * actor's handover permissions. The server remains authoritative (guest
   * actors receive 403 DENIED).
   */
  canInitiate?: boolean;
  /**
   * Whether the current actor may change workflow state or edit workflow data,
   * when the host knows. Read-only actors get disabled entries with a visible
   * reason; the server remains authoritative.
   */
  canWrite?: boolean;
  /** True when the host already renders the archived/read-only explanation. */
  archived?: boolean;
  /**
   * True when the host already knows a handover lock is active for the subject,
   * so initiation is blocked by the lock rather than by missing permission.
   */
  handoverLocked?: boolean;
  onChangeState?: () => void;
  onEditBaseline?: () => void;
  onDeleteReceivers?: () => void;
  /** Called after the dialog creates a handover, so the host can refresh. */
  onHandoverCreated?: () => void;
}

function fallbackScope(): HandoverScope {
  return { tenantId: null, workspaceId: "__none__", kind: "workspace" };
}

export function SubjectHandoverPanel({
  subject,
  projectId,
  subjectType,
  currentState,
  canInitiate = true,
  canWrite = true,
  archived = false,
  handoverLocked = false,
  onChangeState,
  onEditBaseline,
  onDeleteReceivers,
  onHandoverCreated,
}: SubjectHandoverPanelProps) {
  const { t } = useT("handovers");
  const p = useWorkspacePaths();
  const queryClient = useQueryClient();
  const scope = useHandoverScope(projectId);
  const actorId = useHandoverActorId();
  const errorText = useHandoverErrorText();
  const [createOpen, setCreateOpen] = useState(false);
  const resolvedScope = scope ?? fallbackScope();

  const configQuery = useQuery({
    ...handoverConfigQueryOptions(resolvedScope, subject.kind, {
      templateType: subjectType,
      currentState,
    }),
    enabled: Boolean(scope),
  });
  const lock = useSubjectHandoverLock(scope, subject);

  const config = configQuery.data;
  const needsRequirementRoles = Boolean(
    config &&
      configNeedsRequirementRoles(config) &&
      subject.kind === "requirement",
  );
  const requirementRolesQuery = useQuery({
    ...handoverRequirementRolesQueryOptions(
      resolvedScope,
      subject.id,
      Boolean(scope) && needsRequirementRoles,
    ),
  });
  const effectiveConfig = useMemo(() => {
    if (!config) return undefined;
    if (!needsRequirementRoles) return config;
    return mergeRoleUsersIntoConfig(config, requirementRolesQuery.data ?? []);
  }, [config, needsRequirementRoles, requirementRolesQuery.data]);
  const refreshAll = () => {
    if (scope) {
      void queryClient.invalidateQueries({ queryKey: handoverKeys.all(scope) });
    }
    lock.refetch();
  };

  const locked = Boolean(handoverLocked) || lock.isLocked || lock.isLoading;
  const entriesAvailable = Boolean(
    onChangeState || onEditBaseline || onDeleteReceivers,
  );
  const entryDisabled = locked || !canWrite;
  const entryDescribedBy = (lockHintId: string) =>
    locked
      ? lockHintId
      : !canWrite && !archived
        ? "handover-workflow-no-permission-hint"
        : undefined;
  const rolesLoading = needsRequirementRoles && requirementRolesQuery.isLoading;
  const rolesError = needsRequirementRoles && requirementRolesQuery.isError;
  const hasUsableConfiguredEdge = Boolean(
    config &&
      config.configured &&
      config.requires_handover &&
      config.to_states.length > 0,
  );
  const startDisabled =
    !scope ||
    !effectiveConfig ||
    !actorId ||
    !canInitiate ||
    locked ||
    rolesLoading ||
    rolesError ||
    (Boolean(config?.configured) && !hasUsableConfiguredEdge);
  const targetStates = config?.to_states.length
    ? config.to_states.join(", ")
    : currentState ?? "—";

  return (
    <Card data-slot="subject-handover-panel" data-locked={lock.isLocked ? "true" : "false"}>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <CardTitle role="heading" aria-level={2} className="flex items-center gap-2 text-title-sm">
            <ArrowLeftRight className="size-4 text-muted-foreground" />
            {t(($) => $.title)}
          </CardTitle>
          <Button
            type="button"
            size="sm"
            onClick={() => setCreateOpen(true)}
            disabled={startDisabled}
            data-slot="start-handover-button"
          >
            <Plus />
            {t(($) => $.subject.initiate)}
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {configQuery.isLoading ? (
          <Skeleton className="h-10 w-full" />
        ) : configQuery.isError ? (
          <Alert variant="destructive" data-slot="handover-config-error">
            <AlertCircle />
            <AlertDescription>{errorText(configQuery.error)}</AlertDescription>
            <div className="col-start-2 mt-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void configQuery.refetch()}
              >
                {t(($) => $.subject.retry)}
              </Button>
            </div>
          </Alert>
        ) : config?.requires_handover ? (
          <Alert data-slot="handover-required-notice">
            <AlertCircle />
            <AlertTitle>{t(($) => $.subject.handover_required_title)}</AlertTitle>
            <AlertDescription>
              {t(($) => $.subject.handover_required_description, {
                states: targetStates,
              })}
            </AlertDescription>
          </Alert>
        ) : config?.configured ? (
          <p
            className="text-label text-muted-foreground"
            data-slot="handover-no-edge-hint"
          >
            {t(($) => $.subject.no_available_edge)}
          </p>
        ) : null}
        {!canInitiate && !locked && !archived ? (
          <p
            className="text-label text-muted-foreground"
            data-slot="handover-no-permission-hint"
          >
            {t(($) => $.subject.no_permission)}
          </p>
        ) : null}
        {rolesError ? (
          <Alert variant="destructive" data-slot="handover-roles-error">
            <AlertCircle />
            <AlertDescription>{t(($) => $.subject.roles_error)}</AlertDescription>
            <div className="col-start-2 mt-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void requirementRolesQuery.refetch()}
              >
                {t(($) => $.subject.retry)}
              </Button>
            </div>
          </Alert>
        ) : null}

        {lock.isError ? (
          <Alert variant="destructive" data-slot="handover-subject-error">
            <AlertCircle />
            <AlertDescription>{t(($) => $.subject.error)}</AlertDescription>
            <div className="col-start-2 mt-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={lock.refetch}
              >
                {t(($) => $.subject.retry)}
              </Button>
            </div>
          </Alert>
        ) : null}

        {lock.inFlight ? (
          <Alert data-slot="handover-in-flight-notice" data-handover-id={lock.inFlight.id}>
            <Lock />
            <AlertTitle>{t(($) => $.subject.in_flight_title)}</AlertTitle>
            <AlertDescription>
              <div className="space-y-1">
                <p>{t(($) => $.subject.in_flight_description)}</p>
                <AppLink
                  href={p.handoverDetail(lock.inFlight.id)}
                  className="text-label font-medium text-foreground underline underline-offset-2"
                >
                  {t(($) => $.subject.open_detail)}
                </AppLink>
              </div>
            </AlertDescription>
          </Alert>
        ) : null}

        {entriesAvailable ? (
          <section className="space-y-2" aria-label={t(($) => $.subject.entries_title)}>
            <h3 className="text-caption font-medium text-muted-foreground">
              {t(($) => $.subject.entries_title)}
            </h3>
            {!canWrite && !locked && !archived ? (
              <p
                id="handover-workflow-no-permission-hint"
                className="text-label text-muted-foreground"
                data-slot="handover-workflow-no-permission-hint"
              >
                {t(($) => $.subject.no_write_permission)}
              </p>
            ) : null}
            <div className="space-y-2">
              {onChangeState ? (
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={entryDisabled}
                    onClick={onChangeState}
                    data-slot="handover-lock-entry"
                    data-entry="change_state"
                    data-locked={locked ? "true" : "false"}
                    aria-describedby={entryDescribedBy("handover-lock-state-hint")}
                  >
                    {t(($) => $.subject.change_state)}
                  </Button>
                  {locked ? (
                    <span
                      id="handover-lock-state-hint"
                      className="text-label text-muted-foreground"
                      data-slot="handover-lock-hint"
                    >
                      <Lock aria-hidden="true" className="mr-1 inline size-3" />
                      {t(($) => $.subject.lock_state)}
                    </span>
                  ) : null}
                </div>
              ) : null}
              {onEditBaseline ? (
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={entryDisabled}
                    onClick={onEditBaseline}
                    data-slot="handover-lock-entry"
                    data-entry="baseline"
                    data-locked={locked ? "true" : "false"}
                    aria-describedby={entryDescribedBy("handover-lock-baseline-hint")}
                  >
                    {t(($) => $.subject.edit_baseline)}
                  </Button>
                  {locked ? (
                    <span
                      id="handover-lock-baseline-hint"
                      className="text-label text-muted-foreground"
                      data-slot="handover-lock-hint"
                    >
                      <Lock aria-hidden="true" className="mr-1 inline size-3" />
                      {t(($) => $.subject.lock_baseline)}
                    </span>
                  ) : null}
                </div>
              ) : null}
              {onDeleteReceivers ? (
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={entryDisabled}
                    onClick={onDeleteReceivers}
                    data-slot="handover-lock-entry"
                    data-entry="receivers"
                    data-locked={locked ? "true" : "false"}
                    aria-describedby={entryDescribedBy("handover-lock-receivers-hint")}
                  >
                    {t(($) => $.subject.delete_receivers)}
                  </Button>
                  {locked ? (
                    <span
                      id="handover-lock-receivers-hint"
                      className="text-label text-muted-foreground"
                      data-slot="handover-lock-hint"
                    >
                      <Lock aria-hidden="true" className="mr-1 inline size-3" />
                      {t(($) => $.subject.lock_receivers)}
                    </span>
                  ) : null}
                </div>
              ) : null}
            </div>
          </section>
        ) : null}

        <section className="space-y-2" aria-label={t(($) => $.subject.handover_history)}>
          <h3 className="text-caption font-medium text-muted-foreground">
            {t(($) => $.subject.handover_history)}
          </h3>
          {lock.isLoading ? (
            <Skeleton className="h-12 w-full" />
          ) : lock.handovers.length === 0 ? (
            <p className="text-label text-muted-foreground" data-slot="subject-handover-empty">
              {t(($) => $.subject.no_handovers)}
            </p>
          ) : (
            <ul className="space-y-1.5" data-slot="subject-handover-list">
              {lock.handovers.map((handover) => (
                <li
                  key={handover.id}
                  data-slot="subject-handover-row"
                  data-handover-id={handover.id}
                  data-status={handover.status}
                  className="flex flex-wrap items-center gap-2 rounded-md border px-3 py-2"
                >
                  <HandoverStatusBadge status={handover.status} size="sm" />
                  <span className="text-label">
                    {t(($) => $.list.source_to_target, {
                      source: handover.source_state,
                      target: handover.to_state ?? t(($) => $.list.no_target),
                    })}
                  </span>
                  <span className="text-caption text-muted-foreground">
                    {formatHandoverTime(handover.created_at)}
                  </span>
                  <AppLink
                    href={p.handoverDetail(handover.id)}
                    className="ml-auto text-label text-muted-foreground underline underline-offset-2 hover:text-foreground"
                  >
                    {t(($) => $.subject.open_detail)}
                  </AppLink>
                </li>
              ))}
            </ul>
          )}
        </section>
      </CardContent>

      {scope && effectiveConfig ? (
        <CreateHandoverDialog
          open={createOpen}
          onOpenChange={setCreateOpen}
          scope={scope}
          subject={subject}
          config={effectiveConfig}
          onCreated={() => {
            refreshAll();
            onHandoverCreated?.();
          }}
          onRefresh={refreshAll}
        />
      ) : null}
    </Card>
  );
}
