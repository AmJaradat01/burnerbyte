/* The create-inbox picker remembers the domain assignment the user last chose,
   per user and per organization, so it opens where they left it. The stored id
   is only a preference: it is used only while it is still in the user's
   /my/domains list, and otherwise the list's own order decides. */

const PREFIX = "bb_last_assignment";

function storageKey(userId: string, orgId: string): string {
  return `${PREFIX}:${userId}:${orgId}`;
}

export function readLastAssignment(userId: string | undefined, orgId: string | undefined): string | null {
  if (typeof window === "undefined" || !userId || !orgId) return null;
  try {
    return localStorage.getItem(storageKey(userId, orgId));
  } catch {
    return null; // storage disabled (private mode, policy)
  }
}

export function rememberLastAssignment(userId: string | undefined, orgId: string | undefined, assignmentId: string): void {
  if (typeof window === "undefined" || !userId || !orgId || !assignmentId) return;
  try {
    localStorage.setItem(storageKey(userId, orgId), assignmentId);
  } catch {
    // Not remembering is harmless.
  }
}

/**
 * The assignment the picker shows: the one chosen on this page, else the
 * remembered one, else the first entry. Each candidate counts only while it
 * is still in the list.
 */
export function pickAssignment(
  list: readonly { id: string }[] | undefined,
  chosen: string | null | undefined,
  remembered: string | null | undefined,
): string {
  if (!list || list.length === 0) return "";
  const present = (id: string | null | undefined) => !!id && list.some((a) => a.id === id);
  if (present(chosen)) return chosen!;
  if (present(remembered)) return remembered!;
  return list[0].id;
}
