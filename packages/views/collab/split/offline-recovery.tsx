"use client";

import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  compareSplitOfflineDraft,
  diffOfflineDraftNodes,
  type SplitBatch,
  type SplitOfflineDraft,
} from "@multica/core/collab/split";
import { formatSplitTime, useSplitT } from "./shared";

export interface SplitOfflineBannerProps {
  draft: SplitOfflineDraft;
  batch: SplitBatch;
  retrying?: boolean;
  onRestore: () => void;
  onRetry: () => void;
  onDiscard: () => void;
}

/**
 * Per-batch offline recovery banner. Shows when the save failed offline,
 * whether the local draft sits on a stale server revision, which nodes differ,
 * and offers restore / retry (same Idempotency-Key) / discard.
 */
export function SplitOfflineBanner({
  draft,
  batch,
  retrying = false,
  onRestore,
  onRetry,
  onDiscard,
}: SplitOfflineBannerProps) {
  const t = useSplitT();
  const conflict = compareSplitOfflineDraft(draft, batch);
  const changed = diffOfflineDraftNodes(draft.nodes, batch.nodes);

  return (
    <Alert data-testid="split-offline-banner" role="status">
      <AlertTitle>{t(($) => $.offline.title)}</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        <span>
          {t(($) => $.offline.saved)} -{" "}
          {t(($) => $.offline.saved_at, { time: formatSplitTime(draft.savedAt) })}
        </span>
        {conflict.stale ? (
          <span className="text-destructive" data-testid="split-offline-stale">
            {t(($) => $.offline.stale, { serverRev: conflict.serverRev })}
          </span>
        ) : null}
        {changed.length > 0 ? (
          <span data-testid="split-offline-changed">
            {t(($) => $.offline.changed, {
              titles: changed
                .map((item) => item.title.trim() || item.local_id)
                .join(", "),
            })}
          </span>
        ) : null}
        <span className="text-muted-foreground">{t(($) => $.offline.reconnect_hint)}</span>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={retrying}
            onClick={onRestore}
            data-testid="split-offline-restore"
          >
            {t(($) => $.offline.restore)}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={retrying}
            onClick={onRetry}
            data-testid="split-offline-retry"
          >
            {retrying ? t(($) => $.offline.retrying) : t(($) => $.offline.retry)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={retrying}
            onClick={onDiscard}
            data-testid="split-offline-discard"
          >
            {t(($) => $.offline.discard)}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}

/** Small notice that a restored offline draft is now in the editor. */
export function SplitOfflineRestoredNotice({ visible }: { visible: boolean }) {
  const t = useSplitT();
  if (!visible) return null;
  return (
    <p className="text-caption text-muted-foreground" role="status" data-testid="split-offline-restored">
      {t(($) => $.offline.restored)}
    </p>
  );
}

/** Small notice that a discarded offline draft was cleared. */
export function SplitOfflineDiscardedNotice({ visible }: { visible: boolean }) {
  const t = useSplitT();
  if (!visible) return null;
  return (
    <p className="text-caption text-muted-foreground" role="status" data-testid="split-offline-discarded">
      {t(($) => $.offline.discarded)}
    </p>
  );
}
