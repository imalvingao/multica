"use client";

import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "@multica/ui/icons";
import { toast } from "sonner";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  canAct,
  collabBaselinesOptions,
  collabRequirementOptions,
  deriveBaselineGate,
  type CollabRequirement,
} from "@multica/core/collab";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { useCollabClient, useCollabPaths, useCollabQueryContext, useInvalidateCollab } from "./context";
import { BaselineGatePanel } from "./baseline-gate";
import { BaselinesPanel } from "./baseline-section";
import { ChangesPanel } from "./change-section";
import { HistoryPanel } from "./history-section";
import { ReviewsPanel } from "./reviews-section";
import {
  CollabErrorAlert,
  ErrorBlock,
  LoadingBlock,
  RequirementStateBadge,
  actorName,
  useCollabLabel,
} from "./shared";

const CLOSED_STATES = new Set(["closed", "suspended"]);

function isReopenTransition(fromState: string, to: string): boolean {
  return CLOSED_STATES.has(fromState) && !CLOSED_STATES.has(to);
}

function TransitionDialog({
  requirement,
  to,
  open,
  onOpenChange,
}: {
  requirement: CollabRequirement;
  to: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [comment, setComment] = useState("");
  const [error, setError] = useState<unknown>(null);

  const mutation = useMutation({
    mutationFn: () =>
      client.transitionRequirement(
        requirement.id,
        { to, ...(comment.trim() ? { comment: comment.trim() } : {}) },
        { ifMatch: requirement.rev },
      ),
  });

  const reopen = isReopenTransition(requirement.state, to);

  const close = () => {
    setComment("");
    setError(null);
    onOpenChange(false);
  };

  const handleSubmit = async () => {
    setError(null);
    try {
      await mutation.mutateAsync();
      toast.success(t(($) => $.toast.transitioned));
      close();
      await invalidate();
    } catch (err) {
      setError(err);
    }
  };

  const stateLabel = label(`states.${to}`) === `states.${to}` ? to : label(`states.${to}`);

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && mutation.isPending) return;
        if (!next) close();
        else onOpenChange(true);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.workbench.transition_dialog_title)}</DialogTitle>
          <DialogDescription>
            {t(($) => $.workbench.transition_generic, { state: stateLabel })}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          {reopen ? (
            <Alert>
              <AlertDescription>{t(($) => $.workbench.reopen_requires_permission)}</AlertDescription>
            </Alert>
          ) : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-transition-comment">{t(($) => $.workbench.transition_comment)}</Label>
            <Textarea
              id="collab-transition-comment"
              value={comment}
              onChange={(event) => setComment(event.target.value)}
              placeholder={t(($) => $.workbench.transition_comment_placeholder)}
              rows={3}
            />
          </div>
          <CollabErrorAlert error={error} onReload={() => setError(null)} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button type="button" onClick={() => void handleSubmit()} disabled={mutation.isPending}>
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.workbench.transition_confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function RequirementLifecycle({
  requirement,
}: {
  requirement: CollabRequirement;
}) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  const [pendingTo, setPendingTo] = useState<string | null>(null);
  const transitions = requirement.allowed_transitions ?? [];
  const canTransition = canAct(requirement.allowed_actions, "transition");
  const canReopen = canAct(requirement.allowed_actions, "requirement.reopen");

  const visible = transitions.filter((to) => {
    if (!canTransition) return false;
    if (isReopenTransition(requirement.state, to) && !canReopen) return false;
    return true;
  });

  const buttonLabel = (to: string) => {
    if (isReopenTransition(requirement.state, to)) return t(($) => $.workbench.transition_reopen);
    if (to === "closed") return t(($) => $.workbench.transition_close);
    if (to === "suspended") return t(($) => $.workbench.transition_suspend);
    const stateLabel = label(`states.${to}`) === `states.${to}` ? to : label(`states.${to}`);
    return t(($) => $.workbench.transition_generic, { state: stateLabel });
  };

  return (
    <section className="rounded-lg border p-4" aria-label={t(($) => $.workbench.lifecycle_title)}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-title-sm font-medium">{t(($) => $.workbench.lifecycle_title)}</h2>
        <RequirementStateBadge state={requirement.state} />
      </div>
      <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.workbench.lifecycle_hint)}</p>
      {CLOSED_STATES.has(requirement.state) ? (
        <p className="mt-2 text-caption text-muted-foreground">
          {t(($) => $.workbench.reopen_requires_permission)}
        </p>
      ) : null}
      {visible.length === 0 ? (
        <p className="mt-2 text-caption text-muted-foreground">{t(($) => $.workbench.no_transitions)}</p>
      ) : (
        <div className="mt-3 flex flex-wrap gap-2" role="group">
          {visible.map((to) => (
            <Button
              key={to}
              type="button"
              variant="outline"
              size="sm"
              data-transition-to={to}
              onClick={() => setPendingTo(to)}
            >
              {buttonLabel(to)}
            </Button>
          ))}
        </div>
      )}
      {pendingTo ? (
        <TransitionDialog
          requirement={requirement}
          to={pendingTo}
          open
          onOpenChange={(open) => {
            if (!open) setPendingTo(null);
          }}
        />
      ) : null}
    </section>
  );
}

