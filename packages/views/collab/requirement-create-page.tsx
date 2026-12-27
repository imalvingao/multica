"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertCircle, ArrowLeft } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { collabErrorInfo } from "@multica/core/collab/errors";
import { useCreateRequirement } from "@multica/core/collab/mutations";
import {
  collabTemplateOptions,
  collabTemplatesOptions,
} from "@multica/core/collab/queries";
import type {
  RequirementEnvelope,
  RequirementTemplate,
  TemplateField,
  TemplateRole,
} from "@multica/core/collab/schema";
import type {
  CollabScope,
  CreateRequirementInput,
  RoleAssignmentInput,
} from "@multica/core/collab/types";
import {
  isScopeValid,
  validateCreateRequirement,
  type ValidationIssueMap,
} from "@multica/core/collab/validation";
import { useT } from "../i18n";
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
  ScopeFields,
  useCollabErrorKey,
  useCollabErrorText,
  useCollabLinks,
  useCollabScopeContext,
  useCollabValidationText,
  useDefaultCollabScope,
} from "./shared";

export interface CollabRequirementCreatePageProps {
  initialScope?: CollabScope;
  onCreated?: (envelope: RequirementEnvelope) => void;
}

export function CollabRequirementCreatePage(props: CollabRequirementCreatePageProps) {
  if (props.initialScope) {
    return (
      <CollabRequirementCreateBody
        initialScope={props.initialScope}
        onCreated={props.onCreated}
      />
    );
  }
  return <AutoScopedCreatePage onCreated={props.onCreated} />;
}

function AutoScopedCreatePage({
  onCreated,
}: {
  onCreated?: (envelope: RequirementEnvelope) => void;
}) {
  const { t } = useT("collab");
  const scope = useDefaultCollabScope();
  if (!scope) {
    return (
      <CollabShell>
        <CollabPageHeader title={t(($) => $.create.title)} />
        <CollabEmpty
          title={t(($) => $.list.scopeMissingTitle)}
          description={t(($) => $.list.scopeMissingDesc)}
        />
      </CollabShell>
    );
  }
  return <CollabRequirementCreateBody initialScope={scope} onCreated={onCreated} />;
}

function isSelectField(type: string): boolean {
  return (
    type === "select" ||
    type === "enum" ||
    type === "radio" ||
    type === "single_select"
  );
}

function isTextareaField(type: string): boolean {
  return type === "textarea" || type === "long_text" || type === "text_long";
}

