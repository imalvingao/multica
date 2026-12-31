"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  ArrowLeft,
  Download,
  History,
  Paperclip,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { collabApi } from "@multica/core/collab/t10/api";
import {
  isCollabDenied,
  isCollabNotFound,
} from "@multica/core/collab/t10/errors";
import { useCreateNote, useCreateReview, useUploadAttachment } from "@multica/core/collab/t10/mutations";
import {
  collabAttachmentsOptions,
  collabEventsOptions,
  collabNotesOptions,
  collabRequirementDetailOptions,
  collabReviewsOptions,
  collabTemplateOptions,
} from "@multica/core/collab/t10/queries";
import {
  eventTypeActionLabel,
  eventTypeKey,
  type CollabAttachment,
  type CollabRequirement,
  type RequirementEnvelope,
} from "@multica/core/collab/t10/schema";
import {
  NOTE_KINDS,
  REVIEW_RESULTS,
  type CollabScope,
  type NoteKind,
} from "@multica/core/collab/t10/types";
import {
  hasAction,
  validateAttachment,
} from "@multica/core/collab/t10/validation";
import { projectListOptions } from "@multica/core/projects/queries";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { useT } from "../../i18n";
import {
  CollabEmpty,
  CollabErrorNotice,
  CollabLink,
  CollabLoadingBlock,
  CollabPageHeader,
  CollabSection,
  CollabShell,
  FieldError,
  InlineSpinner,
  NativeSelect,
  RequirementStateBadge,
  ScopeBadge,
  formatBytes,
  formatDateTime,
  useCollabAttachmentErrorText,
  useCollabBaseContext,
  useCollabLabel,
  useCollabLinks,
  useCollabScopeContext,
  useCollabValidationText,
  useDefaultCollabScope,
  valueText,
} from "./shared";
import { CollabTransitionDialog } from "./transition-dialog";
import { SubjectHandoverPanel } from "../../handovers/subject-handover-panel";
import { useRequirementDraftGuard } from "../requirement-draft-guard";

function ScopePathText({
  scope,
  loadingText,
  unavailableText,
}: {
  scope: CollabScope;
  loadingText: string;
  unavailableText: string;
}) {
  const tenantId = scope.tenant_id?.trim() ?? "";
  const workspaceId = scope.workspace_id?.trim() ?? "";
  const projectId = scope.project_id?.trim() ?? "";
  const tenantsQuery = useQuery({
    ...myTenantsOptions(),
    enabled: !!tenantId,
  });
  const workspacesQuery = useQuery({
    ...workspaceListOptions(),
    enabled: !!workspaceId,
  });
  const projectsQuery = useQuery({
    ...projectListOptions(workspaceId),
    enabled: !!projectId && !!workspaceId,
  });

  const segments: { key: string; id: string; name: string; loading: boolean }[] = [];
  const tenant = (tenantsQuery.data ?? []).find(
    (item) => item.id === tenantId && item.name.trim(),
  );
  segments.push({
    key: "tenant",
    id: tenantId,
    name: tenant?.name.trim() ?? "",
    loading: tenantsQuery.isLoading,
  });
  if (workspaceId) {
    const workspace = (workspacesQuery.data ?? []).find(
      (item) =>
        item.id === workspaceId &&
        item.name.trim() &&
        (!item.tenant_id || !tenantId || item.tenant_id === tenantId),
    );
    segments.push({
      key: "workspace",
      id: workspaceId,
      name: workspace?.name.trim() ?? "",
      loading: workspacesQuery.isLoading,
    });
  }
  if (projectId) {
    const project = (projectsQuery.data ?? []).find(
      (item) =>
        item.id === projectId &&
        item.title.trim() &&
        (!workspaceId || item.workspace_id === workspaceId),
    );
    segments.push({
      key: "project",
      id: projectId,
      name: project?.title.trim() ?? "",
      loading: !!workspaceId && projectsQuery.isLoading,
    });
  }

  return (
    <span className="text-caption text-muted-foreground">
      {segments.map((segment, index) => (
        <React.Fragment key={segment.key}>
          {index > 0 ? " / " : null}
          <span title={segment.id} data-scope-id={segment.id}>
            {segment.name || (segment.loading ? loadingText : unavailableText)}
          </span>
        </React.Fragment>
      ))}
    </span>
  );
}

