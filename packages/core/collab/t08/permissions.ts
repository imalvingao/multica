/**
 * Permission projection for the collab epic / solution slice.
 *
 * The contract grants actions via the resource envelope's `allowed_actions`
 * and the server catalog (epic.read/create/update/archive,
 * solution.read/create/update/archive). List items carry no envelope, so the
 * UI falls back to role defaults: guest read-only, member create/update,
 * admin archive. An explicit allowed_actions list always wins, including an
 * explicit empty array which denies the action.
 */
import type { MemberRole } from "../../types/workspace";
import type { Decision, PermissionContext } from "../../permissions/types";
import { ALLOW, deny } from "../../permissions/types";

export type CollabAction =
  | "epic.create"
  | "epic.update"
  | "epic.archive"
  | "solution.create"
  | "solution.update"
  | "solution.archive";

const ADMIN_ONLY: ReadonlySet<CollabAction> = new Set(["epic.archive", "solution.archive"]);

/** Role default from the contract permission catalog (section 8). */
export function roleAllowsCollabAction(action: CollabAction, role: MemberRole | null): boolean {
  if (role === null) return false;
  if (role === "guest") return false;
  if (ADMIN_ONLY.has(action)) return role === "owner" || role === "admin";
  return true;
}

/**
 * Whether the caller may run `action` on an object with the given
 * `allowedActions` (from the envelope). `null`/`undefined` means the payload
 * did not supply an allowed_actions list (list projections) and falls back to
 * the role default. An explicit array, including `[]`, is authoritative: `[]`
 * denies every action.
 */
export function canCollabAction(
  allowedActions: string[] | null | undefined,
  action: CollabAction,
  ctx: PermissionContext,
): Decision {
  if (allowedActions != null) {
    const short = action.slice(action.indexOf(".") + 1);
    if (allowedActions.includes(action) || allowedActions.includes(short)) return ALLOW;
    return deny("not_resource_owner", "This action is not available on this resource");
  }
  if (!ctx.userId || ctx.role === null) {
    return deny("not_member", "Only workspace members can do this");
  }
  if (roleAllowsCollabAction(action, ctx.role)) return ALLOW;
  if (ctx.role === "guest") return deny("guest_role", "Guests have read-only access");
  return deny("not_admin_role", "Only workspace admins can do this");
}
