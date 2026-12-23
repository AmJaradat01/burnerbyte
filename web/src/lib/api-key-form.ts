import type { APIKey } from "@/types";

/** Expiration choices of the create dialog; values are Go durations. */
export const EXPIRY_OPTIONS = [
  { label: "No expiration", value: "" },
  { label: "7 days", value: "168h" },
  { label: "30 days", value: "720h" },
  { label: "90 days", value: "2160h" },
  { label: "1 year", value: "8760h" },
];

/** "10.0.0.1, 192.168.0.0/24," → ["10.0.0.1", "192.168.0.0/24"] */
export function parseIpList(text: string): string[] {
  return text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

/** Body of POST .../api-keys. An empty or "none" expiry means no expiration. */
export function apiKeyCreateBody(input: { name: string; scopes: Iterable<string>; expiresIn: string; allowedIps: string }): Record<string, unknown> {
  const body: Record<string, unknown> = { name: input.name.trim(), scopes: [...input.scopes] };
  if (input.expiresIn && input.expiresIn !== "none") body.expires_in = input.expiresIn;
  const ips = parseIpList(input.allowedIps);
  if (ips.length > 0) body.allowed_ips = ips;
  return body;
}

/**
 * Body of PATCH .../api-keys/{id}: only the fields that changed. Scopes and
 * IPs compare as sets. An empty object means there is nothing to save.
 */
export function apiKeyUpdateBody(
  key: Pick<APIKey, "name" | "is_active" | "scopes" | "allowed_ips">,
  input: { name: string; isActive: boolean; scopes: Iterable<string>; allowedIps: string },
): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (input.name !== key.name) body.name = input.name.trim();
  if (input.isActive !== key.is_active) body.is_active = input.isActive;

  const newScopes = [...input.scopes].sort();
  const oldScopes = [...(key.scopes ?? [])].sort();
  if (JSON.stringify(newScopes) !== JSON.stringify(oldScopes)) body.scopes = newScopes;

  const ips = parseIpList(input.allowedIps);
  const oldIps = [...(key.allowed_ips ?? [])].sort();
  if (JSON.stringify([...ips].sort()) !== JSON.stringify(oldIps)) body.allowed_ips = ips;
  return body;
}

/** A key's state as its badges show it; revoked wins over expired over inactive. */
export function apiKeyStatus(k: Pick<APIKey, "revoked_at" | "expires_at" | "is_active">, now = new Date()): "revoked" | "expired" | "inactive" | "active" {
  if (k.revoked_at) return "revoked";
  if (k.expires_at && new Date(k.expires_at) < now) return "expired";
  return k.is_active ? "active" : "inactive";
}
