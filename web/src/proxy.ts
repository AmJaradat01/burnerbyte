import { NextResponse, type NextRequest } from "next/server";
import { buildCsp, generateNonce } from "@/lib/csp";

/**
 * Per-request Content-Security-Policy with a fresh script nonce.
 *
 * Next.js reads the nonce from the request's Content-Security-Policy header
 * while rendering and stamps it on every script it emits; the root layout
 * reads x-nonce for the scripts it renders itself. The same policy is sent
 * on the response. The other security headers stay in next.config.mjs.
 */
export function proxy(request: NextRequest) {
  const nonce = generateNonce();
  const csp = buildCsp({
    nonce,
    isDev: process.env.NODE_ENV === "development",
    apiUrl: process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080/api/v1",
    wsUrl: process.env.NEXT_PUBLIC_WS_URL || "ws://localhost:8080/api/v1/ws",
  });

  const requestHeaders = new Headers(request.headers);
  requestHeaders.set("x-nonce", nonce);
  requestHeaders.set("Content-Security-Policy", csp);

  const response = NextResponse.next({ request: { headers: requestHeaders } });
  response.headers.set("Content-Security-Policy", csp);
  return response;
}

export const config = {
  matcher: [
    {
      // Everything except hashed build assets and the image optimizer, which
      // are not documents and never carry inline script.
      source: "/((?!_next/static|_next/image|favicon.ico).*)",
      // Router prefetches fetch RSC payloads, not documents.
      missing: [
        { type: "header", key: "next-router-prefetch" },
        { type: "header", key: "purpose", value: "prefetch" },
      ],
    },
  ],
};