export function CollabRequirementCreateBody({
  initialScope,
  onCreated,
}: {
  initialScope: CollabScope;
  onCreated?: (envelope: RequirementEnvelope) => void;
}) {
  const { t } = useT("collab");
  const validationText = useCollabValidationText();
  const errorText = useCollabErrorText();
  const errorKey = useCollabErrorKey();
  const links = useCollabLinks();
  const create = useCreateRequirement();

  const [scope, setScope] = React.useState<CollabScope>(initialScope);
  const [templateId, setTemplateId] = React.useState("");
  const [type, setType] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [owner, setOwner] = React.useState("");
  const [priority, setPriority] = React.useState("");
  const [values, setValues] = React.useState<Record<string, string>>({});
  const [roleValues, setRoleValues] = React.useState<Record<string, string>>({});
  const [issues, setIssues] = React.useState<ValidationIssueMap>({});
  const [serverFieldErrors, setServerFieldErrors] = React.useState<Record<string, string>>({});
  const [submitError, setSubmitError] = React.useState<unknown>(null);
  const [created, setCreated] = React.useState<RequirementEnvelope | null>(null);

  const ctx = useCollabScopeContext(scope);
  const scopeValid = isScopeValid(scope);

  const templatesQuery = useQuery({
    ...collabTemplatesOptions({ scope, ctx }),
    enabled: scopeValid,
  });
  const templates = React.useMemo(
    () => templatesQuery.data?.items ?? [],
    [templatesQuery.data],
  );

  const templateQuery = useQuery({
    ...collabTemplateOptions(templateId, ctx),
    enabled: !!templateId,
  });

  const selectedListTemplate =
    templates.find((item) => item.id === templateId) ?? null;
  const detailTemplate = templateQuery.data?.data;
  const template: RequirementTemplate | null =
    detailTemplate &&
    (detailTemplate.id ||
      detailTemplate.fields.length > 0 ||
      detailTemplate.states.length > 0 ||
      detailTemplate.roles.length > 0 ||
      detailTemplate.edges.length > 0)
      ? detailTemplate
      : selectedListTemplate;

  React.useEffect(() => {
    if (template?.type) {
      setType((current) => (current ? current : template.type));
    }
  }, [template]);

  const dirty =
    !created &&
    (title.trim() !== "" ||
      owner.trim() !== "" ||
      priority.trim() !== "" ||
      type.trim() !== "" ||
      templateId !== "" ||
      Object.values(values).some((value) => value.trim() !== "") ||
      Object.values(roleValues).some((value) => value.trim() !== ""));

  React.useEffect(() => {
    if (!dirty) return;
    const handler = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", handler);
    return () => window.removeEventListener("beforeunload", handler);
  }, [dirty]);

  function clearField(field: string) {
    setIssues((current) => {
      if (!(field in current)) return current;
      const next = { ...current };
      delete next[field];
      return next;
    });
    setServerFieldErrors((current) => {
      if (!(field in current)) return current;
      const next = { ...current };
      delete next[field];
      return next;
    });
  }

  function errorFor(field: string): string | null {
    const reason = issues[field];
    if (reason) return validationText(reason);
    return serverFieldErrors[field] ?? null;
  }

  function selectTemplate(nextId: string) {
    const next = templates.find((item) => item.id === nextId);
    setTemplateId(nextId);
    setType(next?.type ?? "");
    setValues({});
    setRoleValues({});
    setIssues({});
    setServerFieldErrors({});
    setSubmitError(null);
  }

  function buildValues(): Record<string, unknown> {
    const out: Record<string, unknown> = {};
    for (const field of template?.fields ?? []) {
      const raw = values[field.key];
      if (raw === undefined || raw.trim() === "") continue;
      const trimmed = raw.trim();
      out[field.key] =
        field.type === "number" && Number.isFinite(Number(trimmed))
          ? Number(trimmed)
          : trimmed;
    }
    return out;
  }

  function buildRoles(): RoleAssignmentInput[] {
    const out: RoleAssignmentInput[] = [];
    for (const role of template?.roles ?? []) {
      const raw = (roleValues[role.role] ?? "").trim();
      if (!raw) continue;
      const parts = raw
        .split(",")
        .map((part) => part.trim())
        .filter(Boolean);
      if (parts.length > 1) out.push({ role: role.role, users: parts });
      else out.push({ role: role.role, user: raw });
    }
    return out;
  }

  function resetForm() {
    setTemplateId("");
    setType("");
    setTitle("");
    setOwner("");
    setPriority("");
    setValues({});
    setRoleValues({});
    setIssues({});
    setServerFieldErrors({});
    setSubmitError(null);
    setCreated(null);
  }

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    if (create.isPending) return;
    const input: CreateRequirementInput = {
      scope,
      type,
      title,
      owner,
      priority,
      values: buildValues(),
      roles: buildRoles(),
    };
    const nextIssues = validateCreateRequirement(input, template);
    setIssues(nextIssues);
    setServerFieldErrors({});
    setSubmitError(null);
    if (Object.keys(nextIssues).length > 0) return;

    try {
      const result = await create.mutateAsync({
        input,
        tenantId: scope.tenant_id || null,
      });
      setCreated(result);
      onCreated?.(result);
    } catch (err) {
      const info = collabErrorInfo(err);
      const key = errorKey(err);
      if (key === "errors.duplicateTitle") {
        setServerFieldErrors({ title: errorText(err) });
        setSubmitError(null);
        return;
      }
      if (info.code === "INVALID_FIELD" && info.field) {
        let field: string | null = null;
        if (["title", "owner", "priority", "type"].includes(info.field)) {
          field = info.field;
        } else if (info.field.startsWith("values.")) {
          field = `fields.${info.field.slice("values.".length)}`;
        }
        if (field) {
          setServerFieldErrors({ [field]: errorText(err) });
          setSubmitError(null);
          return;
        }
      }
      setSubmitError(err);
    }
  }

  if (created) {
    const requirement = created.data;
    return (
      <CollabShell>
        <CollabPageHeader
          title={t(($) => $.create.successTitle)}
          subtitle={requirement.title}
          back={
            <CollabLink href={links.list} className="inline-flex items-center gap-1 hover:underline">
              <ArrowLeft className="size-3.5" />
              {t(($) => $.common.backToList)}
            </CollabLink>
          }
        />
        <CollabSection title={t(($) => $.create.successSection)}>
          <div className="flex flex-col gap-3">
            <p className="text-body">{t(($) => $.create.successDesc)}</p>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-body text-muted-foreground">
                {t(($) => $.create.startState)}
              </span>
              <RequirementStateBadge state={requirement.state} />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                render={<CollabLink href={links.detail(requirement.id)} />}
                nativeButton={false}
              >
                {t(($) => $.create.viewDetail)}
              </Button>
              <Button type="button" variant="outline" onClick={resetForm}>
                {t(($) => $.create.createAnother)}
              </Button>
            </div>
          </div>
        </CollabSection>
      </CollabShell>
    );
  }

  const pending = create.isPending;

  return (
    <CollabShell>
      <CollabPageHeader
        title={t(($) => $.create.title)}
        subtitle={t(($) => $.create.subtitle)}
        back={
          <CollabLink
            href={links.list}
            className="inline-flex items-center gap-1 hover:underline"
            onClick={(event) => {
              if (
                dirty &&
                typeof window.confirm === "function" &&
                !window.confirm(t(($) => $.create.confirmLeave))
              ) {
                event.preventDefault();
              }
            }}
          >
            <ArrowLeft className="size-3.5" />
            {t(($) => $.common.backToList)}
          </CollabLink>
        }
      />

      {submitError ? <CollabErrorNotice error={submitError} /> : null}

      <form className="flex flex-col gap-6" onSubmit={handleSubmit} noValidate>
        <CollabSection title={t(($) => $.create.scopeSection)}>
          <ScopeFields
            value={scope}
            onChange={(next) => {
              setScope(next);
              setIssues({});
              setServerFieldErrors({});
              setSubmitError(null);
            }}
            issues={issues}
            disabled={pending}
            idPrefix="collab-create-scope"
          />
        </CollabSection>

        {!scopeValid ? (
          <CollabEmpty
            title={t(($) => $.list.scopeInvalidTitle)}
            description={t(($) => $.list.scopeInvalidDesc)}
          />
        ) : templatesQuery.isLoading ? (
          <CollabLoadingBlock />
        ) : templatesQuery.isError ? (
          <CollabErrorNotice
            error={templatesQuery.error}
            onRetry={() => void templatesQuery.refetch()}
          />
        ) : templates.length === 0 ? (
          <CollabEmpty
            title={t(($) => $.create.noTemplatesTitle)}
            description={t(($) => $.create.noTemplatesDesc)}
          />
        ) : (
          <>
            <CollabSection title={t(($) => $.create.templateSection)}>
              <div className="flex flex-col gap-3">
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="collab-create-template">
                    {t(($) => $.create.template)}
                    <span aria-hidden="true" className="text-destructive">
                      *
                    </span>
                  </Label>
                  <NativeSelect
                    id="collab-create-template"
                    value={templateId}
                    disabled={pending}
                    aria-invalid={issues.template ? true : undefined}
                    onChange={(event) => selectTemplate(event.target.value)}
                  >
                    <option value="">
                      {t(($) => $.create.templatePlaceholder)}
                    </option>
                    {templates.map((item) => (
                      <option key={item.id} value={item.id}>
                        {item.name || item.type || item.id}
                      </option>
                    ))}
                  </NativeSelect>
                  <FieldError message={errorFor("template")} />
                  {template?.description ? (
                    <p className="text-caption text-muted-foreground">
                      {template.description}
                    </p>
                  ) : null}
                  {!templateId ? (
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.create.selectTemplateHint)}
                    </p>
                  ) : null}
                </div>
              </div>
            </CollabSection>

            {templateId ? (
              <>
                <CollabSection title={t(($) => $.create.basicSection)}>
                  <div className="grid gap-3 md:grid-cols-2">
                    <div className="flex flex-col gap-1.5 md:col-span-2">
                      <Label htmlFor="collab-create-title">
                        {t(($) => $.create.titleField)}
                        <span aria-hidden="true" className="text-destructive">
                          *
                        </span>
                      </Label>
                      <Input
                        id="collab-create-title"
                        value={title}
                        disabled={pending}
                        aria-invalid={errorFor("title") ? true : undefined}
                        onChange={(event) => {
                          setTitle(event.target.value);
                          clearField("title");
                        }}
                      />
                      <FieldError message={errorFor("title")} />
                    </div>
                    <div className="flex flex-col gap-1.5">
                      <Label htmlFor="collab-create-type">
                        {t(($) => $.create.typeField)}
                        <span aria-hidden="true" className="text-destructive">
                          *
                        </span>
                      </Label>
                      <Input
                        id="collab-create-type"
                        value={type}
                        disabled={pending}
                        aria-invalid={errorFor("type") ? true : undefined}
                        onChange={(event) => {
                          setType(event.target.value);
                          clearField("type");
                        }}
                      />
                      <FieldError message={errorFor("type")} />
                    </div>
                    <div className="flex flex-col gap-1.5">
                      <Label htmlFor="collab-create-priority">
                        {t(($) => $.create.priorityField)}
                        <span aria-hidden="true" className="text-destructive">
                          *
                        </span>
                      </Label>
                      <Input
                        id="collab-create-priority"
                        value={priority}
                        disabled={pending}
                        aria-invalid={errorFor("priority") ? true : undefined}
                        onChange={(event) => {
                          setPriority(event.target.value);
                          clearField("priority");
                        }}
                      />
                      <FieldError message={errorFor("priority")} />
                    </div>
                    <div className="flex flex-col gap-1.5 md:col-span-2">
                      <Label htmlFor="collab-create-owner">
                        {t(($) => $.create.ownerField)}
                        <span aria-hidden="true" className="text-destructive">
                          *
                        </span>
                      </Label>
                      <Input
                        id="collab-create-owner"
                        value={owner}
                        disabled={pending}
                        aria-invalid={errorFor("owner") ? true : undefined}
                        onChange={(event) => {
                          setOwner(event.target.value);
                          clearField("owner");
                        }}
                      />
                      <FieldError message={errorFor("owner")} />
                    </div>
                  </div>
                </CollabSection>

                {(template?.fields.length ?? 0) > 0 ? (
                  <CollabSection title={t(($) => $.create.fieldsSection)}>
                    <div className="grid gap-3 md:grid-cols-2">
                      {template!.fields.map((field: TemplateField) => {
                        const fieldKey = `fields.${field.key}`;
                        const inputId = `collab-create-field-${field.key}`;
                        const value = values[field.key] ?? "";
                        const error = errorFor(fieldKey);
                        return (
                          <div
                            key={field.key}
                            className={
                              isTextareaField(field.type)
                                ? "flex flex-col gap-1.5 md:col-span-2"
                                : "flex flex-col gap-1.5"
                            }
                          >
                            <Label htmlFor={inputId}>
                              {field.label || field.key}
                              {field.required ? (
                                <span aria-hidden="true" className="text-destructive">
                                  *
                                </span>
                              ) : null}
                            </Label>
                            {isSelectField(field.type) && field.options.length > 0 ? (
                              <NativeSelect
                                id={inputId}
                                value={value}
                                disabled={pending}
                                aria-invalid={error ? true : undefined}
                                onChange={(event) => {
                                  setValues((current) => ({
                                    ...current,
                                    [field.key]: event.target.value,
                                  }));
                                  clearField(fieldKey);
                                }}
                              >
                                <option value="">{t(($) => $.common.selectPlaceholder)}</option>
                                {field.options.map((option) => (
                                  <option key={option.value} value={option.value}>
                                    {option.label || option.value}
                                  </option>
                                ))}
                              </NativeSelect>
                            ) : isTextareaField(field.type) ? (
                              <Textarea
                                id={inputId}
                                value={value}
                                disabled={pending}
                                aria-invalid={error ? true : undefined}
                                onChange={(event) => {
                                  setValues((current) => ({
                                    ...current,
                                    [field.key]: event.target.value,
                                  }));
                                  clearField(fieldKey);
                                }}
                              />
                            ) : (
                              <Input
                                id={inputId}
                                value={value}
                                disabled={pending}
                                inputMode={field.type === "number" ? "decimal" : undefined}
                                aria-invalid={error ? true : undefined}
                                onChange={(event) => {
                                  setValues((current) => ({
                                    ...current,
                                    [field.key]: event.target.value,
                                  }));
                                  clearField(fieldKey);
                                }}
                              />
                            )}
                            <FieldError message={error} />
                          </div>
                        );
                      })}
                    </div>
                  </CollabSection>
                ) : null}

                {(template?.roles.length ?? 0) > 0 ? (
                  <CollabSection
                    title={t(($) => $.create.rolesSection)}
                    description={t(($) => $.create.rolesHint)}
                  >
                    <div className="grid gap-3 md:grid-cols-2">
                      {template!.roles.map((role: TemplateRole) => {
                        const roleKey = `roles.${role.role}`;
                        const inputId = `collab-create-role-${role.role}`;
                        const error = errorFor(roleKey);
                        return (
                          <div key={role.role} className="flex flex-col gap-1.5">
                            <Label htmlFor={inputId}>
                              {role.label || role.role}
                              {role.required ? (
                                <span aria-hidden="true" className="text-destructive">
                                  *
                                </span>
                              ) : null}
                            </Label>
                            <Input
                              id={inputId}
                              value={roleValues[role.role] ?? ""}
                              disabled={pending}
                              placeholder={t(($) => $.create.assigneePlaceholder)}
                              aria-invalid={error ? true : undefined}
                              onChange={(event) => {
                                setRoleValues((current) => ({
                                  ...current,
                                  [role.role]: event.target.value,
                                }));
                                clearField(roleKey);
                              }}
                            />
                            <FieldError message={error} />
                          </div>
                        );
                      })}
                    </div>
                  </CollabSection>
                ) : null}
              </>
            ) : (
              <Alert>
                <AlertCircle />
                <AlertTitle>{t(($) => $.create.templateRequiredTitle)}</AlertTitle>
                <AlertDescription>{t(($) => $.create.selectTemplateHint)}</AlertDescription>
              </Alert>
            )}
          </>
        )}

        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={pending}
            render={<CollabLink href={links.list} />}
            nativeButton={false}
            onClick={(event) => {
              if (
                dirty &&
                typeof window.confirm === "function" &&
                !window.confirm(t(($) => $.create.confirmLeave))
              ) {
                event.preventDefault();
              }
            }}
          >
            {t(($) => $.common.cancel)}
          </Button>
          <Button type="submit" disabled={pending || !scopeValid}>
            {pending ? <InlineSpinner /> : null}
            {pending ? t(($) => $.create.submitting) : t(($) => $.create.submit)}
          </Button>
        </div>
      </form>
    </CollabShell>
  );
}
