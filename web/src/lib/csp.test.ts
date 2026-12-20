import { describe, it, expect } from "vitest";
import { buildCsp, generateNonce } from "./csp";

const base = { apiUrl: "https://api.example.com/api/v1", wsUrl: "wss://api.example.com/api/v1/ws" };

function directives(csp: string) {
  return Object.fromEntries(
    csp.split(";").map((d) => d.trim()).filter(Boolean).map((d) => {
      const [name, ...values] = d.split(/\s+/);
      return [name, values];
    })
  );
}

describe("buildCsp", () => {
  it("uses a nonce with strict-dynamic and no unsafe script sources in production", () => {
    const d = directives(buildCsp({ ...base, nonce: "abc123==", isDev: false }));
    expect(d["script-src"]).toEqual(["'self'", "'nonce-abc123=='", "'strict-dynamic'"]);
    expect(d["script-src"]).not.toContain("'unsafe-inline'");
    expect(d["script-src"]).not.toContain("'unsafe-eval'");
  });

  it("allows eval only in development", () => {
    const d = directives(buildCsp({ ...base, nonce: "n", isDev: true }));
    expect(d["script-src"]).toContain("'unsafe-eval'");
  });

  it("keeps the other directives", () => {
    const d = directives(buildCsp({ ...base, nonce: "n", isDev: false }));
    expect(d["default-src"]).toEqual(["'self'"]);
    expect(d["style-src"]).toEqual(["'self'", "'unsafe-inline'"]);
    expect(d["img-src"]).toEqual(["'self'", "https:", "data:", "blob:"]);
    expect(d["font-src"]).toEqual(["'self'", "data:"]);
    expect(d["frame-src"]).toEqual(["'self'"]);
    expect(d["object-src"]).toEqual(["'none'"]);
    expect(d["base-uri"]).toEqual(["'self'"]);
    expect(d["form-action"]).toEqual(["'self'"]);
    expect(d["frame-ancestors"]).toEqual(["'none'"]);
    expect(d["connect-src"]).toEqual([
      "'self'",
      "https://api.example.com/api/v1",
      "wss://api.example.com/api/v1/ws",
      "https://api.example.com",
      "wss://api.example.com",
    ]);
  });
});

describe("generateNonce", () => {
  it("is unique, 128-bit and header-safe", () => {
    const a = generateNonce();
    const b = generateNonce();
    expect(a).not.toBe(b);
    expect(a).toMatch(/^[A-Za-z0-9+/]{22}==$/);
  });
});
