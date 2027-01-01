"use client";

import * as React from "react";
import {
  QueryClientContext,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { AlertCircle, Save } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  normalizeSplitPolicyConfig,
  splitKeys,
  splitPolicyConfigsEqual,
  splitPolicyDevStatuses,
  splitPolicyEpicStates,
  splitPolicyQueryOptions,
  splitPolicyStoryStates,
  splitWorkspaceProfileMapping,
  validateSplitPolicyConfig,
  type SplitPolicyConfig,
  type SplitPolicyIssue,
  type SplitPolicyRecord,
} from "@multica/core/collab/split";
import { useCurrentWorkspace } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { CollabSection, NativeSelect, InlineSpinner } from "../t10/shared";
import { useSplitCacheContext, useSplitClient } from "./context";
import { splitErrorInfo } from "./messages";
import { splitStateLabel, type SplitTranslate } from "./labels";
import { kindLabel } from "./shared";

export interface SplitPolicyEditorProps {
  templateId: string;
  /** Template-declared custom story state slugs from `story_state_linkage`. */
  storyStateSlugs?: readonly string[];
  canUpdate: boolean;
  projectId?: string | null;
  className?: string;
  /** Override workspace settings (tests); defaults to the active workspace. */
  workspaceSettings?: Record<string, unknown> | null;
}

function newIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return `split-policy-${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

function clonePolicyConfig(config: SplitPolicyConfig): SplitPolicyConfig {
  return {
    enabled: config.enabled !== false,
    agents: {
      epic: config.agents?.epic ?? null,
      story: config.agents?.story ?? null,
      issue: config.agents?.issue ?? null,
    },
    story_to_epic: { ...(config.story_to_epic ?? {}) },
    epic_to_requirement: { ...(config.epic_to_requirement ?? {}) },
  };
}

function mappingLabel(t: SplitTranslate, mapping: SplitPolicyIssue["mapping"]): string {
  return mapping === "story_to_epic"
    ? t(($) => $.policy.mappingStoryToEpic)
    : t(($) => $.policy.mappingEpicToRequirement);
}

function issueMessage(t: SplitTranslate, issue: SplitPolicyIssue): string {
  const source = issue.source ? splitStateLabel(t, issue.source) : "—";
  switch (issue.code) {
    case "MISSING_MAPPING":
      return t(($) => $.policy.issueMissing, { source });
    case "INVALID_TARGET":
      return t(($) => $.policy.issueInvalidTarget, {
        source,
        target: splitStateLabel(t, issue.target),
      });
    default:
      return t(($) => $.policy.issueInvalidSlug, { source });
  }
}

/** Template split-policy configuration: enable switch, mapping validation and revisioned save. */
export function SplitPolicyEditor(props: SplitPolicyEditorProps) {
  const queryClient = React.useContext(QueryClientContext);
  if (!queryClient) return null;
  return <SplitPolicyEditorInner {...props} />;
}

function SplitPolicyEditorInner({
  templateId,
  storyStateSlugs = [],
  canUpdate,
  projectId = null,
  className,
  workspaceSettings,
}: SplitPolicyEditorProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const cacheCtx = useSplitCacheContext(projectId);
  const workspace = useCurrentWorkspace();
  const profileMapping = splitWorkspaceProfileMapping(
    workspaceSettings === undefined ? workspace?.settings : workspaceSettings,
  );

  const policyQuery = useQuery({
    ...splitPolicyQueryOptions(client, cacheCtx, templateId, { enabled: !!templateId }),
  });

  const enabledId = React.useId();
  const [record, setRecord] = React.useState<SplitPolicyRecord | null>(null);
  const [draft, setDraft] = React.useState<SplitPolicyConfig | null>(null);
  const [conflict, setConflict] = React.useState(false);
  const [saveError, setSaveError] = React.useState<unknown>(null);
  const [saved, setSaved] = React.useState(false);
  const loadedRef = React.useRef<{ templateId: string; rev: number } | null>(null);
  const idempotencyKeyRef = React.useRef<string | null>(null);

  React.useEffect(() => {
    const data = policyQuery.data;
    if (!data) return;
    const loaded = loadedRef.current;
    if (loaded && loaded.templateId === templateId && loaded.rev === data.rev) return;
    loadedRef.current = { templateId, rev: data.rev };
    setRecord(data);
    setDraft(clonePolicyConfig(data.config));
    setConflict(false);
    setSaveError(null);
    setSaved(false);
    idempotencyKeyRef.current = null;
  }, [policyQuery.data, templateId]);

  const mutation = useMutation({
    mutationFn: (input: {
      templateId: string;
      config: SplitPolicyConfig;
      rev: number | null;
      idempotencyKey: string;
    }) =>
      client.putPolicy(input.templateId, input.config, {
        rev: input.rev,
        idempotencyKey: input.idempotencyKey,
      }),
    onSuccess: (next, input) => {
      loadedRef.current = { templateId: input.templateId, rev: next.rev };
      setRecord(next);
      setDraft(clonePolicyConfig(next.config));
      setConflict(false);
      setSaveError(null);
      setSaved(true);
      idempotencyKeyRef.current = null;
      queryClient.setQueryData(
        splitKeys.policy(cacheCtx, input.templateId),
        next,
      );
    },
    onError: (err) => {
      const info = splitErrorInfo(err);
      if (info.code === "REV_CONFLICT" || info.status === 409) {
        setConflict(true);
        setSaveError(null);
        idempotencyKeyRef.current = null;
        return;
      }
      setSaveError(err);
      if (!info.retryable) idempotencyKeyRef.current = null;
    },
  });

  if (!templateId || policyQuery.isError || !record || !draft) return null;

  const storyStates = splitPolicyStoryStates(storyStateSlugs);
  const epicStates = splitPolicyEpicStates();
  const devStatuses = splitPolicyDevStatuses();
  const issues = validateSplitPolicyConfig(draft, { storyStates: storyStateSlugs });
  const dirty = !splitPolicyConfigsEqual(draft, record.config);
  const pending = mutation.isPending;
  const fieldsDisabled = !canUpdate || pending;

  function updateDraft(mutate: (next: SplitPolicyConfig) => void) {
    setDraft((current) => {
      if (!current) return current;
      const next = clonePolicyConfig(current);
      mutate(next);
      return next;
    });
    setSaved(false);
    setConflict(false);
    setSaveError(null);
    idempotencyKeyRef.current = null;
  }

  function reloadLatest() {
    setConflict(false);
    setSaveError(null);
    setSaved(false);
    void policyQuery.refetch();
  }

  function save() {
    if (!canUpdate || !draft || !record || issues.length > 0 || pending) return;
    if (!idempotencyKeyRef.current) idempotencyKeyRef.current = newIdempotencyKey();
    mutation.mutate({
      templateId,
      config: normalizeSplitPolicyConfig(draft),
      rev: record.rev,
      idempotencyKey: idempotencyKeyRef.current,
    });
  }

  function renderMapping(
    mapping: SplitPolicyIssue["mapping"],
    sources: readonly string[],
    targets: readonly string[],
    heading: string,
  ) {
    const values = draft![mapping];
    return (
      <div className="flex flex-col gap-2" data-testid={`split-policy-${mapping}`}>
        <h3 className="text-body font-medium">{heading}</h3>
        <div className="grid gap-2 md:grid-cols-2">
          {sources.map((source) => {
            const current = values?.[source] ?? "";
            const options = targets.includes(current) || !current ? targets : [...targets, current];
            const sourceLabel = splitStateLabel(t, source);
            const inputId = `split-policy-${mapping}-${source}`;
            const selectLabel = `${heading}: ${sourceLabel}`;
            return (
              <div key={source} className="flex flex-col gap-1">
                <Label htmlFor={inputId} className="text-caption text-muted-foreground">
                  {sourceLabel}
                </Label>
                <NativeSelect
                  id={inputId}
                  aria-label={selectLabel}
                  data-testid={`split-policy-target-${mapping}-${source}`}
                  value={current}
                  disabled={fieldsDisabled}
                  onChange={(event) =>
                    updateDraft((next) => {
                      next[mapping] = { ...(next[mapping] ?? {}), [source]: event.target.value };
                    })
                  }
                >
                  <option value="">{t(($) => $.policy.selectTarget)}</option>
                  {options.map((target) => (
                    <option key={target} value={target}>
                      {splitStateLabel(t, target)}
                    </option>
                  ))}
                </NativeSelect>
              </div>
            );
          })}
        </div>
      </div>
    );
  }

  function renderReadOnlyMappings() {
    const mapping = profileMapping;
    const layers: Array<"epic" | "story" | "issue"> = ["epic", "story", "issue"];
    return (
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-1" data-testid="split-policy-legacy-agents">
          <h3 className="text-body font-medium">{t(($) => $.policy.legacyAgents)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.policy.legacyAgentsHint)}
          </p>
          <ul className="flex flex-col gap-1 text-caption">
            {layers.map((kind) => (
              <li key={kind} data-testid={`split-policy-legacy-agent-${kind}`}>
                {kindLabel(t, kind)}: {draft!.agents?.[kind] || t(($) => $.policy.notSet)}
              </li>
            ))}
          </ul>
        </div>
        <div className="flex flex-col gap-1" data-testid="split-policy-profile-mapping">
          <h3 className="text-body font-medium">{t(($) => $.policy.profileMapping)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.policy.profileMappingHint)}
          </p>
          {!mapping ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.policy.profileMappingEmpty)}
            </p>
          ) : (
            <div className="flex flex-col gap-1 text-caption">
              <p data-testid="split-policy-profile-mapping-state">
                {mapping.enabled
                  ? t(($) => $.policy.profileMappingEnabled)
                  : t(($) => $.policy.profileMappingDisabled)}
              </p>
              <ul className="flex flex-col gap-1">
                {layers.map((kind) => (
                  <li key={kind} data-testid={`split-policy-default-profile-${kind}`}>
                    {kindLabel(t, kind)}: {mapping.defaultProfiles[kind] || t(($) => $.policy.notSet)}
                    {mapping.defaultAgents[kind] ? ` → ${mapping.defaultAgents[kind]}` : ""}
                  </li>
                ))}
              </ul>
              {mapping.bindings.length > 0 ? (
                <ul className="flex flex-col gap-1" data-testid="split-policy-profile-bindings">
                  {mapping.bindings.map((binding) => (
                    <li
                      key={`${binding.step}:${binding.profileId}:${binding.agentId}`}
                      data-testid={`split-policy-profile-binding-${binding.step}-${binding.profileId}`}
                    >
                      {binding.step} · {binding.profileId} → {binding.agentId}
                    </li>
                  ))}
                </ul>
              ) : null}
              {mapping.bannedAgents.length > 0 || mapping.bannedGroups.length > 0 ? (
                <p data-testid="split-policy-profile-bans">
                  {t(($) => $.policy.profileMappingBans, {
                    agents: mapping.bannedAgents.length,
                    groups: mapping.bannedGroups.length,
                  })}
                </p>
              ) : null}
            </div>
          )}
        </div>
      </div>
    );
  }

  return (
    <CollabSection
      title={t(($) => $.policy.title)}
      description={t(($) => $.policy.description)}
    >
      <div className={cn("flex flex-col gap-4", className)} data-testid="split-policy-editor">
        {conflict ? (
          <Alert variant="destructive" data-testid="split-policy-conflict">
            <AlertCircle />
            <AlertTitle>{t(($) => $.policy.conflict)}</AlertTitle>
            <AlertDescription>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={reloadLatest}
                disabled={policyQuery.isFetching}
              >
                {t(($) => $.policy.reload)}
              </Button>
            </AlertDescription>
          </Alert>
        ) : null}
        {saveError ? (
          <Alert variant="destructive" data-testid="split-policy-error">
            <AlertCircle />
            <AlertTitle>{t(($) => $.policy.saveError)}</AlertTitle>
            <AlertDescription>{splitErrorInfo(saveError).message}</AlertDescription>
          </Alert>
        ) : null}
        {saved ? (
          <p className="text-caption text-muted-foreground" role="status" data-testid="split-policy-saved">
            {t(($) => $.policy.saved)}
          </p>
        ) : null}

        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-2 text-body">
            <Switch
              id={enabledId}
              checked={draft.enabled}
              disabled={fieldsDisabled}
              aria-label={t(($) => $.policy.enabled)}
              data-testid="split-policy-enabled"
              onCheckedChange={(checked) =>
                updateDraft((next) => {
                  next.enabled = checked === true;
                })
              }
            />
            <Label htmlFor={enabledId}>{t(($) => $.policy.enabled)}</Label>
          </div>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.policy.enabledHint)}
          </p>
        </div>

        {renderReadOnlyMappings()}

        {renderMapping(
          "story_to_epic",
          storyStates,
          epicStates,
          t(($) => $.policy.storyToEpic),
        )}
        {renderMapping(
          "epic_to_requirement",
          epicStates,
          devStatuses,
          t(($) => $.policy.epicToRequirement),
        )}

        {issues.length > 0 ? (
          <Alert variant="destructive" data-testid="split-policy-issues">
            <AlertCircle />
            <AlertTitle>{t(($) => $.policy.invalidTitle)}</AlertTitle>
            <AlertDescription>
              <ul className="list-disc pl-4">
                {issues.map((issue) => (
                  <li key={`${issue.mapping}:${issue.source}:${issue.code}`}>
                    {mappingLabel(t, issue.mapping)} — {issueMessage(t, issue)}
                  </li>
                ))}
              </ul>
            </AlertDescription>
          </Alert>
        ) : null}

        <div className="flex flex-wrap items-center gap-3">
          {canUpdate ? (
            <Button
              type="button"
              onClick={save}
              disabled={pending || !dirty || issues.length > 0}
              data-testid="split-policy-save"
            >
              {pending ? <InlineSpinner /> : <Save className="size-4" />}
              {pending ? t(($) => $.policy.saving) : t(($) => $.policy.save)}
            </Button>
          ) : (
            <p className="text-caption text-muted-foreground" data-testid="split-policy-read-only">
              {t(($) => $.policy.readOnly)}
            </p>
          )}
        </div>
      </div>
    </CollabSection>
  );
}
