"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  RELEASE_KINDS,
  defaultMustMerge,
  releaseParentOptionsOptions,
  useCreateRelease,
  validateReleaseForm,
  type FieldErrors,
  type ReleaseContentRow,
  type ReleaseKind,
} from "@multica/core/collab/t07";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import type { CollabPaths } from "./paths";
import {
  emptyCreateScopeDraft,
  readExplicitScopeDraft,
  scopeDraftToScope,
  useCollabPageContext,
  type ScopeDraft,
} from "./context";
import { CollabPageShell, ErrorAlert, PermissionHint } from "./components/common";
import { ContentRefsEditor } from "./components/content-refs-editor";
import { FormErrorsSummary, FormField } from "./components/form";
import { releaseOptionLabel } from "./components/release-parent";
import { ScopeSelector } from "./components/scope-selector";

/**
 * Release create form (REQ P2-IV-02 / P2-IV-05). Creates master data with
 * explicit scope, kind-dependent parent requirement, and content references.
 */
export function ReleaseCreatePage({
  paths: pathsProp,
  tenantId: tenantIdProp,
}: {
  paths?: CollabPaths;
  tenantId?: string;
} = {}) {
  const { t } = useT("collab_t07");
  const { push } = useNavigation();
  const ctx = useCollabPageContext(tenantIdProp, pathsProp);
  const [scopeDraft, setScopeDraft] = useState<ScopeDraft | null>(null);
  const [number, setNumber] = useState("");
  const [name, setName] = useState("");
  const [kind, setKind] = useState<ReleaseKind>("major");
  const [parent, setParent] = useState("");
  const [main, setMain] = useState("main");
  const [target, setTarget] = useState("");
  const [mustMerge, setMustMerge] = useState(defaultMustMerge("major"));
  const [content, setContent] = useState<ReleaseContentRow[]>([]);
  const [errors, setErrors] = useState<FieldErrors>({});
  const create = useCreateRelease(ctx.tenantId);

  const effectiveDraft = scopeDraft ?? readExplicitScopeDraft(ctx) ?? emptyCreateScopeDraft(ctx);
  const scope = scopeDraftToScope(effectiveDraft);
  // Parent candidates follow the selected creation scope because the release
  // list endpoint filters by exact scope.
  const { data: parentPage, isLoading: parentsLoading } = useQuery(
    releaseParentOptionsOptions(ctx.tenantId, scope),
  );
  const parentOptions = parentPage?.items ?? [];
  const parentItems = [
    { value: "__none__", label: t(($) => $.releases.parent_none) },
    ...parentOptions.map((item) => ({ value: item.id, label: releaseOptionLabel(item) })),
  ];
  const kindItems = RELEASE_KINDS.map((value) => ({
    value,
    label:
      value === "major"
        ? t(($) => $.releases.kind.major)
        : value === "patch"
          ? t(($) => $.releases.kind.patch)
          : t(($) => $.releases.kind.temp),
  }));

  const paths = ctx.paths;

  if (!paths) {
    return (
      <div className="mx-auto w-full max-w-6xl px-4 py-6">
        <p className="text-body text-muted-foreground">{t(($) => $.shell.workspace_only)}</p>
      </div>
    );
  }

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    const result = validateReleaseForm({
      scope,
      number,
      name,
      kind,
      parent,
      main,
      target,
      mustMerge,
      content,
    });
    setErrors(result.errors);
    if (!result.input) return;
    try {
      const envelope = await create.mutateAsync(result.input);
      push(paths!.releaseDetail(envelope.data.id));
    } catch {
      // Mutation error is rendered from `create.error`.
    }
  }

  return (
    <CollabPageShell
      title={t(($) => $.releases.create.title)}
      subtitle={t(($) => $.releases.create.subtitle)}
      paths={paths}
      active="releases"
    >
      <Card>
        <CardContent className="pt-4">
          <form className="flex flex-col gap-4" onSubmit={handleSubmit} noValidate>
            <ScopeSelector
              draft={effectiveDraft}
              onChange={(next) => {
                setScopeDraft(next);
                setParent("");
              }}
              tenantId={ctx.tenantId}
              workspaces={ctx.workspaces}
              showCreateHint
            />
            {errors.scope ? (
              <p className="text-caption text-destructive" role="alert" data-testid="error-scope">
                {t(($) => $.scope.invalid)}
              </p>
            ) : null}

            <div className="grid gap-4 md:grid-cols-2">
              <FormField
                id="release-number"
                label={t(($) => $.releases.fields.number)}
                error={errors.number}
              >
                <Input
                  id="release-number"
                  value={number}
                  aria-invalid={errors.number ? true : undefined}
                  onChange={(event) => setNumber(event.target.value)}
                />
              </FormField>

              <FormField
                id="release-name"
                label={t(($) => $.releases.fields.name)}
                error={errors.name}
                hint={t(($) => $.releases.name_hint)}
              >
                <Input
                  id="release-name"
                  value={name}
                  aria-invalid={errors.name ? true : undefined}
                  onChange={(event) => setName(event.target.value)}
                />
              </FormField>

              <FormField id="release-kind" label={t(($) => $.releases.fields.kind)} error={errors.kind}>
                <Select
                  items={kindItems}
                  value={kind}
                  onValueChange={(value) => {
                    const next = String(value) as ReleaseKind;
                    setKind(next);
                    setMustMerge(defaultMustMerge(next));
                  }}
                >
                  <SelectTrigger
                    id="release-kind"
                    className="w-full"
                    aria-label={t(($) => $.releases.fields.kind)}
                    data-testid="release-kind-select"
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
              </FormField>

              <FormField
                id="release-parent"
                label={t(($) => $.releases.fields.parent)}
                error={errors.parent}
                hint={t(($) => $.releases.parent_hint)}
              >
                <Select
                  items={parentItems}
                  value={parent || "__none__"}
                  disabled={!scope || parentsLoading}
                  onValueChange={(value) => {
                    const next = String(value ?? "__none__");
                    setParent(next === "__none__" ? "" : next);
                  }}
                >
                  <SelectTrigger
                    id="release-parent"
                    className="w-full"
                    aria-label={t(($) => $.releases.fields.parent)}
                    data-testid="release-parent-select"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {parentItems.map((item) => (
                      <SelectItem key={item.value} value={item.value}>
                        {item.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </FormField>

              <div className="flex flex-col gap-1.5">
                <div className="flex items-center gap-2">
                  <Switch
                    id="release-must-merge"
                    checked={mustMerge}
                    onCheckedChange={(checked) => setMustMerge(Boolean(checked))}
                    aria-label={t(($) => $.releases.fields.must_merge)}
                  />
                  <Label htmlFor="release-must-merge">{t(($) => $.releases.fields.must_merge)}</Label>
                </div>
                <p className="text-caption text-muted-foreground">{t(($) => $.releases.must_merge_hint)}</p>
              </div>

              <FormField
                id="release-main"
                label={t(($) => $.releases.fields.main)}
                error={errors.main}
              >
                <Input
                  id="release-main"
                  value={main}
                  aria-invalid={errors.main ? true : undefined}
                  onChange={(event) => setMain(event.target.value)}
                />
              </FormField>
              <FormField
                id="release-target"
                label={t(($) => $.releases.fields.target)}
                error={errors.target}
              >
                <Input
                  id="release-target"
                  value={target}
                  aria-invalid={errors.target ? true : undefined}
                  onChange={(event) => setTarget(event.target.value)}
                />
              </FormField>
            </div>

            <ContentRefsEditor
              rows={content}
              onChange={setContent}
              errors={errors}
              disabled={create.isPending}
            />

            <FormErrorsSummary errors={errors} />
            <PermissionHint>{t(($) => $.permission.actions_hint)}</PermissionHint>
            {create.error ? <ErrorAlert error={create.error} /> : null}

            <div className="flex flex-wrap items-center gap-2">
              <Button type="submit" disabled={create.isPending} data-testid="submit-release">
                {t(($) => $.releases.create.submit)}
              </Button>
              <Button type="button" variant="outline" onClick={() => push(paths!.releases())}>
                {t(($) => $.common.cancel)}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </CollabPageShell>
  );
}
