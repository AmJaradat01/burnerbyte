import type { MetadataRoute } from "next";

/**
 * Crawling is allowed on purpose. Every page and response says noindex (the
 * robots meta tag in the root layout and the X-Robots-Tag header from
 * next.config.mjs), and a crawler only sees that if it may fetch the page:
 * blocking crawling here would hide the noindex, and search engines can still
 * list a blocked URL they find linked elsewhere. No sitemap: nothing here is
 * meant to be found.
 */
export default function robots(): MetadataRoute.Robots {
  return {
    rules: [{ userAgent: "*", allow: "/" }],
  };
}
