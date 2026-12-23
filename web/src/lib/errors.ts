import { CONCURRENT_CHANGES_MESSAGE, isConcurrentChanges } from "@/lib/api";

/** The message to show a user for a failed request: the server's own error
 *  text when there is one (ApiError carries it as `message`), otherwise the
 *  caller's fallback. A delete or transfer that gave up because others kept
 *  changing the same data (409 `concurrent_changes`) reads as such. Never
 *  returns an empty string. */
export function errorMessage(err: unknown, fallback: string): string {
  if (isConcurrentChanges(err)) return CONCURRENT_CHANGES_MESSAGE;
  if (err instanceof Error && err.message.trim()) return err.message;
  if (typeof err === "string" && err.trim()) return err;
  return fallback;
}
