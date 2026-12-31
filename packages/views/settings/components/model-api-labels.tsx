"use client";

import { useT } from "../../i18n";

/** Localized label for a split step code (`epic` / `story` / `issue`). */
export function StepLabel({ step }: { step: string }) {
  const { t } = useT("settings");
  switch (step) {
    case "epic":
      return <>{t(($) => $.model_api.steps.epic)}</>;
    case "story":
      return <>{t(($) => $.model_api.steps.story)}</>;
    case "issue":
      return <>{t(($) => $.model_api.steps.issue)}</>;
    default:
      return <>{step}</>;
  }
}