export interface CollabRequirementDetailPageProps {
  requirementId: string;
  initialScope?: CollabScope;
  onTransitioned?: (envelope: RequirementEnvelope) => void;
}

const REVIEW_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  passed: "success",
  returned: "warning",
  rejected: "destructive",
};

function requirementAllowedActions(
  envelope: RequirementEnvelope,
  requirement: CollabRequirement,
): string[] {
  return envelope.allowed_actions.length > 0
    ? envelope.allowed_actions
    : requirement.allowed_actions;
}

export function CollabRequirementDetailPage({
  requirementId,
  initialScope,
  onTransitioned,
}: CollabRequirementDetailPageProps) {
  const { t } = useT("collab_t10");
  const { t: tCollab } = useT("collab");
  const label = useCollabLabel();
  const validationText = useCollabValidationText();

  function noteKindText(kind: string): string {
    const key = `notes.kind.${kind}`;
    const translated = label(key);
    return translated !== key ? translated : label("notes.kind.unknown");
  }
  const attachmentErrorText = useCollabAttachmentErrorText();
  const links = useCollabLinks();
  const baseCtx = useCollabBaseContext();
  const fallbackScope = useDefaultCollabScope();
  const scopeCtx = useCollabScopeContext(initialScope ?? fallbackScope ?? null);
  const requestCtx = React.useMemo(
    () => ({
      ...scopeCtx,
      tenantId: scopeCtx.tenantId ?? baseCtx.tenantId ?? null,
      userId: scopeCtx.userId ?? baseCtx.userId ?? null,
      permissionVersion:
        scopeCtx.permissionVersion ?? baseCtx.permissionVersion ?? 0,
    }),
    [scopeCtx, baseCtx],
  );

  const reqQuery = useQuery({
    ...collabRequirementDetailOptions(requirementId, requestCtx),
    enabled: !!requirementId,
  });
  const queryClient = useQueryClient();

  const [transitionOpen, setTransitionOpen] = React.useState(false);
  const [noteKind, setNoteKind] = React.useState<NoteKind>("comment");
  const [noteBody, setNoteBody] = React.useState("");
  const [noteMissing, setNoteMissing] = React.useState(false);
  const [noteError, setNoteError] = React.useState<unknown>(null);
  const [reviewResult, setReviewResult] = React.useState("");
  const [reviewOpinion, setReviewOpinion] = React.useState("");
  const [reviewIssues, setReviewIssues] = React.useState<{
    result?: "required" | "not_allowed";
    opinion?: "required";
  }>({});
  const [reviewError, setReviewError] = React.useState<unknown>(null);
  const [uploadIssue, setUploadIssue] = React.useState<string | null>(null);
  const [uploadError, setUploadError] = React.useState<unknown>(null);
  const [downloadError, setDownloadError] = React.useState<unknown>(null);
  const [downloadingId, setDownloadingId] = React.useState<string | null>(null);

  const createNote = useCreateNote();
  const createReview = useCreateReview();
  const uploadAttachment = useUploadAttachment();

  const discardDrafts = React.useCallback(() => {
    setNoteKind("comment");
    setNoteBody("");
    setNoteMissing(false);
    setNoteError(null);
    setReviewResult("");
    setReviewOpinion("");
    setReviewIssues({});
    setReviewError(null);
  }, []);

  // Navigating to another requirement must never carry an unsubmitted note or
  // review into the new object when the route component is reused.
  React.useEffect(() => {
    discardDrafts();
  }, [requirementId, discardDrafts]);

  const detailDraftDirty =
    noteBody.trim() !== "" || reviewOpinion.trim() !== "" || reviewResult !== "";
  useRequirementDraftGuard("detail", {
    dirty: detailDraftDirty,
    busy: createNote.isPending || createReview.isPending || uploadAttachment.isPending,
    discard: discardDrafts,
  });

  const envelope = reqQuery.data ?? null;
  const requirement: CollabRequirement | null = envelope?.data ?? null;
  const allowedActions = React.useMemo(
    () =>
      envelope && requirement
        ? requirementAllowedActions(envelope, requirement)
        : [],
    [envelope, requirement],
  );
  const authorized = allowedActions.length > 0;
  const handoverLocked = Boolean(
    requirement?.handover_locked || requirement?.in_flight,
  );
  // An active handover lock empties allowed_actions too; that is a temporary
  // lock, not a read-only actor.
  const readOnly = !authorized && !handoverLocked;
  const canWrite =
    hasAction(allowedActions, "update") ||
    hasAction(allowedActions, "transition");
  const canTransition = hasAction(allowedActions, "transition");
  const tenantId =
    requirement?.scope.tenant_id || initialScope?.tenant_id || null;

  const attachmentScope: CollabScope =
    requirement?.scope && requirement.scope.tenant_id
      ? requirement.scope
      : (initialScope ?? { kind: "tenant", tenant_id: "" });

  const templateQuery = useQuery({
    ...collabTemplateOptions(requirement?.template_id ?? "", requestCtx),
    enabled: !!requirement?.template_id,
  });

  const notesQuery = useQuery({
    ...collabNotesOptions(requirementId, requestCtx),
    enabled: !!requirement?.id,
  });
  const reviewsQuery = useQuery({
    ...collabReviewsOptions(requirementId, requestCtx),
    enabled: !!requirement?.id,
  });
  const attachmentsQuery = useQuery({
    ...collabAttachmentsOptions({
      scope: attachmentScope,
      requirementId,
      ctx: requestCtx,
    }),
    enabled: !!requirement?.id && !!attachmentScope.tenant_id,
  });
  const eventsQuery = useQuery({
    ...collabEventsOptions({
      requirementId,
      ctx: requestCtx,
      enabled: !!requirement?.id,
    }),
    enabled: !!requirement?.id,
  });

  function fieldLabel(key: string): string {
    const full = `fields.${key}`;
    const translated = label(full);
    return translated === full ? key : translated;
  }

  async function handleAddNote(event: React.FormEvent) {
    event.preventDefault();
    if (createNote.isPending) return;
    setNoteError(null);
    if (noteBody.trim() === "") {
      setNoteMissing(true);
      return;
    }
    setNoteMissing(false);
    try {
      if (!requirement) return;
      await createNote.mutateAsync({
        requirementId,
        requirementRev: requirement.rev,
        input: { kind: noteKind, body: noteBody.trim() },
        tenantId,
      });
      setNoteBody("");
    } catch (err) {
      setNoteError(err);
    }
  }

  async function handleCreateReview(event: React.FormEvent) {
    event.preventDefault();
    if (createReview.isPending) return;
    setReviewError(null);
    const issues: typeof reviewIssues = {};
    if (!reviewResult) issues.result = "required";
    else if (!(REVIEW_RESULTS as readonly string[]).includes(reviewResult)) {
      issues.result = "not_allowed";
    }
    if (reviewOpinion.trim() === "") issues.opinion = "required";
    setReviewIssues(issues);
    if (Object.keys(issues).length > 0) return;
    try {
      if (!requirement) return;
      await createReview.mutateAsync({
        requirementId,
        requirementRev: requirement.rev,
        input: { result: reviewResult, opinion: reviewOpinion.trim() },
        tenantId,
      });
      setReviewResult("");
      setReviewOpinion("");
    } catch (err) {
      setReviewError(err);
    }
  }

  async function handleUpload(event: React.ChangeEvent<HTMLInputElement>) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    if (!file || uploadAttachment.isPending) return;
    setUploadError(null);
    const reason = validateAttachment(file);
    if (reason) {
      setUploadIssue(reason);
      input.value = "";
      return;
    }
    setUploadIssue(null);
    try {
      await uploadAttachment.mutateAsync({
        file,
        scope: attachmentScope,
        requirementId,
        tenantId,
      });
    } catch (err) {
      setUploadError(err);
    } finally {
      input.value = "";
    }
  }

  async function handleDownload(attachment: CollabAttachment) {
    if (!attachment.id) return;
    setDownloadError(null);
    setDownloadingId(attachment.id);
    try {
      const blob = await collabApi.downloadAttachment(attachment.id, {
        tenantId,
      });
      if (
        typeof document !== "undefined" &&
        typeof URL !== "undefined" &&
        typeof URL.createObjectURL === "function"
      ) {
        const url = URL.createObjectURL(blob);
        const anchor = document.createElement("a");
        anchor.href = url;
        anchor.download = attachment.name || attachment.id;
        document.body.appendChild(anchor);
        anchor.click();
        anchor.remove();
        if (typeof URL.revokeObjectURL === "function") {
          URL.revokeObjectURL(url);
        }
      }
    } catch (err) {
      setDownloadError(err);
    } finally {
      setDownloadingId(null);
    }
  }

  const back = (
    <CollabLink href={links.list} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-3.5" />
      {t(($) => $.common.backToList)}
    </CollabLink>
  );

  async function reloadRequirementForTransition() {
    const envelope = await collabApi.getRequirement(requirementId, {
      tenantId,
    });
    queryClient.setQueryData(
      collabRequirementDetailOptions(requirementId, requestCtx).queryKey,
      envelope,
    );
  }

  if (reqQuery.isLoading) {
    return (
      <CollabShell>
        <CollabPageHeader title={t(($) => $.detail.title)} back={back} />
        <CollabLoadingBlock />
      </CollabShell>
    );
  }

  if (reqQuery.isError) {
    if (isCollabNotFound(reqQuery.error)) {
      return (
        <CollabShell>
          <CollabPageHeader title={t(($) => $.detail.title)} back={back} />
          <CollabEmpty
            title={t(($) => $.detail.notFoundTitle)}
            description={t(($) => $.detail.notFoundDesc)}
            action={
              <Button
                render={<CollabLink href={links.list} />}
                nativeButton={false}
                variant="outline"
              >
                {t(($) => $.common.backToList)}
              </Button>
            }
          />
        </CollabShell>
      );
    }
    if (isCollabDenied(reqQuery.error)) {
      return (
        <CollabShell>
          <CollabPageHeader title={t(($) => $.detail.title)} back={back} />
          <CollabEmpty
            title={t(($) => $.detail.forbiddenTitle)}
            description={t(($) => $.detail.forbiddenDesc)}
          />
        </CollabShell>
      );
    }
    return (
      <CollabShell>
        <CollabPageHeader title={t(($) => $.detail.title)} back={back} />
        <CollabErrorNotice
          error={reqQuery.error}
          onRetry={() => void reqQuery.refetch()}
        />
      </CollabShell>
    );
  }

  if (!requirement || !requirement.id) {
    return (
      <CollabShell>
        <CollabPageHeader title={t(($) => $.detail.title)} back={back} />
        <CollabEmpty
          title={t(($) => $.detail.notFoundTitle)}
          description={t(($) => $.detail.notFoundDesc)}
        />
      </CollabShell>
    );
  }

  const template = templateQuery.data?.data ?? null;
  const valueEntries = Object.entries(requirement.values ?? {});
  const notes = notesQuery.data?.items ?? [];
  const reviews = reviewsQuery.data?.items ?? [];
  const attachments = attachmentsQuery.data?.items ?? [];
  const events = eventsQuery.data?.items ?? [];

  return (
    <CollabShell>
      <CollabPageHeader
        title={requirement.title || requirement.id}
        subtitle={requirement.id}
        back={back}
        actions={
          <>
            <RequirementStateBadge state={requirement.state} />
            {readOnly ? (
              <Badge variant="neutral">{t(($) => $.detail.readOnly)}</Badge>
            ) : null}
            {canTransition ? (
              <Button type="button" onClick={() => setTransitionOpen(true)}>
                {t(($) => $.detail.transitionAction)}
              </Button>
            ) : null}
          </>
        }
      />

      {readOnly ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>{t(($) => $.detail.readOnlyTitle)}</AlertTitle>
          <AlertDescription>{t(($) => $.detail.readOnlyDesc)}</AlertDescription>
        </Alert>
      ) : null}

      <SubjectHandoverPanel
        subject={{ kind: "requirement", id: requirement.id }}
        projectId={
          requirement.scope.kind === "project"
            ? requirement.scope.project_id
            : undefined
        }
        subjectType={requirement.type || null}
        currentState={requirement.state}
        canInitiate={canWrite}
        canWrite={canWrite}
        archived={requirement.archived}
        handoverLocked={handoverLocked}
        onChangeState={() => setTransitionOpen(true)}
        onHandoverCreated={() => {
          void reqQuery.refetch();
        }}
      />

      <CollabSection title={t(($) => $.detail.infoSection)}>
        <dl className="grid gap-4 md:grid-cols-2">
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldState)}
            </dt>
            <dd>
              <RequirementStateBadge state={requirement.state} />
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldScope)}
            </dt>
            <dd className="flex flex-wrap items-center gap-1.5 text-body">
              <ScopeBadge scope={requirement.scope} />
              <ScopePathText
                scope={requirement.scope}
                loadingText={t(($) => $.common.loading)}
                unavailableText={tCollab(($) => $.pickers.unavailable)}
              />
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldType)}
            </dt>
            <dd className="text-body">{requirement.type || "—"}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldPriority)}
            </dt>
            <dd className="text-body">{requirement.priority || "—"}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldOwner)}
            </dt>
            <dd className="break-all text-body">{requirement.owner || "—"}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldTemplate)}
            </dt>
            <dd className="break-all text-body">
              {requirement.template_id || "—"}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldCreatedBy)}
            </dt>
            <dd className="break-all text-body">
              {requirement.created_by || "—"}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldRev)}
            </dt>
            <dd className="text-body">{requirement.rev}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldCreatedAt)}
            </dt>
            <dd className="text-body">{formatDateTime(requirement.created_at)}</dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.detail.fieldUpdatedAt)}
            </dt>
            <dd className="text-body">{formatDateTime(requirement.updated_at)}</dd>
          </div>
        </dl>
      </CollabSection>

      <CollabSection title={t(($) => $.detail.valuesSection)}>
        {valueEntries.length === 0 ? (
          <p className="text-body text-muted-foreground">
            {t(($) => $.detail.noValues)}
          </p>
        ) : (
          <dl className="grid gap-4 md:grid-cols-2">
            {valueEntries.map(([key, value]) => (
              <div key={key} className="flex flex-col gap-1">
                <dt className="text-caption text-muted-foreground">
                  {fieldLabel(key)}
                </dt>
                <dd className="whitespace-pre-wrap break-words text-body">
                  {valueText(value)}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </CollabSection>

      <CollabSection title={t(($) => $.detail.rolesSection)}>
        {requirement.roles.length === 0 ? (
          <p className="text-body text-muted-foreground">
            {t(($) => $.detail.noRoles)}
          </p>
        ) : (
          <dl className="grid gap-4 md:grid-cols-2">
            {requirement.roles.map((role, index) => {
              const assignees = [
                role.user,
                ...(role.users ?? []),
              ].filter((value): value is string => !!value);
              return (
                <div key={`${role.role}-${index}`} className="flex flex-col gap-1">
                  <dt className="text-caption text-muted-foreground">
                    {role.role}
                  </dt>
                  <dd className="break-all text-body">
                    {assignees.length > 0 ? assignees.join(", ") : "—"}
                  </dd>
                </div>
              );
            })}
          </dl>
        )}
      </CollabSection>

      <>
          <CollabSection title={t(($) => $.notes.sectionTitle)}>
            {notesQuery.isLoading ? (
              <CollabLoadingBlock />
            ) : notesQuery.isError ? (
              <CollabErrorNotice
                error={notesQuery.error}
                onRetry={() => void notesQuery.refetch()}
              />
            ) : notes.length === 0 ? (
              <p className="text-body text-muted-foreground">
                {t(($) => $.notes.empty)}
              </p>
            ) : (
              <ul className="flex flex-col gap-3">
                {notes.map((note) => (
                  <li
                    key={note.id}
                    className="flex flex-col gap-1 rounded-md border border-border p-3"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant="neutral">
                        {noteKindText(note.kind)}
                      </Badge>
                      <span className="text-caption text-muted-foreground">
                        {note.author_name || note.author_id || "—"}
                      </span>
                      <span className="text-caption text-muted-foreground">
                        {formatDateTime(note.created_at)}
                      </span>
                    </div>
                    <p className="whitespace-pre-wrap break-words text-body">
                      {note.body}
                    </p>
                    {note.file_ref ? (
                      <span className="inline-flex items-center gap-1 text-caption text-muted-foreground">
                        <Paperclip className="size-3.5" />
                        {note.file_ref}
                      </span>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}

            {canWrite ? (
              <form
                className="mt-4 flex flex-col gap-3 border-t border-border pt-4"
                onSubmit={handleAddNote}
                noValidate
              >
                <div className="flex flex-col gap-1.5 md:max-w-xs">
                  <Label htmlFor="collab-note-kind">
                    {t(($) => $.notes.kindLabel)}
                  </Label>
                  <NativeSelect
                    id="collab-note-kind"
                    value={noteKind}
                    disabled={createNote.isPending}
                    onChange={(event) =>
                      setNoteKind(event.target.value as NoteKind)
                    }
                  >
                    {NOTE_KINDS.map((kind) => (
                      <option key={kind} value={kind}>
                        {label(`notes.kind.${kind}`)}
                      </option>
                    ))}
                  </NativeSelect>
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="collab-note-body">
                    {t(($) => $.notes.bodyLabel)}
                  </Label>
                  <Textarea
                    id="collab-note-body"
                    value={noteBody}
                    disabled={createNote.isPending}
                    aria-invalid={noteMissing ? true : undefined}
                    onChange={(event) => {
                      setNoteBody(event.target.value);
                      if (noteMissing) setNoteMissing(false);
                    }}
                  />
                  <FieldError
                    message={
                      noteMissing ? validationText("required") : null
                    }
                  />
                </div>
                {noteError ? <CollabErrorNotice error={noteError} /> : null}
                <div className="flex justify-end">
                  <Button type="submit" disabled={createNote.isPending}>
                    {createNote.isPending ? <InlineSpinner /> : null}
                    {createNote.isPending
                      ? t(($) => $.notes.submitting)
                      : t(($) => $.notes.submit)}
                  </Button>
                </div>
              </form>
            ) : null}
          </CollabSection>

          <CollabSection title={t(($) => $.reviews.sectionTitle)}>
            {reviewsQuery.isLoading ? (
              <CollabLoadingBlock />
            ) : reviewsQuery.isError ? (
              <CollabErrorNotice
                error={reviewsQuery.error}
                onRetry={() => void reviewsQuery.refetch()}
              />
            ) : reviews.length === 0 ? (
              <p className="text-body text-muted-foreground">
                {t(($) => $.reviews.empty)}
              </p>
            ) : (
              <ul className="flex flex-col gap-3">
                {reviews.map((review) => (
                  <li
                    key={review.id}
                    className="flex flex-col gap-1 rounded-md border border-border p-3"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge
                        variant={
                          REVIEW_VARIANT[review.result] ?? "neutral"
                        }
                      >
                        {label(`reviews.result.${review.result}`)}
                      </Badge>
                      <span className="text-caption text-muted-foreground">
                        {review.reviewer_name || review.reviewer_id || "—"}
                      </span>
                      <span className="text-caption text-muted-foreground">
                        {formatDateTime(review.created_at)}
                      </span>
                    </div>
                    <p className="whitespace-pre-wrap break-words text-body">
                      {review.opinion}
                    </p>
                  </li>
                ))}
              </ul>
            )}

            {canWrite ? (
              <form
                className="mt-4 flex flex-col gap-3 border-t border-border pt-4"
                onSubmit={handleCreateReview}
                noValidate
              >
                <div className="flex flex-col gap-1.5 md:max-w-xs">
                  <Label htmlFor="collab-review-result">
                    {t(($) => $.reviews.resultLabel)}
                  </Label>
                  <NativeSelect
                    id="collab-review-result"
                    value={reviewResult}
                    disabled={createReview.isPending}
                    aria-invalid={reviewIssues.result ? true : undefined}
                    onChange={(event) => {
                      setReviewResult(event.target.value);
                      setReviewIssues((current) => ({
                        ...current,
                        result: undefined,
                      }));
                    }}
                  >
                    <option value="">
                      {t(($) => $.common.selectPlaceholder)}
                    </option>
                    {REVIEW_RESULTS.map((result) => (
                      <option key={result} value={result}>
                        {label(`reviews.result.${result}`)}
                      </option>
                    ))}
                  </NativeSelect>
                  <FieldError
                    message={
                      reviewIssues.result
                        ? validationText(reviewIssues.result)
                        : null
                    }
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="collab-review-opinion">
                    {t(($) => $.reviews.opinionLabel)}
                  </Label>
                  <Textarea
                    id="collab-review-opinion"
                    value={reviewOpinion}
                    disabled={createReview.isPending}
                    aria-invalid={reviewIssues.opinion ? true : undefined}
                    onChange={(event) => {
                      setReviewOpinion(event.target.value);
                      setReviewIssues((current) => ({
                        ...current,
                        opinion: undefined,
                      }));
                    }}
                  />
                  <FieldError
                    message={
                      reviewIssues.opinion
                        ? validationText(reviewIssues.opinion)
                        : null
                    }
                  />
                </div>
                {reviewError ? <CollabErrorNotice error={reviewError} /> : null}
                <div className="flex justify-end">
                  <Button type="submit" disabled={createReview.isPending}>
                    {createReview.isPending ? <InlineSpinner /> : null}
                    {createReview.isPending
                      ? t(($) => $.reviews.submitting)
                      : t(($) => $.reviews.submit)}
                  </Button>
                </div>
              </form>
            ) : null}
          </CollabSection>

          <CollabSection title={t(($) => $.attachments.sectionTitle)}>
            {attachmentsQuery.isLoading ? (
              <CollabLoadingBlock />
            ) : attachmentsQuery.isError ? (
              <CollabErrorNotice
                error={attachmentsQuery.error}
                onRetry={() => void attachmentsQuery.refetch()}
              />
            ) : attachments.length === 0 ? (
              <p className="text-body text-muted-foreground">
                {t(($) => $.attachments.empty)}
              </p>
            ) : (
              <ul className="flex flex-col gap-2">
                {attachments.map((attachment) => (
                  <li
                    key={attachment.id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border p-3"
                  >
                    <div className="flex min-w-0 flex-col gap-0.5">
                      <span className="flex items-center gap-1.5 break-all text-body">
                        <Paperclip className="size-3.5 shrink-0" />
                        {attachment.name || attachment.id}
                      </span>
                      <span className="text-caption text-muted-foreground">
                        {formatBytes(attachment.size)}
                        {attachment.content_type
                          ? ` · ${attachment.content_type}`
                          : ""}
                        {attachment.created_by
                          ? ` · ${attachment.created_by}`
                          : ""}
                        {attachment.created_at
                          ? ` · ${formatDateTime(attachment.created_at)}`
                          : ""}
                      </span>
                    </div>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={downloadingId === attachment.id}
                      onClick={() => void handleDownload(attachment)}
                    >
                      {downloadingId === attachment.id ? (
                        <InlineSpinner />
                      ) : (
                        <Download className="size-3.5" />
                      )}
                      {t(($) => $.attachments.download)}
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            {downloadError ? <CollabErrorNotice error={downloadError} /> : null}

            {canWrite ? (
              <div className="mt-4 flex flex-col gap-2 border-t border-border pt-4">
                <Label htmlFor="collab-attachment-file">
                  {t(($) => $.attachments.upload)}
                </Label>
                <Input
                  id="collab-attachment-file"
                  type="file"
                  disabled={uploadAttachment.isPending}
                  aria-invalid={uploadIssue ? true : undefined}
                  onChange={(event) => void handleUpload(event)}
                />
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.attachments.uploadHint)}
                </p>
                <FieldError
                  message={
                    uploadIssue ? attachmentErrorText(uploadIssue) : null
                  }
                />
                {uploadAttachment.isPending ? (
                  <p
                    className="inline-flex items-center gap-1.5 text-caption text-muted-foreground"
                    role="status"
                  >
                    <InlineSpinner />
                    {t(($) => $.attachments.uploading)}
                  </p>
                ) : null}
                {uploadError ? (
                  <CollabErrorNotice error={uploadError} />
                ) : null}
              </div>
            ) : null}
          </CollabSection>

          <CollabSection
            title={t(($) => $.history.sectionTitle)}
            description={t(($) => $.history.description)}
          >
            {eventsQuery.isLoading ? (
              <CollabLoadingBlock />
            ) : eventsQuery.isError ? (
              isCollabNotFound(eventsQuery.error) ? (
                <p className="text-body text-muted-foreground">
                  {t(($) => $.history.unavailable)}
                </p>
              ) : (
                <CollabErrorNotice
                  error={eventsQuery.error}
                  onRetry={() => void eventsQuery.refetch()}
                />
              )
            ) : events.length === 0 ? (
              <p className="text-body text-muted-foreground">
                {t(($) => $.history.empty)}
              </p>
            ) : (
              <ul className="flex flex-col gap-3">
                {events.map((event, index) => {
                  const typeKey = eventTypeKey(event.event_type);
                  const actionKey = typeKey ? `eventType.${typeKey}` : "";
                  const translatedAction =
                    actionKey &&
                    event.action === eventTypeActionLabel(event.event_type)
                      ? label(actionKey)
                      : "";
                  const actionText =
                    translatedAction && translatedAction !== actionKey
                      ? translatedAction
                      : event.action || event.event_type || "—";
                  return (
                    <li
                      key={
                        event.id ||
                        `${event.action}:${event.created_at ?? ""}:${index}`
                      }
                      className="flex flex-col gap-1 rounded-md border border-border p-3"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <History className="size-3.5 text-muted-foreground" />
                        <span className="text-body">{actionText}</span>
                        {event.from_state || event.to_state ? (
                          <span className="inline-flex items-center gap-1 text-caption text-muted-foreground">
                            <RequirementStateBadge state={event.from_state} />
                            <span aria-hidden="true">→</span>
                            <RequirementStateBadge state={event.to_state} />
                          </span>
                        ) : null}
                        <span className="text-caption text-muted-foreground">
                          {event.actor_name || event.actor_id || "—"}
                        </span>
                        <span className="text-caption text-muted-foreground">
                          {formatDateTime(event.created_at)}
                        </span>
                      </div>
                      {event.summary ? (
                        <p className="whitespace-pre-wrap break-words text-body">
                          {event.summary}
                        </p>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            )}
          </CollabSection>
      </>

      <CollabTransitionDialog
        open={transitionOpen}
        onOpenChange={setTransitionOpen}
        requirement={requirement}
        template={template}
        templateLoading={templateQuery.isLoading}
        tenantId={tenantId}
        onTransitioned={(result) => {
          setTransitionOpen(false);
          void reqQuery.refetch();
          onTransitioned?.(result);
        }}
        onReload={reloadRequirementForTransition}
      />
    </CollabShell>
  );
}
