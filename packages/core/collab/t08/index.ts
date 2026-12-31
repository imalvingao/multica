export {
  COLLAB_API_BASE,
  CollabClient,
  CollabError,
  collabQuery,
  createCollabClient,
  createIdempotencyKey,
  toCollabError,
  validateAttachmentFile,
} from "./api";
export type { CollabHttpClient } from "./api";
export {
  baselineListOptions,
  collabKeys,
  collabScopeKey,
  epicDetailOptions,
  epicListOptions,
  epicSolutionsOptions,
  epicStoriesOptions,
} from "./queries";
export { useCollabMutations, workspaceScope } from "./mutations";
export {
  canCollabAction,
  roleAllowsCollabAction,
  type CollabAction,
} from "./permissions";
export { MAX_ATTACHMENT_BYTES } from "./types";
export type {
  AttachmentInfo,
  BaselineOption,
  CollabErrorInfo,
  CollabList,
  CollabScope,
  CollabScopeQuery,
  CreateEpicInput,
  CreateSolutionInput,
  Epic,
  ListSolutionsParams,
  ListStoriesParams,
  SolutionType,
  SolutionVersion,
  StorySummary,
  StoryType,
  UpdateEpicInput,
} from "./types";
export { CollabContractSimulator } from "./contract-sim";
export type { ContractSimulatorOptions, SimRequest } from "./contract-sim";
