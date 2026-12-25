import { describe, expect, it } from "vitest";
import robots from "./robots";
import nextConfig from "../../next.config.mjs";

describe("search engines", () => {
  it("may crawl everything, so they can see the noindex, and get no sitemap", () => {
    const r = robots();
    expect(r.rules).toEqual([{ userAgent: "*", allow: "/" }]);
    expect(r.sitemap).toBeUndefined();
  });

  it("are told not to index any response", async () => {
    const rules = await nextConfig.headers!();
    const all = rules.find((r) => r.source === "/(.*)");
    expect(all?.headers).toContainEqual({
      key: "X-Robots-Tag",
      value: "noindex, nofollow, noarchive, nosnippet, noimageindex",
    });
  });
});
