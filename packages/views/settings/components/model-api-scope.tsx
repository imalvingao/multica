"use client";

import { createContext, useContext, type ReactNode } from "react";
import type { ModelApiAccess } from "./model-api-access";

export type ModelApiSurface = "workspace" | "tenant";

export interface ModelApiScopeValue {
  surface: ModelApiSurface;
  /** Fixed tenant id on the tenant governance surface (no workspace scope). */
  tenantId: string | null;
  access: ModelApiAccess;
}

const ModelApiScopeContext = createContext<ModelApiScopeValue | null>(null);

export function ModelApiScopeProvider({
  children,
  ...value
}: ModelApiScopeValue & { children: ReactNode }) {
  return (
    <ModelApiScopeContext.Provider value={value}>
      {children}
    </ModelApiScopeContext.Provider>
  );
}

export function useModelApiScope(): ModelApiScopeValue {
  const scope = useContext(ModelApiScopeContext);
  if (!scope) {
    throw new Error("ModelApiScopeProvider is required to render the Model API tab");
  }
  return scope;
}
