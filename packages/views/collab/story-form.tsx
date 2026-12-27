"use client";

import * as React from "react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  formatSolutionRefLines,
  parseCustomFields,
  parseSolutionRefLines,
  storyOwner,
  type Receiver,
  type ReceiverKind,
  type Story,
  type StoryType,
} from "@multica/core/collab/schema";
import { useT } from "../i18n";
import { CollabErrorNotice, InlineSpinner } from "./shared";

export interface StoryFormPayload {
  title: string;
  description: string;
  type: StoryType;
  epic: string;
  owner: Receiver;
  solution_refs: string[];
  criteria: string[];
  custom: Record<string, unknown>;
  state?: string;
  progress?: number;
}

function initialCustom(story: Story | null | undefined): string {
  if (!story || Object.keys(story.custom).length === 0) return "";
  try {
    return JSON.stringify(story.custom, null, 2);
  } catch {
    return "";
  }
}

export function StoryFormDialog({
  open,
  onOpenChange,
  story,
  pending,
  error,
  onReload,
  onSubmit,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  story?: Story | null;
  pending: boolean;
  error?: unknown;
  onReload?: () => void;
  onSubmit: (payload: StoryFormPayload) => void;
}) {
  const { t } = useT("collab");
  const editing = !!story;
  const [title, setTitle] = React.useState("");
  const [description, setDescription] = React.useState("");
  const [type, setType] = React.useState<StoryType>("user_story");
  const [epic, setEpic] = React.useState("");
  const [ownerKind, setOwnerKind] = React.useState<ReceiverKind>("user");
  const [ownerId, setOwnerId] = React.useState("");
  const [solutionRefs, setSolutionRefs] = React.useState("");
  const [criteria, setCriteria] = React.useState("");
  const [custom, setCustom] = React.useState("");
  const [state, setState] = React.useState("");
  const [progress, setProgress] = React.useState("");
  const [formError, setFormError] = React.useState<string | null>(null);
  const fieldId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    const owner = story ? storyOwner(story) : null;
    setTitle(story?.title ?? "");
    setDescription(story?.description ?? "");
    setType(story?.type === "enabler_story" ? "enabler_story" : "user_story");
    setEpic(story?.epic || story?.epic_id || "");
    setOwnerKind(owner?.kind === "agent" ? "agent" : "user");
    setOwnerId(owner?.id ?? "");
    setSolutionRefs(story ? formatSolutionRefLines(story.solution_refs) : "");
    setCriteria(story ? story.criteria.join("\n") : "");
    setCustom(initialCustom(story));
    setState(story?.state ?? "");
    setProgress(story ? String(story.progress ?? 0) : "0");
    setFormError(null);
  }, [open, story]);

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (editing) {
      if (!title.trim() || !ownerId.trim()) {
        setFormError(t(($) => $.form.requiredEdit));
        return;
      }
    } else if (!title.trim() || !epic.trim() || !ownerId.trim()) {
      setFormError(t(($) => $.form.required));
      return;
    }
    const trimmedProgress = progress.trim();
    let parsedProgress: number | undefined;
    if (trimmedProgress !== "") {
      const value = Number(trimmedProgress);
      if (!Number.isInteger(value) || value < 0 || value > 100) {
        setFormError(t(($) => $.form.invalidProgress));
        return;
      }
      parsedProgress = value;
    }
    const parsedCustom = parseCustomFields(custom);
    if ("error" in parsedCustom) {
      setFormError(t(($) => $.form.invalidCustom));
      return;
    }
    setFormError(null);
    const payload: StoryFormPayload = {
      title: title.trim(),
      description: description.trim(),
      type,
      epic: epic.trim(),
      owner: { kind: ownerKind, id: ownerId.trim() },
      solution_refs: parseSolutionRefLines(solutionRefs),
      criteria: criteria
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter((line) => line.length > 0),
      custom: parsedCustom.value,
    };
    if (state.trim()) payload.state = state.trim();
    if (parsedProgress != null) payload.progress = parsedProgress;
    onSubmit(payload);
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {editing ? t(($) => $.form.editTitle) : t(($) => $.form.createTitle)}
          </DialogTitle>
          <DialogDescription>
            {editing ? t(($) => $.form.editDesc) : t(($) => $.form.createDesc)}
          </DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
          {error ? <CollabErrorNotice error={error} onRetry={onReload} /> : null}
          {formError ? <p className="text-caption text-destructive" role="alert">{formError}</p> : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-title`}>{t(($) => $.form.title)}</Label>
            <Input
              id={`${fieldId}-title`}
              value={title}
              onChange={(event) => setTitle(event.target.value)}
              placeholder={t(($) => $.form.titlePlaceholder)}
              disabled={pending}
              required
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-description`}>{t(($) => $.form.description)}</Label>
            <Textarea
              id={`${fieldId}-description`}
              value={description}
              onChange={(event) => setDescription(event.target.value)}
              placeholder={t(($) => $.form.descriptionPlaceholder)}
              disabled={pending}
              rows={3}
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-type`}>{t(($) => $.form.type)}</Label>
              <Select
                items={[
                  { value: "user_story", label: t(($) => $.storyType.user_story) },
                  { value: "enabler_story", label: t(($) => $.storyType.enabler_story) },
                ]}
                value={type}
                onValueChange={(value) =>
                  setType(String(value) === "enabler_story" ? "enabler_story" : "user_story")
                }
                disabled={pending}
              >
                <SelectTrigger id={`${fieldId}-type`} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="user_story">{t(($) => $.storyType.user_story)}</SelectItem>
                  <SelectItem value="enabler_story">{t(($) => $.storyType.enabler_story)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-epic`}>{t(($) => $.form.epic)}</Label>
              <Input
                id={`${fieldId}-epic`}
                value={epic}
                onChange={(event) => setEpic(event.target.value)}
                placeholder={t(($) => $.form.epicPlaceholder)}
                disabled={pending || editing}
                readOnly={editing}
                required
              />
              {editing ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.form.epicImmutable)}
                </p>
              ) : null}
            </div>
          </div>
          <div className="grid gap-3 sm:grid-cols-[10rem_1fr]">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-owner-kind`}>{t(($) => $.form.ownerKind)}</Label>
              <Select
                items={[
                  { value: "user", label: t(($) => $.ownerKind.user) },
                  { value: "agent", label: t(($) => $.ownerKind.agent) },
                ]}
                value={ownerKind}
                onValueChange={(value) =>
                  setOwnerKind(String(value) === "agent" ? "agent" : "user")
                }
                disabled={pending}
              >
                <SelectTrigger id={`${fieldId}-owner-kind`} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="user">{t(($) => $.ownerKind.user)}</SelectItem>
                  <SelectItem value="agent">{t(($) => $.ownerKind.agent)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-owner-id`}>{t(($) => $.form.ownerId)}</Label>
              <Input
                id={`${fieldId}-owner-id`}
                value={ownerId}
                onChange={(event) => setOwnerId(event.target.value)}
                placeholder={t(($) => $.form.ownerIdPlaceholder)}
                disabled={pending}
                required
              />
            </div>
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-state`}>{t(($) => $.form.state)}</Label>
              <Input
                id={`${fieldId}-state`}
                value={state}
                onChange={(event) => setState(event.target.value)}
                placeholder={t(($) => $.form.statePlaceholder)}
                disabled={pending}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-progress`}>{t(($) => $.form.progress)}</Label>
              <Input
                id={`${fieldId}-progress`}
                value={progress}
                onChange={(event) => setProgress(event.target.value)}
                inputMode="numeric"
                disabled={pending}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-solution-refs`}>{t(($) => $.form.solutionRefs)}</Label>
            <Textarea
              id={`${fieldId}-solution-refs`}
              value={solutionRefs}
              onChange={(event) => setSolutionRefs(event.target.value)}
              placeholder={t(($) => $.form.solutionRefsPlaceholder)}
              disabled={pending}
              rows={2}
            />
            <p className="text-caption text-muted-foreground">{t(($) => $.form.solutionRefsHint)}</p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-criteria`}>{t(($) => $.form.criteria)}</Label>
            <Textarea
              id={`${fieldId}-criteria`}
              value={criteria}
              onChange={(event) => setCriteria(event.target.value)}
              disabled={pending}
              rows={3}
            />
            <p className="text-caption text-muted-foreground">{t(($) => $.form.criteriaHint)}</p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-custom`}>{t(($) => $.form.custom)}</Label>
            <Textarea
              id={`${fieldId}-custom`}
              value={custom}
              onChange={(event) => setCustom(event.target.value)}
              placeholder={t(($) => $.form.customPlaceholder)}
              disabled={pending}
              rows={2}
            />
            <p className="text-caption text-muted-foreground">{t(($) => $.form.customHint)}</p>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={pending}
            >
              {t(($) => $.common.cancel)}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? <InlineSpinner /> : null}
              {pending
                ? editing
                  ? t(($) => $.actions.saving)
                  : t(($) => $.actions.creating)
                : editing
                  ? t(($) => $.actions.save)
                  : t(($) => $.actions.create)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
