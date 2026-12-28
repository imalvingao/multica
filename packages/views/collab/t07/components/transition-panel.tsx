"use client";

import { useEffect, useState, type ReactNode } from "react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import type { TransitionOption } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import { ErrorAlert, PermissionHint } from "./common";

/**
 * Shared state-transition control for iterations and releases. Terminal
 * iteration states offer reopen targets that require a reason; the server
 * still validates the edge and permission (`422 INVALID_EDGE`, `403`).
 */
export function TransitionPanel<S extends string>({
  options,
  targetLabels,
  onApply,
  pending,
  error,
  reopenHint,
  guard,
}: {
  options: TransitionOption<S>[];
  targetLabels: (to: S) => string;
  onApply: (to: S, reason: string) => void;
  pending?: boolean;
  error?: unknown;
  reopenHint?: string;
  /** Optional target-specific notice; `blocked` disables submitting. */
  guard?: (to: S) => { content: ReactNode; blocked: boolean } | null;
}) {
  const { t } = useT("collab_t07");
  const [target, setTarget] = useState<string>(options[0]?.to ?? "");
  const [reason, setReason] = useState("");
  const [reasonError, setReasonError] = useState(false);

  useEffect(() => {
    if (!options.some((option) => option.to === target)) {
      setTarget(options[0]?.to ?? "");
    }
  }, [options, target]);

  if (options.length === 0) {
    return (
      <p className="text-caption text-muted-foreground" data-testid="transition-none">
        {t(($) => $.iterations.transitions.none)}
      </p>
    );
  }

  const selected = options.find((option) => option.to === target) ?? options[0];
  if (!selected) return null;
  const current = selected;
  const items = options.map((option) => ({ value: option.to, label: targetLabels(option.to) }));
  const guardState = guard?.(current.to) ?? null;

  function submit() {
    if (guardState?.blocked) return;
    if (current.requiresReason && !reason.trim()) {
      setReasonError(true);
      return;
    }
    setReasonError(false);
    onApply(current.to, reason.trim());
  }

  return (
    <div className="flex flex-col gap-3" data-testid="transition-panel">
      <div className="flex flex-col gap-1">
        <span className="text-caption text-muted-foreground">{t(($) => $.iterations.transitions.target)}</span>
        <Select
          items={items}
          value={current.to}
          onValueChange={(value) => {
            setTarget(String(value));
            setReasonError(false);
          }}
        >
          <SelectTrigger className="w-60" aria-label={t(($) => $.iterations.transitions.target)} data-testid="transition-target">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {items.map((item) => (
              <SelectItem key={item.value} value={item.value}>
                {item.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      <div className="flex flex-col gap-1">
        <span className="text-caption text-muted-foreground">
          {t(($) => $.iterations.transitions.reason)}
          {current.requiresReason ? " *" : ""}
        </span>
        <Textarea
          value={reason}
          aria-label={t(($) => $.iterations.transitions.reason)}
          placeholder={t(($) => $.iterations.transitions.reason_placeholder)}
          aria-invalid={reasonError ? true : undefined}
          data-testid="transition-reason"
          onChange={(event) => {
            setReason(event.target.value);
            if (event.target.value.trim()) setReasonError(false);
          }}
        />
        {reasonError ? (
          <p className="text-caption text-destructive" role="alert" data-testid="transition-reason-error">
            {t(($) => $.iterations.transitions.reason_required)}
          </p>
        ) : null}
      </div>

      {guardState?.content}
      {selected.kind === "reopen" && reopenHint ? <PermissionHint>{reopenHint}</PermissionHint> : null}
      {error ? <ErrorAlert error={error} /> : null}

      <div>
        <Button
          type="button"
          onClick={submit}
          disabled={pending || Boolean(guardState?.blocked)}
          data-testid="transition-submit"
        >
          {t(($) => $.iterations.transitions.submit)}
        </Button>
      </div>
    </div>
  );
}
