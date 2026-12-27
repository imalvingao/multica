"use client";

import * as React from "react";
import type { CollabPermissions } from "./sync-page";

/**
 * Effective collab permissions resolved by the host for the active scope.
 *
 * Until an authoritative source (T-00b / a server effective-permission read)
 * populates this provider, the snapshot stays unresolved and the sync route
 * keeps writes disabled instead of inferring permissions from workspace roles.
 */
export interface CollabPermissionSnapshot {
  /** Effective decisions for the current user + scope; absent while unresolved. */
  permissions?: CollabPermissions;
  /** Changes whenever the host re-resolves effective permissions for the current scope. */
  version?: string | number;
  /** Ask the authoritative host source to re-resolve effective permissions. */
  refresh?: () => void;
}

const CollabPermissionContext = React.createContext<CollabPermissionSnapshot | null>(null);

export function CollabPermissionProvider({
  value,
  children,
}: {
  value: CollabPermissionSnapshot;
  children: React.ReactNode;
}) {
  return (
    <CollabPermissionContext.Provider value={value}>
      {children}
    </CollabPermissionContext.Provider>
  );
}

export function useCollabPermissionSnapshot(): CollabPermissionSnapshot {
  return React.useContext(CollabPermissionContext) ?? {};
}
