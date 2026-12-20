import { describe, it, expect } from "vitest";
import { hasRemoteContent, hasInsecureRemoteContent, buildSandboxedHtml, rewriteLinks, EMAIL_IFRAME_SANDBOX } from "./email-html";

describe("hasRemoteContent", () => {
  it("detects auto-loaded remote references", () => {
    expect(hasRemoteContent('<img src="https://tracker.example/p.gif">')).toBe(true);
    expect(hasRemoteContent("<img src='http://x.example/a.png'>")).toBe(true);
    expect(hasRemoteContent('<td background="https://x.example/bg.jpg">')).toBe(true);
    expect(hasRemoteContent("<div style=\"background:url('https://x.example/b.png')\">")).toBe(true);
  });

  it("ignores links and embedded/local content", () => {
    // href only leaks on click, not on open.
    expect(hasRemoteContent('<a href="https://link.example">click</a>')).toBe(false);
    expect(hasRemoteContent('<img src="data:image/png;base64,AAAA">')).toBe(false);
    expect(hasRemoteContent('<img src="/local/logo.png">')).toBe(false);
    expect(hasRemoteContent("<p>just text</p>")).toBe(false);
  });
});

describe("buildSandboxedHtml", () => {
  it("blocks remote images by default (CSP limits img to data:)", () => {
    const out = buildSandboxedHtml("<p>hi</p>", true);
    expect(out).toContain('http-equiv="Content-Security-Policy"');
    expect(out).toContain("default-src 'none'");
    expect(out).toContain("img-src data:");
    expect(out).not.toContain("img-src https:");
  });

  it("allows https remote images when explicitly loaded", () => {
    const out = buildSandboxedHtml("<p>hi</p>", false);
    expect(out).toContain("img-src https: data:");
    // The parent page's CSP (inherited by srcdoc) refuses http images, so the
    // inner policy does not pretend otherwise.
    expect(out).not.toMatch(/img-src[^;]*http:/);
  });

  it("injects before </head> when present, else prepends", () => {
    const withHead = buildSandboxedHtml("<html><head><title>x</title></head><body>b</body></html>", true);
    expect(withHead.indexOf("Content-Security-Policy")).toBeLessThan(withHead.indexOf("</head>"));

    const noHead = buildSandboxedHtml("<p>body only</p>", true);
    expect(noHead.indexOf("Content-Security-Policy")).toBeLessThan(noHead.indexOf("<p>body only</p>"));
  });
});

describe("CSP placement", () => {
  // The policy used to be spliced in just before the sender's own </head>,
  // which left it *after* anything they had already put there. A meta CSP
  // only governs what follows it, so remote references higher in the head
  // still fetched — the reader's IP leaked while the UI said images were
  // blocked.
  it("puts the policy ahead of sender markup that already has a head", () => {
    const hostile = `<html><head><link rel="stylesheet" href="http://tracker.test/x.css"></head><body>hi</body></html>`;
    const out = buildSandboxedHtml(hostile, true);
    const cspAt = out.indexOf("Content-Security-Policy");
    const trackerAt = out.indexOf("tracker.test");
    expect(cspAt).toBeGreaterThanOrEqual(0);
    expect(trackerAt).toBeGreaterThanOrEqual(0);
    expect(cspAt).toBeLessThan(trackerAt);
  });

  it("puts the policy first for a bare fragment too", () => {
    const out = buildSandboxedHtml(`<img src="http://tracker.test/p.gif">`, true);
    expect(out.indexOf("Content-Security-Policy")).toBeLessThan(out.indexOf("tracker.test"));
  });

  it("blocks remote images by default and allows them on opt-in", () => {
    expect(buildSandboxedHtml("<p>x</p>", true)).toContain("img-src data:");
    expect(buildSandboxedHtml("<p>x</p>", false)).toContain("img-src https: data:");
  });
});

