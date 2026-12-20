/* HTML-email rendering helpers. Kept separate from the component so the
   privacy/CSP behavior is reusable and unit-tested.

   How a message is shown: the HTML goes into an <iframe srcdoc> sandboxed
   WITHOUT allow-scripts and WITHOUT allow-same-origin, so sender markup can
   never run code or reach this origin. Inside it, a meta CSP placed first in
   the document limits what may load. Note that an about:srcdoc document also
   inherits the parent page's CSP, so the effective policy is the intersection
   of both: anything the app's own img-src forbids (plain-http images) stays
   blocked whatever the inner policy says. */

/** The sandbox tokens for the email iframe. Links open in a new, unsandboxed
 *  top-level tab (popups + escape); there is deliberately no allow-scripts,
 *  allow-same-origin, allow-forms or allow-top-navigation. */
export const EMAIL_IFRAME_SANDBOX = "allow-popups allow-popups-to-escape-sandbox";

// A URL that leaves the document: http(s) or protocol-relative ("//host"),
// which resolves against the parent page's scheme inside a srcdoc frame.
// Leading whitespace and entity-encoded quotes are tolerated because HTML
// attribute and CSS parsing tolerate them too.
const Q = `(?:["']|&quot;|&#0*34;|&#0*39;|&apos;)?`;
const REMOTE = `\\s*${Q}\\s*(?:https?:)?//`;

// Attributes that fetch on open. The look-behind keeps data-src / data-poster
// (lazy-loading hints that do nothing without script) from matching.
const ATTR_RE = new RegExp(
  `(?<![\\w-])(?:src|background|poster|lowsrc|dynsrc|data|longdesc)\\s*=${REMOTE}`,
  "i"
);
// srcset is a comma-separated candidate list; any remote candidate counts.
const SRCSET_RE = /(?<![\w-])srcset\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi;
// <link rel=stylesheet|icon|preload href=…> fetches; <a href> does not.
const LINK_RE = new RegExp(`<link\\b[^>]*?(?<![\\w-])href\\s*=${REMOTE}`, "i");
// SVG <image>/<use>/<feImage> load their (xlink:)href.
const SVG_HREF_RE = new RegExp(`<(?:image|use|feImage)\\b[^>]*?(?:xlink:)?href\\s*=${REMOTE}`, "i");
// CSS: @import "…" / @import url(…) and url(…) in <style> or style="".
const IMPORT_RE = new RegExp(`@import\\s+(?:url\\()?${REMOTE}`, "i");
const URL_RE = new RegExp(`url\\(${REMOTE}`, "i");

/** Whether the message references anything that would load automatically
 *  from the network when opened (tracking pixels, hosted images, remote
 *  stylesheets and fonts). Links (<a href>) are excluded: they only leak
 *  when clicked. Drives the "Load images" banner; the CSP is what actually
 *  blocks the requests. */
export function hasRemoteContent(html: string): boolean {
  if (!html) return false;
  if (ATTR_RE.test(html) || LINK_RE.test(html) || SVG_HREF_RE.test(html)) return true;
  if (IMPORT_RE.test(html) || URL_RE.test(html)) return true;
  for (const m of html.matchAll(SRCSET_RE)) {
    if (/(?:^|[\s,"'])(?:https?:)?\/\//i.test(m[1])) return true;
  }
  return false;
}

/** Whether the message has remote references over plain http. Those stay
 *  blocked even after "Load images" (the app's own CSP only permits https
 *  images, and an https page would refuse them as mixed content anyway), so
 *  the UI says so instead of silently showing broken images. */
export function hasInsecureRemoteContent(html: string): boolean {
  return !!html && /(?:=|url\(|@import|,)\s*(?:["']|&quot;|&#0*34;|&#0*39;)?\s*http:\/\//i.test(html);
}

/** Forces every link in the message to open in a new tab without handing the
 *  opened page a reference back (noopener) or this app's URL (noreferrer).
 *  <base target="_blank"> covers links without a target, but cannot set rel
 *  and is overridden by an explicit target="_self"/"_top" — which inside the
 *  sandbox would try to navigate the frame itself and be refused. */
export function rewriteLinks(html: string): string {
  if (typeof DOMParser === "undefined") return rewriteLinksFallback(html);
  // DOMParser documents are inert: nothing in them loads or runs.
  const doc = new DOMParser().parseFromString(html, "text/html");
  doc.querySelectorAll("a[href], area[href]").forEach((el) => {
    el.setAttribute("target", "_blank");
    el.setAttribute("rel", "noopener noreferrer");
  });
  // A sender <base href> would re-point every relative URL; ours (with only a
  // target) is the one that must win.
  doc.querySelectorAll("base").forEach((el) => el.remove());
  return doc.documentElement.outerHTML;
}

// Server-side / non-DOM fallback: a tag-level rewrite of <a>/<area> openings.
function rewriteLinksFallback(html: string): string {
  return html
    .replace(/<base\b[^>]*>/gi, "")
    .replace(/<(a|area)\b([^>]*)>/gi, (_m, tag: string, attrs: string) => {
      const cleaned = attrs
        .replace(/\s(?:target|rel)\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi, "")
        .replace(/\s(?:target|rel)(?=[\s/>]|$)/gi, "");
      const selfClosing = /\/\s*$/.test(cleaned);
      const body = selfClosing ? cleaned.replace(/\/\s*$/, "") : cleaned;
      return `<${tag}${body} target="_blank" rel="noopener noreferrer"${selfClosing ? " /" : ""}>`;
    });
}

export function buildSandboxedHtml(html: string, blockRemote: boolean): string {
  // CSP inside the (script-less) sandbox: 'none' by default, inline styles for
  // email formatting. When blocking, images are limited to embedded data: URIs
  // so tracking pixels can't phone home or leak the reader's IP. Loading
  // allows https images and media only: the parent page's inherited CSP
  // refuses plain-http images regardless, so claiming http here would be a
  // policy the browser does not actually apply.
  const csp = blockRemote
    ? `default-src 'none'; img-src data:; style-src 'unsafe-inline'; font-src data:; form-action 'none'; base-uri 'none';`
    : `default-src 'none'; img-src https: data:; media-src https: data:; style-src 'unsafe-inline'; font-src data:; form-action 'none'; base-uri 'none';`;
  const head = `<meta http-equiv="Content-Security-Policy" content="${csp}">
<base target="_blank">
<meta name="referrer" content="no-referrer">
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; font-size: 14px; line-height: 1.6; color: #1a1a1a; margin: 0; padding: 16px; word-wrap: break-word; }
  img { max-width: 100%; height: auto; }
  a { color: #2563eb; }
  table { max-width: 100%; }
  pre { overflow-x: auto; background: #f5f5f5; padding: 12px; border-radius: 6px; }
</style>
`;
  // Always prepend. Splicing the policy in before the sender's own </head>
  // put it *after* anything they had already placed in that head, and a meta
  // CSP only governs what follows it — so a <link rel="stylesheet"> or an
  // @import higher up still fetched, leaking the reader's IP while the
  // interface reported images as blocked. A policy at the very top of the
  // document cannot be outrun by markup order. (srcdoc documents are never in
  // quirks mode, so content ahead of a sender doctype changes nothing.)
  return `${head}${rewriteLinks(html)}`;
}
