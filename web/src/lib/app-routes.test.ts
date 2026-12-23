import { describe, it, expect } from "vitest";
import { readdirSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { APP_ROUTE_SEGMENTS, isKnownAppPath } from "./app-routes";

const appDir = resolve(__dirname, "../app");

/** Folders of src/app that hold a page somewhere below them. */
function pageFolders(): string[] {
  const hasPage = (dir: string): boolean =>
    existsSync(join(dir, "page.tsx")) ||
    readdirSync(dir, { withFileTypes: true }).some((e) => e.isDirectory() && hasPage(join(dir, e.name)));
  return readdirSync(appDir, { withFileTypes: true })
    .filter((e) => e.isDirectory() && !e.name.startsWith(".") && !e.name.startsWith("_") && hasPage(join(appDir, e.name)))
    .map((e) => e.name)
    .sort();
}

describe("app routes", () => {
  it("lists exactly the folders of src/app that have pages", () => {
    expect([...APP_ROUTE_SEGMENTS].sort()).toEqual(pageFolders());
  });

  it("knows the app's own paths", () => {
    for (const p of ["/", "/inboxes", "/inboxes/123", "/email/abc", "/settings", "/login?x=1".split("?")[0], "/admin/orgs"]) {
      expect(isKnownAppPath(p)).toBe(true);
    }
  });

  it("treats anything else as not found", () => {
    for (const p of ["/nope", "/inbox", "/inboxesx", "/wp-admin/setup.php", "/.env", "/docs"]) {
      expect(isKnownAppPath(p)).toBe(false);
    }
  });
});
