"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, ArrowLeft, Plus, RefreshCw, Trash2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { useWorkspacePaths } from "@multica/core/paths";
import { requirementQueryOptions } from "@multica/core/collab/queries";
import {
  useResolveRoleMutation,
  useUpdateRequirementRolesMutation,
} from "@multica/core/collab/mutations";
import { collabErrorCode } from "@multica/core/collab/errors";
import {
  normalizeBindingMode,
  type CollabRequirement,
  type CollabRequirementRole,
  type CollabRequirementRoleInput,
  type CollabResolveResult,
} from "@multica/core/collab/schema";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { useCollabViewContext } from "./context";
import {
  CollabEmpty,
  CollabErrorAlert,
  CollabInlineSpinner,
  CollabLoading,
  CollabModeBadge,
  CollabPageHeader,
  CollabPersonMultiPicker,
  CollabScopeBadge,
  CollabSourceBadge,
  CollabValidation,
} from "./shared";

interface RoleDraft {
  key: string;
  role: string;
  users: string[];
  mode: string | null;
}

function toDraftRows(
  roles: CollabRequirementRole[],
  keyFor: (index: number) => string,
): RoleDraft[] {
  return roles.map((entry, index) => ({
    key: keyFor(index),
    role: entry.role,
    users: [...entry.users],
    mode: entry.mode ? normalizeBindingMode(entry.mode) : null,
  }));
}

