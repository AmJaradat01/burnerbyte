import { api, getAccessToken } from "@/lib/api";

/**
 * GET a file from the API with the session's bearer token. On a 401 the
 * shared client refreshes the session once (it handles the refresh cookie
 * and the session-expired path) and the request is sent again.
 */
export async function fetchAuthenticated(url: string): Promise<Response> {
  const send = () => {
    const token = getAccessToken();
    return fetch(url, { headers: token ? { Authorization: `Bearer ${token}` } : {} });
  };
  let res = await send();
  if (res.status === 401) {
    await api.get("/auth/me");
    res = await send();
  }
  return res;
}

/** The server's error text of a failed download, or a fallback. */
export async function downloadError(res: Response, fallback: string): Promise<Error> {
  const body = await res.json().catch(() => null);
  return new Error(body?.error || `${fallback} (${res.status})`);
}

/** Saves a blob through a temporary link. */
export function saveBlob(blob: Blob, filename: string): void {
  const href = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = href;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(href), 0);
}
