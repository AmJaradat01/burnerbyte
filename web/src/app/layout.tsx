import type { Metadata } from "next";
import { GeistSans } from "geist/font/sans";
import { GeistMono } from "geist/font/mono";
import "./globals.css";
import { Providers } from "@/components/providers";
import { AppShell } from "@/components/layout/app-shell";
import { ServiceWorkerRegister } from "@/components/sw-register";
import { headers } from "next/headers";

/**
 * BurnerByte is self-hosted software, so no page of an instance is ever meant
 * for search engines: every page says noindex here, and next.config.mjs sends
 * the same in an X-Robots-Tag header on every response. There is deliberately
 * no description, keywords, structured data or social-card metadata.
 */
export const metadata: Metadata = {
  title: {
    default: "BurnerByte",
    template: "%s — BurnerByte",
  },
  applicationName: "BurnerByte",
  icons: {
    icon: "/favicon.svg",
  },
  manifest: "/manifest.json",
  robots: {
    index: false,
    follow: false,
    noarchive: true,
    nosnippet: true,
    noimageindex: true,
    googleBot: {
      index: false,
      follow: false,
      noarchive: true,
      nosnippet: true,
      noimageindex: true,
    },
  },
};

export default async function RootLayout({ children }: { children: React.ReactNode }) {
  // Next.js stamps the per-request CSP nonce from src/proxy.ts on every
  // script it emits. Reading request headers makes every page dynamically
  // rendered, which nonces require: a prerendered page could not carry a
  // nonce that changes per request.
  await headers();

  return (
    <html lang="en" dir="ltr">
      <body className={`${GeistSans.variable} ${GeistMono.variable} antialiased`} suppressHydrationWarning>
        <Providers>
          <AppShell>{children}</AppShell>
          <ServiceWorkerRegister />
        </Providers>
      </body>
    </html>
  );
}
