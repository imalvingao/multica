"use client";

import { useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  DEFAULT_ITERATION_DAYS,
  useCreateIteration,
  validateIterationForm,
  type FieldErrors,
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
import { FormErrorsSummary, FormField } from "./components/form";
import { RequirementIdsEditor } from "./components/requirement-ids-editor";
import { ScopeSelector } from "./components/scope-selector";

/**
 * Iteration create form (REQ P2-IV-01 / P2-IV-05). Scope must be explicitly
 * chosen; permission is enforced by the server and denied responses surface
 * through `ErrorAlert`.
 */
export function IterationCreatePage({
  paths: pathsProp,
  tenantId: tenantIdProp,
}: {
  paths?: CollabPaths;
  tenantId?: string;
} = {}) {
  const { t } = useT("collab_t07");
  const { push } = useNavigation();
  const ctx = useCollabPageContext(tenantIdProp, pathsProp);
  const [draft, setDraft] = useState<ScopeDraft | null>(null);
  const [name, setName] = useState("");
  const [goal, setGoal] = useState("");
  const [requirementIds, setRequirementIds] = useState<string[]>([]);
  const [startAtLocal, setStartAtLocal] = useState("");
  const [endAtLocal, setEndAtLocal] = useState("");
  const [errors, setErrors] = useState<FieldErrors>({});
  const create = useCreateIteration(ctx.tenantId);

  const effectiveDraft = draft ?? readExplicitScopeDraft(ctx) ?? emptyCreateScopeDraft(ctx);
  const scope = scopeDraftToScope(effectiveDraft);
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
    const result = validateIterationForm({
      scope,
      name,
      goal,
      requirementIds,
      startAtLocal,
      endAtLocal,
    });
    setErrors(result.errors);
    if (!result.input) return;
    try {
      const envelope = await create.mutateAsync(result.input);
      push(paths!.iterationDetail(envelope.data.id));
    } catch {
      // Mutation error is rendered from `create.error`.
    }
  }

  return (
    <CollabPageShell
      title={t(($) => $.iterations.create.title)}
      subtitle={t(($) => $.iterations.create.subtitle)}
      paths={paths}
      active="iterations"
    >
      <Card>
        <CardContent className="pt-4">
          <form className="flex flex-col gap-4" onSubmit={handleSubmit} noValidate>
            <ScopeSelector
              draft={effectiveDraft}
              onChange={setDraft}
              tenantId={ctx.tenantId}
              workspaces={ctx.workspaces}
              showCreateHint
            />
            {errors.scope ? (
              <p className="text-caption text-destructive" role="alert" data-testid="error-scope">
                {t(($) => $.scope.invalid)}
              </p>
            ) : null}

            <FormField
              id="iteration-name"
              label={t(($) => $.iterations.fields.name)}
              error={errors.name}
            >
              <Input
                id="iteration-name"
                value={name}
                aria-invalid={errors.name ? true : undefined}
                onChange={(event) => setName(event.target.value)}
              />
            </FormField>

            <FormField
              id="iteration-goal"
              label={t(($) => $.iterations.fields.goal)}
              error={errors.goal}
              hint={t(($) => $.iterations.goal_hint)}
            >
              <Textarea
                id="iteration-goal"
                value={goal}
                aria-invalid={errors.goal ? true : undefined}
                data-testid="iteration-goal-input"
                onChange={(event) => setGoal(event.target.value)}
              />
            </FormField>

            <RequirementIdsEditor
              rows={requirementIds}
              onChange={setRequirementIds}
              errors={errors}
              disabled={create.isPending}
              scope={scope}
            />

            <div className="grid gap-4 md:grid-cols-2">
              <FormField
                id="iteration-start-at"
                label={t(($) => $.iterations.fields.start_at)}
                error={errors.start_at}
              >
                <Input
                  id="iteration-start-at"
                  type="datetime-local"
                  value={startAtLocal}
                  aria-invalid={errors.start_at ? true : undefined}
                  onChange={(event) => setStartAtLocal(event.target.value)}
                />
              </FormField>
              <FormField
                id="iteration-end-at"
                label={t(($) => $.iterations.fields.end_at)}
                error={errors.end_at}
                hint={t(($) => $.iterations.default_end_hint, { count: DEFAULT_ITERATION_DAYS })}
              >
                <Input
                  id="iteration-end-at"
                  type="datetime-local"
                  value={endAtLocal}
                  aria-invalid={errors.end_at ? true : undefined}
                  onChange={(event) => setEndAtLocal(event.target.value)}
                />
              </FormField>
            </div>

            <FormErrorsSummary errors={errors} />
            <PermissionHint>{t(($) => $.permission.actions_hint)}</PermissionHint>
            {create.error ? <ErrorAlert error={create.error} /> : null}

            <div className="flex flex-wrap items-center gap-2">
              <Button type="submit" disabled={create.isPending} data-testid="submit-iteration">
                {t(($) => $.iterations.create.submit)}
              </Button>
              <Button type="button" variant="outline" onClick={() => push(paths!.iterations())}>
                {t(($) => $.common.cancel)}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </CollabPageShell>
  );
}
