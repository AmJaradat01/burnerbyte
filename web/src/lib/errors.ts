/** The message to show a user for a failed request: the server's own error
 *  text when there is one (ApiError carries it as `message`), otherwise the
 *  caller's fallback. Never returns an empty string. */
export function errorMessage(err: unknown, fallback: string): string {
  if (err instanceof Error && err.message.trim()) return err.message;
  if (typeof err === "string" && err.trim()) return err;
  return fallback;
}
