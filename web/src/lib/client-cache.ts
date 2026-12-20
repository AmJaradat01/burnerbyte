/**
 * Removes everything the browser may have kept for the signed-in user:
 * Cache Storage entries (written by the service worker) and, through a
 * message, anything the active service worker still holds open. Called on
 * sign-out so a shared browser never hands one user's data to the next.
 *
 * Best effort by design: sign-out must complete even when Cache Storage is
 * unavailable (private mode, insecure origin) or no worker is installed.
 */
export async function clearClientCaches(): Promise<void> {
  if (typeof window === "undefined") return;

  try {
    const controller = navigator.serviceWorker?.controller;
    controller?.postMessage({ type: "CLEAR_CACHES" });
  } catch (err) {
    console.warn("could not message the service worker", err);
  }

  if (typeof caches === "undefined") return;
  try {
    const keys = await caches.keys();
    await Promise.all(keys.map((k) => caches.delete(k)));
  } catch (err) {
    console.warn("could not clear Cache Storage", err);
  }
}