export function RequirementWorkbench({
  requirementId,
  initialTab = "reviews",
}: {
  requirementId: string;
  initialTab?: string;
}) {
  const { t } = useT("collab");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const wsPaths = useCollabPaths();
  const [tab, setTab] = useState(initialTab);
  const requirementQuery = useQuery(collabRequirementOptions(client, ctx, requirementId));
  const baselinesQuery = useQuery(collabBaselinesOptions(client, ctx, requirementId));

  const requirement = requirementQuery.data;
  const baselines = useMemo(() => baselinesQuery.data ?? [], [baselinesQuery.data]);
  const gate = deriveBaselineGate(baselines);

  if (requirementQuery.isLoading) {
    return <LoadingBlock />;
  }

  if (requirementQuery.error || !requirement) {
    return (
      <div className="flex flex-col gap-4">
        <div>
          {wsPaths ? (
            <Button
              variant="outline"
              size="sm"
              nativeButton={false}
              render={<AppLink href={wsPaths.collab()} />}
            >
              <ArrowLeft />
              {t(($) => $.common.back)}
            </Button>
          ) : null}
        </div>
        <ErrorBlock
          error={requirementQuery.error}
          onRetry={() => void requirementQuery.refetch()}
        />
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-2">
          {wsPaths ? (
            <AppLink
              href={wsPaths.collab()}
              className="inline-flex items-center gap-1 text-caption text-muted-foreground underline underline-offset-4"
            >
              <ArrowLeft className="size-3" />
              {t(($) => $.title)}
            </AppLink>
          ) : null}
          <h1 className="text-title-lg font-medium">{requirement.title || requirement.id}</h1>
          <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
            <span>{requirement.id}</span>
            <RequirementStateBadge state={requirement.state} />
            {requirement.priority ? <span>{requirement.priority}</span> : null}
            {requirement.owner ? (
              <span>
                {t(($) => $.common.by, {
                  name: actorName(requirement.owner, requirement.owner, t(($) => $.common.unknown_actor)),
                })}
              </span>
            ) : null}
            <span>{t(($) => $.common.rev, { rev: requirement.rev })}</span>
          </div>
        </div>
        <div className="rounded-lg border px-3 py-2 text-caption">
          <div className="text-muted-foreground">{t(($) => $.workbench.baseline_summary)}</div>
          <div className="mt-1 font-medium" data-testid="current-baseline">
            {gate.current
              ? t(($) => $.workbench.current_baseline, { no: gate.current.no })
              : t(($) => $.workbench.no_baseline)}
          </div>
        </div>
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <RequirementLifecycle requirement={requirement} />
        <div className="flex flex-col gap-2">
          {baselinesQuery.error ? (
            <CollabErrorAlert error={baselinesQuery.error} onReload={() => void baselinesQuery.refetch()} />
          ) : baselinesQuery.isLoading ? (
            <LoadingBlock />
          ) : (
            <BaselineGatePanel baselines={baselines} />
          )}
        </div>
      </div>

      <Tabs value={tab} onValueChange={(value) => setTab(String(value ?? "reviews"))}>
        <TabsList>
          <TabsTrigger value="reviews">{t(($) => $.workbench.tabs.reviews)}</TabsTrigger>
          <TabsTrigger value="baselines">{t(($) => $.workbench.tabs.baselines)}</TabsTrigger>
          <TabsTrigger value="changes">{t(($) => $.workbench.tabs.changes)}</TabsTrigger>
          <TabsTrigger value="history">{t(($) => $.workbench.tabs.history)}</TabsTrigger>
        </TabsList>
        <TabsContent value="reviews" className="mt-4">
          <ReviewsPanel requirementId={requirement.id} requirementRev={requirement.rev} />
        </TabsContent>
        <TabsContent value="baselines" className="mt-4">
          <BaselinesPanel requirementId={requirement.id} requirementTitle={requirement.title} />
        </TabsContent>
        <TabsContent value="changes" className="mt-4">
          <ChangesPanel requirementId={requirement.id} requirementTitle={requirement.title} />
        </TabsContent>
        <TabsContent value="history" className="mt-4">
          <HistoryPanel requirementId={requirement.id} />
        </TabsContent>
      </Tabs>
    </div>
  );
}
