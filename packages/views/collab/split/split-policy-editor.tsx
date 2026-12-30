"use client";

import * as React from "react";
import { QueryClientContext, useQuery, useQueryClient } from "@tanstack/react-query";
import { Loader2, RefreshCw, Save } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Switch } from "@multica/ui/components/ui/switch";
import { createIdempotencyKey } from "@multica/core/collab/t08/api";
import {
  splitKeys,
  splitPolicyQueryOptions,
  type SplitErrorInfo,
  type SplitPolicyConfig,
  type SplitPolicyRecord,
} from "@multica/core/collab/split";
import { useWorkspaceSlug } from "@multica/core/paths";
import { agentListOptions } from "@multica/core/workspace/queries";
import { useT } from "../../i18n";
import { useSplitCacheContext, useSplitClient, useSplitWorkspaceId } from "./context";
import { splitErrorMessage, splitErrorInfo } from "./messages";
import { NativeSelect } from "./native-select";

export interface SplitPolicyEditorProps {
  templateId: string;
  readOnly?: boolean;
  className?: string;
}

function cloneConfig(config: SplitPolicyConfig): SplitPolicyConfig {
  return {
    enabled: !!config.enabled,
    agents: {
      epic: config.agents?.epic ?? null,
      story: config.agents?.story ?? null,
      issue: config.agents?.issue ?? null,
    },
    story_to_epic: { ...(config.story_to_epic ?? {}) },
    epic_to_requirement: { ...(config.epic_to_requirement ?? {}) },
  };
}

type PolicyStep = "epic" | "story" | "issue";

/**
 * Template split policy section: enables splitting for the template, selects
 * default step agents, and maps story/epic statuses onto the parent workflow.
 */
export function SplitPolicyEditor(props: SplitPolicyEditorProps) {
  const queryClient = React.useContext(QueryClientContext);
  const slug = useWorkspaceSlug();
  if (!queryClient || !slug) return null;
  return <SplitPolicyEditorInner {...props} />;
}

