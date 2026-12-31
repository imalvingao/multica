"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, ArrowLeft, Plus, RefreshCw, Trash2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  requirementNominationsQueryOptions,
  requirementQueryOptions,
} from "@multica/core/collab/t04/queries";
import {
  useResolveRoleMutation,
  useSaveRequirementNominationsMutation,
} from "@multica/core/collab/t04/mutations";
import { collabErrorCode } from "@multica/core/collab/t04/errors";
import {
  normalizeBindingMode,
  type CollabNomination,
  type CollabRequirement,
  type CollabResolveResult,
} from "@multica/core/collab/t04/schema";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { OpenCombobox } from "../pickers";
import { useRequirementDraftGuard } from "../requirement-draft-guard";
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
  useCollabRoleSuggestions,
} from "./shared";

interface RoleDraft {
  key: string;
  role: string;
  users: string[];
  mode: string | null;
  rev: number;
}

function sameUsers(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((user, index) => user === b[index]);
}

function rowsEqual(a: RoleDraft[], b: RoleDraft[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((row, index) => {
    const other = b[index];
    if (!other) return false;
    if (row.role.trim() !== other.role.trim()) return false;
    if ((row.mode ?? null) !== (other.mode ?? null)) return false;
    return sameUsers(row.users, other.users);
  });
}

function buildBaselineRows(
  requirement: CollabRequirement,
  nominations: Record<string, CollabNomination> | undefined,
  overrides: Record<string, CollabNomination>,
  extraRoles: string[],
): RoleDraft[] {
  const roles: string[] = [];
  for (const entry of requirement.roles) {
    const role = entry.role.trim();
    if (role && !roles.includes(role)) roles.push(role);
  }
  for (const role of extraRoles) {
    if (role && !roles.includes(role)) roles.push(role);
  }
  const rows: RoleDraft[] = [];
  for (const role of roles) {
    const meta = requirement.roles.find((entry) => entry.role.trim() === role);
    const nomination = overrides[role] ?? nominations?.[role];
    const users = nomination ? [...nomination.users] : [];
    // Keep roles defined by the requirement visible even when nobody is
    // assigned yet, so they can be filled directly instead of retyped.
    if (users.length === 0 && !meta) continue;
    rows.push({
      key: `server-${role}`,
      role,
      users,
      mode: meta?.mode ? normalizeBindingMode(meta.mode) : null,
      rev: nomination?.rev ?? 0,
    });
  }
  return rows;
}

function normalizeResolveCode(value: string | null | undefined): string {
  return (value ?? "").trim().toUpperCase();
}

export function CollabRequirementRolesPage({ requirementId }: { requirementId: string }) {
  const { t } = useT("collab_t04");
  const ctx = useCollabViewContext();
  const p = useWorkspacePaths();

  const reqQuery = useQuery(requirementQueryOptions(ctx.queryContext, requirementId));
  const requirement: CollabRequirement | undefined = reqQuery.data?.data;

  const [extraRoles, setExtraRoles] = React.useState<string[]>([]);
  const [nominationOverrides, setNominationOverrides] = React.useState<
    Record<string, CollabNomination>
  >({});

  const nominationRoles = React.useMemo(() => {
    const roles: string[] = [];
    for (const entry of requirement?.roles ?? []) {
      const role = entry.role.trim();
      if (role && !roles.includes(role)) roles.push(role);
    }
    for (const role of extraRoles) {
      if (role && !roles.includes(role)) roles.push(role);
    }
    return roles;
  }, [requirement?.roles, extraRoles]);

  const nominationsQuery = useQuery(
    requirementNominationsQueryOptions(
      ctx.queryContext,
      requirementId,
      nominationRoles,
      Boolean(requirement),
    ),
  );

  const saveNominations = useSaveRequirementNominationsMutation(ctx.queryContext);
  const resolveRole = useResolveRoleMutation();

  const keyRef = React.useRef(0);
  const nextKey = React.useCallback(() => {
    keyRef.current += 1;
    return `draft-${keyRef.current}`;
  }, []);

  const serverDrafts = React.useMemo(
    () =>
      requirement
        ? buildBaselineRows(requirement, nominationsQuery.data, nominationOverrides, extraRoles)
        : [],
    [requirement, nominationsQuery.data, nominationOverrides, extraRoles],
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

  const roleSuggestions = useCollabRoleSuggestions(
    ctx,
    requirement?.scope,
    [
      resolveRoleInput,
      ...(requirement?.roles ?? []).map((entry) => entry.role),
      ...rows.map((row) => row.role),
    ],
    Boolean(requirement),
  );
  const stageSuggestions = React.useMemo(
    () => (stage.trim() ? [stage.trim()] : []),
    [stage],
  );

  React.useEffect(() => {
    setDraft(null);
    setExtraRoles([]);
    setNominationOverrides({});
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
    setDraft([...rows, { key: nextKey(), role: "", users: [], mode: null, rev: 0 }]);
  };

  const removeRow = (key: string) => {
    setFormError(null);
    setDraft(rows.filter((row) => row.key !== key));
  };

  const validateRows = (list: RoleDraft[], baseline: RoleDraft[]): string | null => {
    const seen = new Set<string>();
    const baselineByRole = new Map(baseline.map((row) => [row.role.trim(), row]));
    for (const row of list) {
      const role = row.role.trim();
      if (!role) return t(($) => $.requirement.roleRequired);
      if (seen.has(role)) return t(($) => $.requirement.duplicateRole);
      seen.add(role);
      if (row.users.length === 0) {
        const base = baselineByRole.get(role);
        // A requirement-defined role that has never had assignees (or was
        // revoked) may stay empty while other roles are edited; a newly added
        // role or one being cleared must pick at least one person.
        if (!base || base.users.length > 0) return t(($) => $.requirement.peopleRequired);
      }
    }
    return null;
  };

  const submitSave = async () => {
    if (!requirement) return;
    const validation = validateRows(rows, serverDrafts);
    if (validation) {
      setFormError(validation);
      return;
    }
    setFormError(null);
    setSaveError(null);
    const baselineByRole = new Map(serverDrafts.map((row) => [row.role.trim(), row]));
    const currentRoles = new Set(rows.map((row) => row.role.trim()));
    const sets: { role: string; rev: number; users: string[] }[] = [];
    for (const row of rows) {
      const role = row.role.trim();
      const base = baselineByRole.get(role);
      if (!base || !sameUsers(base.users, row.users)) {
        sets.push({ role, rev: base?.rev ?? 0, users: [...row.users] });
      }
    }
    for (const base of serverDrafts) {
      const role = base.role.trim();
      if (!currentRoles.has(role) && (base.users.length > 0 || base.rev > 0)) {
        sets.push({ role, rev: base.rev, users: [] });
      }
    }
    if (sets.length === 0) {
      setDraft(null);
      return;
    }
    try {
      const saved = await saveNominations.mutateAsync({
        requirementId: requirement.id || requirementId,
        sets,
      });
      setNominationOverrides((previous) => {
        const next = { ...previous };
        for (const entry of saved) next[entry.role] = entry;
        return next;
      });
      const roleNames = requirement.roles.map((entry) => entry.role.trim());
      const activeExtra = rows
        .map((row) => row.role.trim())
        .filter((role) => role && !roleNames.includes(role));
      setExtraRoles((previous) => {
        const merged = new Set([...previous, ...activeExtra, ...roleNames]);
        const activeSet = new Set(rows.map((row) => row.role.trim()));
        return Array.from(merged).filter((role) => activeSet.has(role) && !roleNames.includes(role));
      });
      setDraft(null);
      setResolveResult(null);
      setResolveError(null);
      toast.success(t(($) => $.requirement.rolesSaved));
      void reqQuery.refetch();
      void nominationsQuery.refetch();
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

  const discardDrafts = React.useCallback(() => {
    setDraft(null);
    setFormError(null);
    setSaveError(null);
    setStage("");
    setResolveRoleInput("");
    setExecutors([]);
    setResolveFieldError(null);
    setResolveError(null);
    setResolveResult(null);
  }, []);

  const rolesDraftDirty =
    dirty ||
    stage.trim() !== "" ||
    resolveRoleInput.trim() !== "" ||
    executors.length > 0;
  useRequirementDraftGuard("roles", {
    dirty: rolesDraftDirty,
    busy: saveNominations.isPending || resolveRole.isPending,
    discard: discardDrafts,
  });

  const backLink = (
    <AppLink href={p.collabRequirements()} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-4" />
      {t(($) => $.common.back)}
    </AppLink>
  );

  if (reqQuery.isLoading || (Boolean(requirement) && nominationsQuery.isLoading)) {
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

  if (nominationsQuery.error && nominationRoles.length > 0) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
        <CollabPageHeader title={t(($) => $.requirement.rolesTitle)} back={backLink} />
        <CollabErrorAlert
          error={nominationsQuery.error}
          onRetry={() => void nominationsQuery.refetch()}
        />
      </div>
    );
  }

  const saveConflict = collabErrorCode(saveError) === "REV_CONFLICT";
  const resolveErrorCode = collabErrorCode(resolveError);
  const blockedCode = normalizeResolveCode(resolveResult?.blocked_reason);
  // T-04a allow_basis is a machine flag (resolved|exempt|blocked), not a
  // human-readable reason. Only a readable exemption basis is displayed.
  const exemptBasis = resolveResult?.exempt_basis?.trim() || null;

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
            <Button type="button" variant="outline" onClick={addRow} disabled={saveNominations.isPending}>
              <Plus />
              {t(($) => $.requirement.addRole)}
            </Button>
            <Button
              type="button"
              onClick={() => void submitSave()}
              disabled={!dirty || saveNominations.isPending}
            >
              {saveNominations.isPending ? <CollabInlineSpinner /> : null}
              {saveNominations.isPending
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
                      <OpenCombobox
                        id={`collab-req-role-${row.key}`}
                        aria-label={t(($) => $.requirement.roleLabel)}
                        placeholder={t(($) => $.requirement.rolePlaceholder)}
                        value={row.role}
                        options={roleSuggestions}
                        disabled={saveNominations.isPending}
                        onChange={(next) =>
                          updateRow(row.key, {
                            role: typeof next === "string" ? next : next[0] ?? "",
                          })
                        }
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
                    {row.role.trim() && row.users.length === 0 ? (
                      <Badge variant="warning" className="mt-5">
                        {t(($) => $.requirement.unassigned)}
                      </Badge>
                    ) : null}
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => removeRow(row.key)}
                      disabled={saveNominations.isPending}
                      className="mt-5"
                    >
                      <Trash2 />
                      {t(($) => $.requirement.removeRole)}
                    </Button>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>{t(($) => $.requirement.peopleLabel)}</Label>
                    <CollabPersonMultiPicker
                      selected={row.users}
                      onChange={(next) => updateRow(row.key, { users: next })}
                      disabled={saveNominations.isPending}
                      ariaLabelPrefix={rowLabel}
                      tenantId={ctx.tenantId}
                      workspaceId={ctx.workspaceId}
                    />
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
                    setNominationOverrides({});
                    setDraft(null);
                    void reqQuery.refetch();
                    void nominationsQuery.refetch();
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
            <OpenCombobox
              id="collab-req-resolve-stage"
              aria-label={t(($) => $.requirement.stageLabel)}
              placeholder={t(($) => $.requirement.stagePlaceholder)}
              value={stage}
              options={stageSuggestions}
              onChange={(next) => {
                setStage(typeof next === "string" ? next : next[0] ?? "");
                setResolveFieldError(null);
              }}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-req-resolve-role">{t(($) => $.requirement.resolveRole)}</Label>
            <OpenCombobox
              id="collab-req-resolve-role"
              aria-label={t(($) => $.requirement.resolveRole)}
              placeholder={t(($) => $.requirement.rolePlaceholder)}
              value={resolveRoleInput}
              options={roleSuggestions}
              onChange={(next) => {
                setResolveRoleInput(typeof next === "string" ? next : next[0] ?? "");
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
            selected={executors}
            onChange={setExecutors}
            ariaLabelPrefix={t(($) => $.requirement.executorsLabel)}
            tenantId={ctx.tenantId}
            workspaceId={ctx.workspaceId}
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
