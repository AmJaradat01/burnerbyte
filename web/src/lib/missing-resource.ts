import { ApiError } from "@/lib/api";

/**
 * Whether a failed request for one item (an inbox, an email, a domain)
 * means the item does not exist: a 404, or a 400 for an id that is not
 * an id at all ("invalid inbox ID"), which no other item can have either.
 */
export function isMissingResource(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 404) return true;
  return err.status === 400 && /^invalid [a-z ]*id$/i.test(err.message.trim());
}

/** Whether the item exists but the caller may not see it. */
export function isForbiddenResource(err: unknown): boolean {
  return err instanceof ApiError && err.status === 403;
}

/**
 * TanStack Query retry rule for single-item requests: an answer that the
 * item is missing or off limits will not change on a second try, so show
 * it at once; other failures are retried once, like every other query.
 */
export function retryUnlessMissing(failureCount: number, err: unknown): boolean {
  return !isMissingResource(err) && !isForbiddenResource(err) && failureCount < 1;
}
