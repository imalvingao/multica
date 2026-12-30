"use client";

import * as React from "react";

export type RequirementDraftSlot = "detail" | "workbench" | "roles";

export interface RequirementDraftController {
  dirty: boolean;
  busy: boolean;
  discard: () => void;
}

type DraftEntry = () => RequirementDraftController;

interface RequirementDraftRegistry {
  register: (slot: RequirementDraftSlot, sourceId: string, entry: DraftEntry) => () => void;
  notify: () => void;
  isDirty: (slot: RequirementDraftSlot) => boolean;
  isBusy: (slot: RequirementDraftSlot) => boolean;
  discard: (slot: RequirementDraftSlot) => void;
  subscribe: (listener: () => void) => () => void;
}

const RequirementDraftGuardContext =
  React.createContext<RequirementDraftRegistry | null>(null);

function slotId(slot: RequirementDraftSlot, sourceId: string): string {
  return `${slot}:${sourceId}`;
}

/**
 * Coordinates unsaved drafts across the three requirement detail tabs. Each
 * tab (and every dialog form inside the workbench) registers a live draft
 * controller; the integration page checks them before switching tabs so a
 * dirty draft can never be silently dropped by unmounting a tab.
 */
export function RequirementDraftGuardProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const entriesRef = React.useRef(new Map<string, DraftEntry>());
  const listenersRef = React.useRef(new Set<() => void>());

  const notify = React.useCallback(() => {
    for (const listener of listenersRef.current) listener();
  }, []);

  const registry = React.useMemo<RequirementDraftRegistry>(
    () => ({
      register(slot, sourceId, entry) {
        const key = slotId(slot, sourceId);
        entriesRef.current.set(key, entry);
        notify();
        return () => {
          if (entriesRef.current.get(key) === entry) {
            entriesRef.current.delete(key);
            notify();
          }
        };
      },
      notify,
      isDirty(slot) {
        const prefix = `${slot}:`;
        for (const [key, entry] of entriesRef.current) {
          if (key.startsWith(prefix) && entry().dirty) return true;
        }
        return false;
      },
      isBusy(slot) {
        const prefix = `${slot}:`;
        for (const [key, entry] of entriesRef.current) {
          if (key.startsWith(prefix) && entry().busy) return true;
        }
        return false;
      },
      discard(slot) {
        const prefix = `${slot}:`;
        for (const [key, entry] of entriesRef.current) {
          if (key.startsWith(prefix) && entry().dirty) entry().discard();
        }
      },
      subscribe(listener) {
        listenersRef.current.add(listener);
        return () => {
          listenersRef.current.delete(listener);
        };
      },
    }),
    [notify],
  );

  return (
    <RequirementDraftGuardContext.Provider value={registry}>
      {children}
    </RequirementDraftGuardContext.Provider>
  );
}

export function useRequirementDraftGuardRegistry(): RequirementDraftRegistry | null {
  return React.useContext(RequirementDraftGuardContext);
}

/**
 * Registers a draft controller for a requirement detail tab (or a nested
 * dialog inside the workbench). Outside the integration page this is a no-op
 * so the slice pages keep working standalone.
 */
export function useRequirementDraftGuard(
  slot: RequirementDraftSlot,
  controller: RequirementDraftController,
  sourceId = "default",
): void {
  const registry = useRequirementDraftGuardRegistry();
  const controllerRef = React.useRef(controller);
  controllerRef.current = controller;

  React.useEffect(() => {
    if (!registry) return;
    const entry: DraftEntry = () => controllerRef.current;
    return registry.register(slot, sourceId, entry);
  }, [registry, slot, sourceId]);

  React.useEffect(() => {
    registry?.notify();
  }, [registry, controller.dirty, controller.busy]);
}
