/**
 * Where the documentation lives: burnerbyte.com/docs. It is not in this
 * repository, so a behaviour change here needs its own docs update.
 *
 * `NEXT_PUBLIC_DOCS_URL` repoints every link in the app, for example at a
 * mirror for a deployment without outbound internet access. Like every
 * `NEXT_PUBLIC_*` value it is inlined at build time, so changing it means
 * rebuilding the frontend image.
 */
export const DOCS_URL = (process.env.NEXT_PUBLIC_DOCS_URL || 'https://burnerbyte.com/docs').replace(/\/+$/, '');

/** A documentation page, e.g. `docsUrl('self-hosting/production')`. */
export function docsUrl(path = ''): string {
  const clean = path.replace(/^\/+|\/+$/g, '');
  return clean ? `${DOCS_URL}/${clean}/` : `${DOCS_URL}/`;
}
