import type { QueryClient } from "@tanstack/react-query";
import type { StorageAdapter } from "../types/storage";

/**
 * Session cleanup hooks. `clearClientSessionData` owns the cross-cutting
 * session sweep (drafts, workspaces, tabs, query cache); feature modules own
 * their own in-memory/persisted state and register how to clear it here, so the
 * session sweep does not import those modules directly.
 *
 * Registration happens once at app start before any cleanup path can run.
 */
export interface SessionCleanupContext {
  queryClient: QueryClient;
  storage: StorageAdapter;
}

export type SessionCleanupHandler = (context: SessionCleanupContext) => void;

const handlers = new Map<string, SessionCleanupHandler>();

/** Register (or replace by name) a cleanup handler. Called once at app start. */
export function registerSessionCleanup(name: string, handler: SessionCleanupHandler): void {
  handlers.set(name, handler);
}

export function runSessionCleanupHandlers(context: SessionCleanupContext): void {
  for (const handler of handlers.values()) {
    handler(context);
  }
}

export function getRegisteredSessionCleanupNames(): string[] {
  return [...handlers.keys()];
}

/** Test-only reset. */
export function __clearSessionCleanupRegistryForTest(): void {
  handlers.clear();
}
