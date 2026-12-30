"use client";

import { createContext, use } from "react";

/**
 * True while an enclosing surface already renders its own compact nav
 * trigger, so page headers inside it must not add a second one.
 */
export const CollapsedNavTriggerProvidedContext = createContext(false);

export function useCollapsedNavTriggerProvided(): boolean {
  return use(CollapsedNavTriggerProvidedContext);
}