function rowsEqual(a: RoleDraft[], b: RoleDraft[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((row, index) => {
    const other = b[index];
    if (!other) return false;
    if (row.role.trim() !== other.role.trim()) return false;
    if ((row.mode ?? null) !== (other.mode ?? null)) return false;
    if (row.users.length !== other.users.length) return false;
    return row.users.every((user, userIndex) => user === other.users[userIndex]);
  });
}

function normalizeResolveCode(value: string | null | undefined): string {
  return (value ?? "").trim().toUpperCase();
}

export function CollabRequirementRolesPage({ requirementId }: { requirementId: string }) {
  const { t } = useT("collab");
  const ctx = useCollabViewContext();
  const p = useWorkspacePaths();

  const reqQuery = useQuery(requirementQueryOptions(ctx.queryContext, requirementId));
  const requirement: CollabRequirement | undefined = reqQuery.data?.data;

  const updateRoles = useUpdateRequirementRolesMutation(ctx.queryContext);
  const resolveRole = useResolveRoleMutation();

  const keyRef = React.useRef(0);
  const nextKey = React.useCallback(() => {
    keyRef.current += 1;
    return `draft-${keyRef.current}`;
  }, []);

  const serverDrafts = React.useMemo(
    () => toDraftRows(requirement?.roles ?? [], (index) => `server-${index}`),
    [requirement?.roles],
  );

  const [draft, setDraft] = React.useState<RoleDraft[] | null>(null);
  const rows = draft ?? serverDrafts;
  const dirty = draft !== null && !rowsEqual(draft, serverDrafts);

  const [formError, setFormError] = React.useState<string | null>(null);
  const [saveError, setSaveError] = React.useState<unknown>(null);

  const [stage, setStage] = React.useState("");
  const [resolveRoleInput, setResolveRoleInput] = React.useState("");
  const [executors, setExecutors] = React.useState<string[]>([]);
  const [resolveFieldError, setResolveFieldError] = React.useState<string | null>(null);
  const [resolveError, setResolveError] = React.useState<unknown>(null);
  const [resolveResult, setResolveResult] = React.useState<CollabResolveResult | null>(null);

  React.useEffect(() => {
    setDraft(null);
    setFormError(null);
    setSaveError(null);
    setStage("");
    setResolveRoleInput("");
    setExecutors([]);
    setResolveFieldError(null);
    setResolveError(null);
    setResolveResult(null);
  }, [requirementId]);

  const updateRow = (key: string, patch: Partial<RoleDraft>) => {
    setFormError(null);
    setDraft(rows.map((row) => (row.key === key ? { ...row, ...patch } : row)));
  };

  const addRow = () => {
    setFormError(null);
    setDraft([...rows, { key: nextKey(), role: "", users: [], mode: null }]);
  };

  const removeRow = (key: string) => {
    setFormError(null);
    setDraft(rows.filter((row) => row.key !== key));
  };

  const validateRows = (list: RoleDraft[]): string | null => {
    const seen = new Set<string>();
    for (const row of list) {
      const role = row.role.trim();
      if (!role) return t(($) => $.requirement.roleRequired);
      if (seen.has(role)) return t(($) => $.requirement.duplicateRole);
      seen.add(role);
      if (row.users.length === 0) return t(($) => $.requirement.peopleRequired);
    }
    return null;
  };

  const submitSave = async () => {
    if (!requirement) return;
    const validation = validateRows(rows);
    if (validation) {
      setFormError(validation);
      return;
    }
    setFormError(null);
    setSaveError(null);
    const payload: CollabRequirementRoleInput[] = rows.map((row) => ({
      role: row.role.trim(),
      users: [...row.users],
      ...(row.mode ? { mode: row.mode } : {}),
    }));
    try {
      const updated = await updateRoles.mutateAsync({
        id: requirement.id || requirementId,
        rev: requirement.rev,
        roles: payload,
      });
      setDraft(toDraftRows(updated.data.roles, () => nextKey()));
      setResolveResult(null);
      setResolveError(null);
      toast.success(t(($) => $.requirement.rolesSaved));
    } catch (error) {
      setSaveError(error);
    }
  };

  const submitResolve = async () => {
    if (!requirement) return;
    const stageValue = stage.trim();
    if (!stageValue) {
      setResolveFieldError(t(($) => $.requirement.stageRequired));
      return;
    }
    const roleValue = resolveRoleInput.trim();
    if (!roleValue) {
      setResolveFieldError(t(($) => $.requirement.roleResolveRequired));
      return;
    }
    setResolveFieldError(null);
    setResolveError(null);
    setResolveResult(null);
    try {
      const response = await resolveRole.mutateAsync({
        scope: requirement.scope,
        req: requirement.id || requirementId,
        stage: stageValue,
        role: roleValue,
        executors,
      });
      setResolveResult(response.data);
    } catch (error) {
      setResolveError(error);
    }
  };

  const backLink = (
    <AppLink href={p.collab()} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-4" />
      {t(($) => $.common.back)}
    </AppLink>
  );

  if (reqQuery.isLoading) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
        <CollabPageHeader title={t(($) => $.requirement.rolesTitle)} back={backLink} />
        <CollabLoading />
      </div>
    );
  }

  if (reqQuery.error || !requirement) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
        <CollabPageHeader title={t(($) => $.requirement.rolesTitle)} back={backLink} />
        <CollabErrorAlert
          error={reqQuery.error ?? new Error("NOT_FOUND")}
          onRetry={() => void reqQuery.refetch()}
        />
      </div>
    );
  }

  const saveConflict = collabErrorCode(saveError) === "REV_CONFLICT";
  const resolveErrorCode = collabErrorCode(resolveError);
  const blockedCode = normalizeResolveCode(resolveResult?.blocked_reason);
  const exemptBasis = resolveResult?.exempt_basis ?? null;

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
      <CollabPageHeader
        title={t(($) => $.requirement.rolesTitle)}
        subtitle={t(($) => $.requirement.rolesSubtitle)}
        back={backLink}
      />

      <div className="flex flex-wrap items-center gap-2 text-body">
        <span className="font-medium">{requirement.title || requirementId}</span>
        <CollabScopeBadge
          scope={requirement.scope}
          projectTitle={ctx.projectTitle(requirement.scope.project_id)}
        />
      </div>

      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="font-heading text-subheading font-semibold">
              {t(($) => $.requirement.rolesTitle)}
            </h2>
            {dirty ? <Badge variant="warning">{t(($) => $.requirement.unsaved)}</Badge> : null}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" variant="outline" onClick={addRow} disabled={updateRoles.isPending}>
              <Plus />
              {t(($) => $.requirement.addRole)}
            </Button>
            <Button
              type="button"
              onClick={() => void submitSave()}
              disabled={!dirty || updateRoles.isPending}
            >
              {updateRoles.isPending ? <CollabInlineSpinner /> : null}
              {updateRoles.isPending
                ? t(($) => $.requirement.savingRoles)
                : t(($) => $.requirement.saveRoles)}
            </Button>
          </div>
        </div>

        {rows.length === 0 ? (
          <CollabEmpty
            title={t(($) => $.requirement.noRoles)}
            description={t(($) => $.requirement.noRolesHint)}
          />
        ) : (
          <div className="flex flex-col gap-3">
            {rows.map((row) => {
              const rowLabel = row.role.trim() || t(($) => $.requirement.peopleLabel);
              return (
                <div
                  key={row.key}
                  className="flex flex-col gap-3 rounded-card border border-border p-4"
                >
                  <div className="flex flex-wrap items-start gap-3">
                    <div className="flex min-w-56 flex-1 flex-col gap-1.5">
                      <Label htmlFor={`collab-req-role-${row.key}`}>
                        {t(($) => $.requirement.roleLabel)}
                      </Label>
                      <Input
                        id={`collab-req-role-${row.key}`}
                        aria-label={t(($) => $.requirement.roleLabel)}
                        placeholder={t(($) => $.requirement.rolePlaceholder)}
                        value={row.role}
                        onChange={(event) => updateRow(row.key, { role: event.target.value })}
                        disabled={updateRoles.isPending}
                      />
                    </div>
                    {row.mode ? (
                      <div className="flex flex-col gap-1.5">
                        <span className="text-caption text-muted-foreground">
                          {t(($) => $.mode.label)}
                        </span>
                        <CollabModeBadge mode={row.mode} />
                      </div>
                    ) : null}
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => removeRow(row.key)}
                      disabled={updateRoles.isPending}
                      className="mt-5"
                    >
                      <Trash2 />
                      {t(($) => $.requirement.removeRole)}
                    </Button>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>{t(($) => $.requirement.peopleLabel)}</Label>
                    {ctx.peopleLoading ? (
                      <CollabLoading />
                    ) : (
                      <CollabPersonMultiPicker
                        people={ctx.people}
                        selected={row.users}
                        onChange={(next) => updateRow(row.key, { users: next })}
                        disabled={updateRoles.isPending}
                        ariaLabelPrefix={rowLabel}
                      />
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}

        <CollabValidation message={formError} />

        {saveConflict ? (
          <Alert variant="destructive">
            <AlertCircle />
            <AlertTitle>{t(($) => $.errors.REV_CONFLICT)}</AlertTitle>
            <AlertDescription>
              <div className="flex flex-wrap items-center gap-2">
                <span>{t(($) => $.requirement.conflict)}</span>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setSaveError(null);
                    setDraft(null);
                    void reqQuery.refetch();
                  }}
                >
                  <RefreshCw />
                  {t(($) => $.requirement.reloadRequirement)}
                </Button>
              </div>
            </AlertDescription>
          </Alert>
        ) : saveError ? (
          <CollabErrorAlert error={saveError} />
        ) : null}
      </section>

      <section className="flex flex-col gap-3 border-t border-border pt-6">
        <div>
          <h2 className="font-heading text-subheading font-semibold">
            {t(($) => $.requirement.resolveTitle)}
          </h2>
          <p className="mt-1 max-w-2xl text-body text-muted-foreground">
            {t(($) => $.requirement.resolveSubtitle)}
          </p>
        </div>

        {dirty ? (
          <Alert>
            <AlertCircle />
            <AlertTitle>{t(($) => $.requirement.unsaved)}</AlertTitle>
            <AlertDescription>{t(($) => $.requirement.unsavedHint)}</AlertDescription>
          </Alert>
        ) : null}

        <div className="grid gap-3 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-req-resolve-stage">{t(($) => $.requirement.stageLabel)}</Label>
            <Input
              id="collab-req-resolve-stage"
              aria-label={t(($) => $.requirement.stageLabel)}
              placeholder={t(($) => $.requirement.stagePlaceholder)}
              value={stage}
              onChange={(event) => {
                setStage(event.target.value);
                setResolveFieldError(null);
              }}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-req-resolve-role">{t(($) => $.requirement.resolveRole)}</Label>
            <Input
              id="collab-req-resolve-role"
              aria-label={t(($) => $.requirement.resolveRole)}
              placeholder={t(($) => $.requirement.rolePlaceholder)}
              value={resolveRoleInput}
              onChange={(event) => {
                setResolveRoleInput(event.target.value);
                setResolveFieldError(null);
              }}
            />
          </div>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label>{t(($) => $.requirement.executorsLabel)}</Label>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.requirement.executorsHint)}
          </p>
          <CollabPersonMultiPicker
            people={ctx.people}
            selected={executors}
            onChange={setExecutors}
            ariaLabelPrefix={t(($) => $.requirement.executorsLabel)}
          />
        </div>

        <CollabValidation message={resolveFieldError} />

        <div className="flex items-center gap-2">
          <Button
            type="button"
            onClick={() => void submitResolve()}
            disabled={resolveRole.isPending || dirty}
          >
            {resolveRole.isPending ? <CollabInlineSpinner /> : null}
            {resolveRole.isPending
              ? t(($) => $.requirement.resolving)
              : t(($) => $.requirement.resolveButton)}
          </Button>
        </div>

        {resolveErrorCode === "ROLE_UNMAPPED" ? (
          <Alert variant="destructive">
            <AlertCircle />
            <AlertTitle>{t(($) => $.requirement.blockedTitle)}</AlertTitle>
            <AlertDescription>{t(($) => $.requirement.blockedUnmapped)}</AlertDescription>
          </Alert>
        ) : resolveErrorCode === "ROLE_FORBIDDEN" ? (
          <Alert variant="destructive">
            <AlertCircle />
            <AlertTitle>{t(($) => $.errors.permissionTitle)}</AlertTitle>
            <AlertDescription>{t(($) => $.requirement.blockedForbidden)}</AlertDescription>
          </Alert>
        ) : resolveError ? (
          <CollabErrorAlert error={resolveError} />
        ) : null}

        {resolveResult ? (
          <div className="flex flex-col gap-3 rounded-card border border-border p-4">
            <h3 className="font-heading text-body font-semibold">
              {t(($) => $.requirement.resultTitle)}
            </h3>
            {resolveResult.exempt ? (
              <Alert>
                <AlertCircle />
                <AlertTitle>{t(($) => $.requirement.exemptTitle)}</AlertTitle>
                <AlertDescription>
                  {exemptBasis
                    ? t(($) => $.requirement.exemptWithBasis, { basis: exemptBasis })
                    : t(($) => $.requirement.exemptWithoutBasis)}
                </AlertDescription>
              </Alert>
            ) : blockedCode === "ROLE_UNMAPPED" ? (
              <Alert variant="destructive">
                <AlertCircle />
                <AlertTitle>{t(($) => $.requirement.blockedTitle)}</AlertTitle>
                <AlertDescription>{t(($) => $.requirement.blockedUnmapped)}</AlertDescription>
              </Alert>
            ) : blockedCode === "ROLE_FORBIDDEN" ? (
              <Alert variant="destructive">
                <AlertCircle />
                <AlertTitle>{t(($) => $.errors.permissionTitle)}</AlertTitle>
                <AlertDescription>{t(($) => $.requirement.blockedForbidden)}</AlertDescription>
              </Alert>
            ) : blockedCode ? (
              <Alert variant="destructive">
                <AlertCircle />
                <AlertTitle>{t(($) => $.requirement.blockedTitle)}</AlertTitle>
                <AlertDescription>
                  {t(($) => $.requirement.blockedUnknown, {
                    code: resolveResult.blocked_reason ?? blockedCode,
                  })}
                </AlertDescription>
              </Alert>
            ) : (
              <>
                <div className="flex flex-col gap-1">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.requirement.resolvedPeople)}
                  </span>
                  {resolveResult.users.length === 0 ? (
                    <span className="text-body text-muted-foreground">
                      {t(($) => $.requirement.resolvedNone)}
                    </span>
                  ) : (
                    <ul className="flex flex-col gap-1 text-body">
                      {resolveResult.users.map((userId) => (
                        <li key={userId}>{ctx.personName(userId)}</li>
                      ))}
                    </ul>
                  )}
                </div>
                <dl className="flex flex-wrap gap-x-6 gap-y-2 text-body">
                  <div className="flex items-center gap-2">
                    <dt className="text-muted-foreground">
                      {t(($) => $.requirement.sourceLabel)}
                    </dt>
                    <dd>
                      <CollabSourceBadge source={resolveResult.source} />
                    </dd>
                  </div>
                  <div className="flex items-center gap-2">
                    <dt className="text-muted-foreground">{t(($) => $.requirement.modeLabel)}</dt>
                    <dd>
                      <CollabModeBadge mode={resolveResult.mode} />
                    </dd>
                  </div>
                  {resolveResult.policy_rev > 0 ? (
                    <div className="flex items-center gap-2">
                      <dt className="text-muted-foreground">
                        {t(($) => $.requirement.policyRev, { rev: resolveResult.policy_rev })}
                      </dt>
                    </div>
                  ) : null}
                </dl>
              </>
            )}
          </div>
        ) : null}
      </section>
    </div>
  );
}

export default CollabRequirementRolesPage;
