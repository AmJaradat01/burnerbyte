/**
 * The storage change a passwordless owner was confirming when they left to
 * sign in again with their identity provider. It names the action and the
 * provider only: nothing typed into a form, and never a secret. The storage
 * settings read it once, when the provider sends the browser back.
 */
export type PendingStorageAction =
  | { action: "activate" | "remove"; providerId: string }
  | { action: "transfer" }
  | { action: "save" };

const KEY = "bb-storage-pending-action";

export function rememberPendingStorageAction(a: PendingStorageAction): void {
  try {
    sessionStorage.setItem(KEY, JSON.stringify(a));
  } catch {
    // Storage unavailable: the user repeats the change by hand.
  }
}

export function takePendingStorageAction(): PendingStorageAction | null {
  try {
    const raw = sessionStorage.getItem(KEY);
    sessionStorage.removeItem(KEY);
    if (!raw) return null;
    const v = JSON.parse(raw) as PendingStorageAction;
    if (v.action === "activate" || v.action === "remove") return typeof v.providerId === "string" ? v : null;
    if (v.action === "transfer" || v.action === "save") return v;
    return null;
  } catch {
    return null;
  }
}
