import type { APIKey } from "@/types";

export interface ApiKeyActions {
  /** Change name, scopes, IPs, expiry or active state (creator only). */
  edit: boolean;
  /** Issue a new secret for the key (creator only). */
  rotate: boolean;
  /** PATCH {"is_active": false}: the one change a non-creator manager may make. */
  deactivate: boolean;
  /** Permanently revoke the key. */
  revoke: boolean;
}

const NONE: ApiKeyActions = { edit: false, rotate: false, deactivate: false, revoke: false };

/**
 * Actions the current user may take on an API key, matching the server:
 * Update and Rotate are limited to the key's creator; any other holder of
 * team.apikeys.manage may only revoke it or deactivate it.
 */
export function apiKeyActions(
  key: Pick<APIKey, "created_by" | "is_active" | "revoked_at">,
  opts: { userId: string | null | undefined; canManage: boolean },
): ApiKeyActions {
  if (!opts.canManage || key.revoked_at) return NONE;
  const isCreator = !!opts.userId && !!key.created_by && key.created_by === opts.userId;
  return {
    edit: isCreator,
    rotate: isCreator,
    deactivate: !isCreator && key.is_active,
    revoke: true,
  };
}
