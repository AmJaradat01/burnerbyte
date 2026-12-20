import { describe, it, expect, vi, afterEach } from "vitest";
import { safeRedirect } from "./safe-redirect";

describe("safeRedirect", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("allows same-origin absolute paths", () => {
    expect(safeRedirect("/inboxes")).toBe("/inboxes");
    expect(safeRedirect("/orgs/abc/settings?tab=team")).toBe("/orgs/abc/settings?tab=team");
    expect(safeRedirect("/inboxes/42#email-7")).toBe("/inboxes/42#email-7");
    expect(safeRedirect("/search?q=a%20b")).toBe("/search?q=a%20b");
  });

  it("normalises dot segments while staying on-origin", () => {
    expect(safeRedirect("/a/../inboxes")).toBe("/inboxes");
  });

  it("falls back to / for empty input", () => {
    expect(safeRedirect(null)).toBe("/");
    expect(safeRedirect(undefined)).toBe("/");
    expect(safeRedirect("")).toBe("/");
  });

  it("blocks open-redirect vectors", () => {
    const attacks = [
      "//evil.com",
      "///evil.com",
      "https://evil.com",
      "http://evil.com",
      "HTTPS://evil.com",
      "javascript:alert(1)",
      "JavaScript:alert(1)",
      "data:text/html,<script>alert(1)</script>",
      "vbscript:msgbox(1)",
      "evil.com",
      "//",
      " /inboxes",
      // Backslash variants — browsers treat "\" as "/".
      "/\\evil.com",
      "\\\\evil.com",
      "/\\/evil.com",
      "/%5Cevil.com",
      "/%5cevil.com",
      // Control characters / whitespace stripped by the URL parser.
      "/\t/evil.com",
      "/\n/evil.com",
      "/\r/evil.com",
      "/\x00/evil.com",
      "/ /evil.com",
      "/\x7f/evil.com",
      // Encoded slash that some routers decode into "//evil.com".
      "/%2F/evil.com",
      "/%2f%2fevil.com",
    ];
    for (const a of attacks) {
      expect(safeRedirect(a), `should block ${JSON.stringify(a)}`).toBe("/");
    }
  });

  it("keeps userinfo-looking paths on-origin", () => {
    // "/@evil.com" is a path segment on this origin, not a host.
    expect(safeRedirect("/@evil.com")).toBe("/@evil.com");
  });

  it("never returns an absolute URL", () => {
    const samples = ["/x", "/x?y=https://evil.com", "/x#//evil.com"];
    for (const s of samples) {
      const out = safeRedirect(s);
      expect(out.startsWith("/")).toBe(true);
      expect(out.startsWith("//")).toBe(false);
    }
    expect(safeRedirect("/x?next=https://evil.com")).toBe("/x?next=https://evil.com");
  });

  it("works without a window (SSR)", () => {
    vi.stubGlobal("window", undefined);
    expect(safeRedirect("/inboxes?x=1")).toBe("/inboxes?x=1");
    expect(safeRedirect("//evil.com")).toBe("/");
    expect(safeRedirect("/\\evil.com")).toBe("/");
  });
});