function SplitPolicyEditorInner({ templateId, readOnly = false, className }: SplitPolicyEditorProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const wsId = useSplitWorkspaceId();
  const cacheCtx = useSplitCacheContext(null);
  const [draft, setDraft] = React.useState<SplitPolicyConfig | null>(null);
  const [base, setBase] = React.useState<SplitPolicyConfig | null>(null);
  const [rev, setRev] = React.useState<number | null>(null);
  const loadedRevRef = React.useRef<number | null>(null);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<SplitErrorInfo | null>(null);
  const [savedFlag, setSavedFlag] = React.useState(false);

  const policyQuery = useQuery({
    ...splitPolicyQueryOptions(client, cacheCtx, templateId),
    enabled: !!templateId && !!cacheCtx.workspaceId,
  });

  const agentsQuery = useQuery({
    ...agentListOptions(wsId),
    enabled: !!templateId && wsId.length > 0,
  });
  const agents = React.useMemo(
    () => (agentsQuery.data ?? []).filter((agent) => !agent.archived_at),
    [agentsQuery.data],
  );

  const loadRecord = React.useCallback((record: SplitPolicyRecord) => {
    const config = cloneConfig(record.config);
    setDraft(config);
    setBase(config);
    setRev(record.rev);
    loadedRevRef.current = record.rev;
  }, []);

  React.useEffect(() => {
    const data = policyQuery.data;
    if (!data) return;
    if (loadedRevRef.current === data.rev && draft !== null) return;
    loadRecord(data);
  }, [policyQuery.data, draft, loadRecord]);

  if (!templateId || !cacheCtx.workspaceId) return null;

  if (policyQuery.isLoading) {
    return (
      <Card className={className} data-testid="split-policy-editor">
        <CardContent className="flex flex-col gap-2 pt-4">
          <Skeleton className="h-6 w-48" />
          <Skeleton className="h-24 w-full" />
        </CardContent>
      </Card>
    );
  }

  if (policyQuery.isError) {
    const info = splitErrorInfo(policyQuery.error);
    if (info.status === 404 || info.code === "NOT_FOUND") return null;
    return (
      <Card className={className} data-testid="split-policy-editor">
        <CardContent className="pt-4">
          <Alert variant="destructive">
            <AlertTitle>{t(($) => $.policy.loadError)}</AlertTitle>
            <AlertDescription className="flex flex-col gap-2">
              <span>{splitErrorMessage(t, info)}</span>
              <div>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => void policyQuery.refetch()}
                  data-testid="split-policy-retry"
                >
                  <RefreshCw className="size-3.5" />
                  {t(($) => $.panel.retry)}
                </Button>
              </div>
            </AlertDescription>
          </Alert>
        </CardContent>
      </Card>
    );
  }

  if (!draft || !base) return null;

  const dirty = JSON.stringify(draft) !== JSON.stringify(base);
  const disabled = readOnly || saving;

  const patch = (mutate: (next: SplitPolicyConfig) => void) => {
    setSavedFlag(false);
    setDraft((prev) => {
      if (!prev) return prev;
      const next = cloneConfig(prev);
      mutate(next);
      return next;
    });
  };

  const handleSave = async () => {
    if (!draft || saving || readOnly) return;
    setSaving(true);
    setError(null);
    setSavedFlag(false);
    try {
      const saved = await client.putPolicy(templateId, draft, {
        rev,
        idempotencyKey: createIdempotencyKey(),
      });
      queryClient.setQueryData(splitKeys.policy(cacheCtx, templateId), saved);
      loadRecord(saved);
      setSavedFlag(true);
      await queryClient.invalidateQueries({ queryKey: splitKeys.all(cacheCtx) });
    } catch (err) {
      setError(splitErrorInfo(err));
    } finally {
      setSaving(false);
    }
  };

  const handleReload = async () => {
    setError(null);
    const res = await policyQuery.refetch();
    if (res.error) {
      setError(splitErrorInfo(res.error));
      return;
    }
    if (res.data) loadRecord(res.data);
  };

  const agentOptions = (current: string | null) => (
    <>
      <option value="">{t(($) => $.policy.noAgent)}</option>
      {current && !agents.some((agent) => agent.id === current) ? (
        <option value={current}>{current}</option>
      ) : null}
      {agents.map((agent) => (
        <option key={agent.id} value={agent.id}>
          {agent.name}
        </option>
      ))}
    </>
  );

  const renderMapping = (
    field: "story_to_epic" | "epic_to_requirement",
    titleKey: "storyToEpic" | "epicToRequirement",
  ) => {
    const entries = Object.entries(draft[field]);
    return (
      <div className="flex flex-col gap-1.5">
        <Label>{t(($) => $.policy[titleKey])}</Label>
        {entries.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.policy.noMappings)}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {entries.map(([key, value]) => (
              <div key={key} className="flex items-center gap-2">
                <span className="w-40 shrink-0 truncate text-caption text-muted-foreground">
                  {key}
                </span>
                <Input
                  aria-label={`${field} ${key}`}
                  data-testid={`split-policy-map-${field}-${key}`}
                  value={value}
                  disabled={disabled}
                  onChange={(event) =>
                    patch((next) => {
                      next[field][key] = event.target.value;
                    })
                  }
                />
              </div>
            ))}
          </div>
        )}
      </div>
    );
  };

  return (
    <Card className={className} data-testid="split-policy-editor">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center justify-between gap-2 text-body">
          <span>{t(($) => $.policy.title)}</span>
          {readOnly ? (
            <span className="text-caption text-muted-foreground" data-testid="split-policy-readonly">
              {t(($) => $.policy.readOnly)}
            </span>
          ) : null}
        </CardTitle>
        <p className="text-caption text-muted-foreground">{t(($) => $.policy.desc)}</p>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {error ? (
          <Alert variant="destructive" data-testid="split-policy-error">
            <AlertTitle>{t(($) => $.errors.title)}</AlertTitle>
            <AlertDescription className="flex flex-col gap-2">
              <span>{splitErrorMessage(t, error)}</span>
              {error.code === "REV_CONFLICT" || error.code === "KEY_REUSED" ? (
                <div>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void handleReload()}
                    data-testid="split-policy-reload"
                  >
                    <RefreshCw className="size-3.5" />
                    {t(($) => $.errors.reloadLatest)}
                  </Button>
                </div>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        <div className="flex items-start justify-between gap-3">
          <div className="flex flex-col gap-0.5">
            <Label htmlFor="split-policy-enabled">{t(($) => $.policy.enabled)}</Label>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.policy.enabledDesc)}
            </p>
          </div>
          <Switch
            id="split-policy-enabled"
            data-testid="split-policy-enabled"
            checked={draft.enabled}
            disabled={disabled}
            onCheckedChange={(checked) =>
              patch((next) => {
                next.enabled = checked === true;
              })
            }
          />
        </div>

        <div className="flex flex-col gap-2">
          <Label>{t(($) => $.policy.agentsTitle)}</Label>
          <div className="grid gap-3 sm:grid-cols-3">
            {(["epic", "story", "issue"] as PolicyStep[]).map((step) => (
              <div key={step} className="flex flex-col gap-1.5">
                <Label htmlFor={`split-policy-agent-${step}`}>
                  {t(($) =>
                    step === "epic"
                      ? $.policy.stepEpic
                      : step === "story"
                        ? $.policy.stepStory
                        : $.policy.stepIssue,
                  )}
                </Label>
                <NativeSelect
                  id={`split-policy-agent-${step}`}
                  data-testid={`split-policy-agent-${step}`}
                  value={draft.agents[step] ?? ""}
                  disabled={disabled}
                  onChange={(event) =>
                    patch((next) => {
                      next.agents[step] = event.target.value || null;
                    })
                  }
                >
                  {agentOptions(draft.agents[step])}
                </NativeSelect>
              </div>
            ))}
          </div>
        </div>

        {renderMapping("story_to_epic", "storyToEpic")}
        {renderMapping("epic_to_requirement", "epicToRequirement")}

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-3">
          <span className="mr-auto text-caption text-muted-foreground" data-testid="split-policy-state">
            {savedFlag && !dirty
              ? t(($) => $.policy.saved)
              : dirty
                ? t(($) => $.policy.dirty)
                : t(($) => $.policy.unchanged)}
          </span>
          {!readOnly ? (
            <Button
              type="button"
              size="sm"
              onClick={() => void handleSave()}
              disabled={!dirty || saving}
              data-testid="split-policy-save"
            >
              {saving ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <Save className="size-3.5" />
              )}
              {saving ? t(($) => $.policy.saving) : t(($) => $.policy.save)}
            </Button>
          ) : null}
        </div>
      </CardContent>
    </Card>
  );
}
