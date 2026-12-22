import type { PermissionInfo } from "@/hooks/use-roles";

/**
 * The permissions a role of the given scope can hold. Org roles may also be
 * granted team permissions (they apply in every team of the org), so their
 * set is the org permissions followed by the team ones; team roles hold team
 * permissions only. This mirrors the server's check in SetRolePermissions.
 */
export function grantablePermissions(
  scope: string,
  orgPermissions: PermissionInfo[],
  teamPermissions: PermissionInfo[],
): PermissionInfo[] {
  if (scope !== "org") return teamPermissions;
  const seen = new Set<string>();
  const out: PermissionInfo[] = [];
  for (const p of [...orgPermissions, ...teamPermissions]) {
    if (seen.has(p.key)) continue;
    seen.add(p.key);
    out.push(p);
  }
  return out;
}

export interface PermissionCoverage {
  granted: number;
  total: number;
  percent: number;
}

/**
 * How much of the grantable set a role holds. Only keys that are in the
 * grantable set count, so the result never exceeds 100%.
 */
export function permissionCoverage(
  rolePermissions: string[] | null | undefined,
  grantable: PermissionInfo[],
): PermissionCoverage {
  const keys = new Set(grantable.map((p) => p.key));
  const granted = new Set((rolePermissions ?? []).filter((k) => keys.has(k))).size;
  const total = keys.size;
  const percent = total > 0 ? Math.min(100, Math.round((granted / total) * 100)) : 0;
  return { granted, total, percent };
}
