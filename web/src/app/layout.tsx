import type { Metadata } from "next";
import { GeistSans } from "geist/font/sans";
import { GeistMono } from "geist/font/mono";
import "./globals.css";
import { Providers } from "@/components/providers";
import { AppShell } from "@/components/layout/app-shell";
import { ServiceWorkerRegister } from "@/components/sw-register";
import { headers } from "next/headers";

const SITE_URL = process.env.NEXT_PUBLIC_SITE_URL || "https://burnerbyte.com";
const SITE_DESCRIPTION =
  "Self-hosted temporary email platform. Create disposable inboxes, protect your privacy, and keep full control of your data.";

export const metadata: Metadata = {
  metadataBase: new URL(SITE_URL),
  title: {
    default: "BurnerByte",
    template: "%s — BurnerByte",
  },
  description: SITE_DESCRIPTION,
  applicationName: "BurnerByte",
  keywords: [
    "temporary email",
    "disposable email",
    "self-hosted email",
    "burner inbox",
    "privacy",
    "email testing",
    "source-available",
  ],
  icons: {
    icon: "/favicon.svg",
  },
  manifest: "/manifest.json",
  alternates: {
    canonical: "/",
  },
  openGraph: {
    title: "BurnerByte — disposable email on infrastructure you own",
    description: SITE_DESCRIPTION,
    url: SITE_URL,
    siteName: "BurnerByte",
    type: "website",
  },
  twitter: {
    card: "summary_large_image",
    title: "BurnerByte — disposable email on infrastructure you own",
    description: SITE_DESCRIPTION,
  },
};

// Structured data for rich results: a free, source-available, self-hosted app.
const jsonLd = {
  "@context": "https://schema.org",
  "@type": "SoftwareApplication",
  name: "BurnerByte",
  applicationCategory: "SecurityApplication",
  operatingSystem: "Linux, Docker",
  description: SITE_DESCRIPTION,
  url: SITE_URL,
  license: "https://github.com/AmJaradat01/burnerbyte/blob/main/LICENSE",
  offers: { "@type": "Offer", price: "0", priceCurrency: "USD" },
};

export default async function RootLayout({ children }: { children: React.ReactNode }) {
  // Per-request CSP nonce from src/proxy.ts. Reading request headers makes
  // every page dynamically rendered, which nonces require: a prerendered
  // page could not carry a nonce that changes per request.
  const nonce = (await headers()).get("x-nonce") ?? undefined;

  return (
    <html lang="en" dir="ltr">
      <body className={`${GeistSans.variable} ${GeistMono.variable} antialiased`} suppressHydrationWarning>
        <script
          type="application/ld+json"
          nonce={nonce}
          // "<" is escaped so the JSON can never close the script element.
          dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd).replace(/</g, "\\u003c") }}
        />
        <Providers>
          <AppShell>{children}</AppShell>
          <ServiceWorkerRegister />
        </Providers>
      </body>
    </html>
  );
}