describe("hasRemoteContent — less obvious loaders", () => {
  it.each([
    ['<img srcset="https://t.example/a.png 1x, https://t.example/b.png 2x">'],
    ['<img src="data:image/png;base64,AA" srcset="local.png 1x, https://t.example/b.png 2x">'],
    ["<picture><source srcset='//t.example/a.webp'></picture>"],
    ['<link rel="stylesheet" href="https://t.example/x.css">'],
    ["<link href=//t.example/x.css rel=stylesheet>"],
    ["<style>@import url(https://t.example/x.css);</style>"],
    ['<style>@import "https://t.example/x.css";</style>'],
    ["<style>@import 'http://t.example/x.css';</style>"],
    ['<div style="background-image: url(https://t.example/bg.png)">x</div>'],
    ['<div style="background:url(&quot;https://t.example/bg.png&quot;)">x</div>'],
    ["<style>.x{background:url( '//t.example/bg.png' )}</style>"],
    ['<img src="//t.example/p.gif">'],
    ['<img src = " https://t.example/p.gif">'],
    ['<video poster="https://t.example/p.jpg"></video>'],
    ['<object data="https://t.example/x.swf"></object>'],
    ['<svg><image href="https://t.example/i.png"/></svg>'],
    ['<svg><image xlink:href="https://t.example/i.png"/></svg>'],
  ])("detects %s", (html) => {
    expect(hasRemoteContent(html)).toBe(true);
  });

  it.each([
    ['<a href="https://link.example">click</a>'],
    ['<img data-src="https://lazy.example/x.png" src="data:image/gif;base64,R0">'],
    ['<img srcset="a.png 1x, b.png 2x">'],
    ["<p>Visit https://example.com today</p>"],
    ["<p>See url: https://example.com</p>"],
  ])("ignores %s", (html) => {
    expect(hasRemoteContent(html)).toBe(false);
  });
});

describe("hasInsecureRemoteContent", () => {
  it("flags plain-http references only", () => {
    expect(hasInsecureRemoteContent('<img src="http://t.example/p.gif">')).toBe(true);
    expect(hasInsecureRemoteContent("<div style=\"background:url('http://t.example/b.png')\">")).toBe(true);
    expect(hasInsecureRemoteContent('<img src="https://t.example/p.gif">')).toBe(false);
    expect(hasInsecureRemoteContent("")).toBe(false);
  });
});

describe("links inside the sandbox", () => {
  it("adds <base target=_blank> ahead of the message", () => {
    const out = buildSandboxedHtml('<a href="https://x.example">x</a>', true);
    expect(out).toMatch(/<base target="_blank">/);
    expect(out.indexOf('<base target="_blank">')).toBeLessThan(out.indexOf("x.example"));
  });

  it("forces target=_blank and rel=noopener noreferrer on every link", () => {
    const out = rewriteLinks(
      '<a href="https://a.example">a</a><a href="https://b.example" target="_top" rel="opener">b</a>' +
        '<map><area href="https://c.example" target="_self"></map><a name="anchor-without-href">n</a>'
    );
    const doc = new DOMParser().parseFromString(out, "text/html");
    const links = [...doc.querySelectorAll("a[href], area[href]")];
    expect(links).toHaveLength(3);
    for (const el of links) {
      expect(el.getAttribute("target")).toBe("_blank");
      expect(el.getAttribute("rel")).toBe("noopener noreferrer");
    }
    expect(doc.querySelector("a[name]")!.hasAttribute("target")).toBe(false);
  });

  it("drops a sender <base> so it cannot re-point links or outrank ours", () => {
    const out = buildSandboxedHtml('<html><head><base href="https://evil.example/" target="_self"></head><body><a href="x">x</a></body></html>', true);
    expect(out).not.toContain("evil.example");
    expect((out.match(/<base\b/g) ?? []).length).toBe(1);
  });

  it("rewrites links without a DOM (SSR fallback)", async () => {
    const original = globalThis.DOMParser;
    // @ts-expect-error simulate a non-DOM environment
    delete globalThis.DOMParser;
    try {
      const out = rewriteLinks('<base href="https://evil.example/"><a href="https://a.example" target=_top rel=opener>a</a><a href=/b>b</a>');
      expect(out).not.toContain("evil.example");
      expect(out).not.toContain("_top");
      expect(out).not.toContain("opener>");
      expect(out.match(/target="_blank" rel="noopener noreferrer"/g)).toHaveLength(2);
    } finally {
      globalThis.DOMParser = original;
    }
  });

  it("keeps the sandbox free of script and same-origin capabilities", () => {
    expect(EMAIL_IFRAME_SANDBOX).toContain("allow-popups");
    expect(EMAIL_IFRAME_SANDBOX).toContain("allow-popups-to-escape-sandbox");
    expect(EMAIL_IFRAME_SANDBOX).not.toContain("allow-scripts");
    expect(EMAIL_IFRAME_SANDBOX).not.toContain("allow-same-origin");
    expect(EMAIL_IFRAME_SANDBOX).not.toContain("allow-top-navigation");
  });

  it("does not let a sender's markup execute or load anything while rewriting", () => {
    // DOMParser output is inert; the rewrite must not change that the CSP is first.
    const out = buildSandboxedHtml('<img src="https://t.example/p.gif" onerror="alert(1)"><script>alert(2)</script>', true);
    expect(out.indexOf("Content-Security-Policy")).toBeLessThan(out.indexOf("t.example"));
    expect(out).toContain("default-src 'none'");
  });
});
