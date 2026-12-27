import { paths, type WorkspacePaths } from "@multica/core/paths";

/** Route builders for the collab pages, injectable for the workspace and tenant entry points. */
export interface CollabPaths {
  iterations(): string;
  iterationNew(): string;
  iterationDetail(id: string): string;
  releases(): string;
  releaseNew(): string;
  releaseDetail(id: string): string;
}

export function workspaceCollabPaths(p: WorkspacePaths): CollabPaths {
  return {
    iterations: () => p.collabIterations(),
    iterationNew: () => p.collabIterationNew(),
    iterationDetail: (id) => p.collabIterationDetail(id),
    releases: () => p.collabReleases(),
    releaseNew: () => p.collabReleaseNew(),
    releaseDetail: (id) => p.collabReleaseDetail(id),
  };
}

export function tenantCollabPaths(tenantId: string): CollabPaths {
  return {
    iterations: () => paths.tenantCollabIterations(tenantId),
    iterationNew: () => paths.tenantCollabIterationNew(tenantId),
    iterationDetail: (id) => paths.tenantCollabIterationDetail(tenantId, id),
    releases: () => paths.tenantCollabReleases(tenantId),
    releaseNew: () => paths.tenantCollabReleaseNew(tenantId),
    releaseDetail: (id) => paths.tenantCollabReleaseDetail(tenantId, id),
  };
}
