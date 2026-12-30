"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Plus } from "@multica/ui/icons";
import { toast } from "sonner";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { collabReviewsOptions, type ReviewResultInput } from "@multica/core/collab/t03";
import { useT } from "../../i18n";
import { useRequirementDraftGuard } from "../requirement-draft-guard";
import { useCollabClient, useCollabQueryContext, useInvalidateCollab } from "./context";
import {
  CollabErrorAlert,
  EmptyBlock,
  ErrorBlock,
  LoadingBlock,
  ReviewResultBadge,
  actorName,
  formatDateTime,
} from "./shared";

const REVIEW_RESULTS = ["passed", "returned", "rejected"] as const;

export function CreateReviewDialog({
  requirementId,
  requirementRev,
  open,
  onOpenChange,
  onReload,
}: {
  requirementId: string;
  requirementRev: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onReload?: () => void;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const invalidate = useInvalidateCollab();
  const [currentRev, setCurrentRev] = useState(requirementRev);
  const [result, setResult] = useState<ReviewResultInput>("passed");
  const [opinion, setOpinion] = useState("");
  const [touched, setTouched] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (open) setCurrentRev(requirementRev);
  }, [open, requirementRev]);

  const mutation = useMutation({
    mutationFn: (input: { result: ReviewResultInput; opinion: string }) =>
      client.createReview(requirementId, input, { ifMatch: currentRev }),
  });

  const opinionMissing = touched && !opinion.trim();
  const close = () => {
    setResult("passed");
    setOpinion("");
    setTouched(false);
    setError(null);
    onOpenChange(false);
  };

  useRequirementDraftGuard(
    "workbench",
    {
      dirty: opinion.trim() !== "" || result !== "passed",
      busy: mutation.isPending,
      discard: close,
    },
    "review",
  );

  const handleSubmit = async () => {
    setTouched(true);
    if (!opinion.trim() || !result) return;
    setError(null);
    try {
      await mutation.mutateAsync({ result, opinion: opinion.trim() });
      toast.success(t(($) => $.toast.review_created));
      close();
      await invalidate();
    } catch (err) {
      setError(err);
    }
  };

  const handleReload = async () => {
    setError(null);
    try {
      const latest = (await client.getRequirement(requirementId)).data;
      setCurrentRev(latest.rev);
      toast.success(t(($) => $.toast.latest_loaded));
      await invalidate();
      onReload?.();
    } catch (err) {
      setError(err);
    }
  };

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
          <DialogTitle>{t(($) => $.reviews.dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.reviews.dialog_description)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-review-result">{t(($) => $.reviews.result)}</Label>
            <Select
              items={REVIEW_RESULTS.map((item) => ({
                value: item,
                label: t(($) => $.review_result[item]),
              }))}
              value={result}
              onValueChange={(value) => setResult(String(value ?? "passed") as ReviewResultInput)}
            >
              <SelectTrigger id="collab-review-result">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {REVIEW_RESULTS.map((item) => (
                  <SelectItem key={item} value={item}>
                    {t(($) => $.review_result[item])}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-review-opinion">{t(($) => $.reviews.opinion)}</Label>
            <Textarea
              id="collab-review-opinion"
              value={opinion}
              onChange={(event) => setOpinion(event.target.value)}
              placeholder={t(($) => $.reviews.opinion_placeholder)}
              rows={4}
              aria-invalid={opinionMissing ? true : undefined}
            />
            {opinionMissing ? (
              <p className="text-caption text-destructive" role="alert">
                {t(($) => $.reviews.opinion_required)}
              </p>
            ) : null}
          </div>
          <CollabErrorAlert error={error} onReload={() => void handleReload()} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close} disabled={mutation.isPending}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void handleSubmit()}
            disabled={mutation.isPending}
          >
            {mutation.isPending ? t(($) => $.common.saving) : t(($) => $.common.submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ReviewsPanel({
  requirementId,
  requirementRev,
}: {
  requirementId: string;
  requirementRev: number;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const invalidate = useInvalidateCollab();
  const [open, setOpen] = useState(false);
  const query = useQuery(collabReviewsOptions(client, ctx, requirementId));

  const reviews = query.data ?? [];
  const latest = reviews[reviews.length - 1];
  const hintKey =
    latest?.result === "passed"
      ? "passed_hint"
      : latest?.result === "returned"
        ? "returned_hint"
        : latest?.result === "rejected"
          ? "rejected_hint"
          : null;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-title-sm font-medium">{t(($) => $.reviews.title)}</h2>
          <p className="text-caption text-muted-foreground">{t(($) => $.reviews.subtitle)}</p>
        </div>
        <Button type="button" size="sm" onClick={() => setOpen(true)}>
          <Plus />
          {t(($) => $.reviews.create)}
        </Button>
      </div>

      {hintKey ? (
        <Alert>
          <AlertDescription>
            {hintKey === "passed_hint"
              ? t(($) => $.reviews.passed_hint)
              : hintKey === "returned_hint"
                ? t(($) => $.reviews.returned_hint)
                : t(($) => $.reviews.rejected_hint)}
          </AlertDescription>
        </Alert>
      ) : null}

      {query.isLoading ? (
        <LoadingBlock />
      ) : query.error ? (
        <ErrorBlock error={query.error} onRetry={() => void query.refetch()} />
      ) : reviews.length === 0 ? (
        <EmptyBlock title={t(($) => $.reviews.empty)} />
      ) : (
        <ul className="flex flex-col gap-3">
          {reviews.map((review) => (
            <li key={review.id} className="rounded-lg border p-3">
              <div className="flex flex-wrap items-center gap-2">
                <ReviewResultBadge result={review.result} />
                <span className="text-caption text-muted-foreground">
                  {actorName(review.reviewer_name, review.reviewer_id, t(($) => $.common.unknown_actor))}
                </span>
                <span className="text-caption text-muted-foreground">
                  {formatDateTime(review.created_at)}
                </span>
              </div>
              <p className="mt-2 whitespace-pre-wrap text-body">{review.opinion}</p>
            </li>
          ))}
        </ul>
      )}

      <CreateReviewDialog
        requirementId={requirementId}
        requirementRev={requirementRev}
        open={open}
        onOpenChange={setOpen}
        onReload={() => void invalidate()}
      />
    </div>
  );
}
