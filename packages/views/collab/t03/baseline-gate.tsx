"use client";

import { Check, Lock } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { deriveBaselineGate, type Baseline } from "@multica/core/collab/t03";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { useCollabPaths } from "./context";

export type GateEntry = "create_story" | "create_issue" | "link_existing" | "dispatch" | "sync";

const GATE_ENTRIES: GateEntry[] = ["create_story", "create_issue", "link_existing", "dispatch", "sync"];
const LATER_SLICE_ENTRIES = new Set<GateEntry>(["link_existing", "dispatch", "sync"]);

export function BaselineGatePanel({
  baselines,
  onEntry,
}: {
  baselines: Baseline[];
  onEntry?: (entry: GateEntry, baseline: Baseline | null) => void;
}) {
  const { t } = useT("collab_t03");
  const wsPaths = useCollabPaths();
  const { push } = useNavigation();
  const gate = deriveBaselineGate(baselines);
  const current = gate.current;

  const handleEntry = (entry: GateEntry) => {
    if (gate.blocked || LATER_SLICE_ENTRIES.has(entry)) return;
    if (onEntry) {
      onEntry(entry, current);
      return;
    }
    if ((entry === "create_story" || entry === "create_issue") && wsPaths) {
      push(wsPaths.issues());
    }
  };

  if (gate.blocked) {
    return (
      <section
        data-testid="baseline-gate"
        data-gate="blocked"
        className="rounded-lg border p-4"
        aria-label={t(($) => $.gate.title)}
      >
        <div className="flex flex-wrap items-center gap-2">
          <Lock className="size-4" />
          <h2 className="text-title-sm font-medium">{t(($) => $.gate.blocked_title)}</h2>
          <Badge variant="destructive">{t(($) => $.gate.blocked_badge)}</Badge>
        </div>
        <p className="mt-2 text-body text-muted-foreground">{t(($) => $.gate.blocked_description)}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          {GATE_ENTRIES.map((entry) => (
            <div key={entry} className="flex flex-col gap-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled
                aria-disabled="true"
                data-entry={entry}
                title={t(($) => $.gate.requires_baseline)}
              >
                {t(($) => $.gate.entries[entry])}
              </Button>
              <span className="text-caption text-muted-foreground">
                {t(($) => $.gate.requires_baseline)}
              </span>
            </div>
          ))}
        </div>
      </section>
    );
  }

  return (
    <section
      data-testid="baseline-gate"
      data-gate="open"
      className="rounded-lg border p-4"
      aria-label={t(($) => $.gate.title)}
    >
      <div className="flex flex-wrap items-center gap-2">
        <Check className="size-4" />
        <h2 className="text-title-sm font-medium">{t(($) => $.gate.allowed_title)}</h2>
        <Badge variant="success">{t(($) => $.gate.open_badge)}</Badge>
      </div>
      <Alert className="mt-3">
        <AlertDescription>
          {current
            ? t(($) => $.gate.allowed_description, { no: current.no })
            : t(($) => $.gate.allowed_description, { no: "" })}
        </AlertDescription>
      </Alert>
      <p className="mt-2 text-body font-medium" data-testid="baseline-reference">
        {current ? t(($) => $.gate.reference, { no: current.no }) : null}
      </p>
      <div className="mt-3 flex flex-wrap gap-2">
        {GATE_ENTRIES.map((entry) => {
          const later = LATER_SLICE_ENTRIES.has(entry);
          return (
            <div key={entry} className="flex flex-col gap-1">
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-entry={entry}
                disabled={later}
                aria-disabled={later ? "true" : undefined}
                title={later ? t(($) => $.gate.later_slice) : undefined}
                onClick={() => handleEntry(entry)}
              >
                {t(($) => $.gate.entries[entry])}
              </Button>
              {later ? (
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.gate.later_slice)}
                </span>
              ) : null}
            </div>
          );
        })}
      </div>
    </section>
  );
}
