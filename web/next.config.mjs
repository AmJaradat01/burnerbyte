/** @type {import('next').NextConfig} */
const config = {
  output: 'standalone',
  async headers() {
    // Content-Security-Policy is not set here: it carries a per-request
    // script nonce, so src/proxy.ts builds it (see src/lib/csp.ts).

    const securityHeaders = [
      { key: 'X-Frame-Options', value: 'DENY' },
      { key: 'X-Content-Type-Options', value: 'nosniff' },
      { key: 'Referrer-Policy', value: 'strict-origin-when-cross-origin' },
      { key: 'X-XSS-Protection', value: '0' },
      { key: 'Permissions-Policy', value: 'camera=(), microphone=(), geolocation=()' },
      // BurnerByte is self-hosted software: no instance is ever meant to be in
      // search results. Sent on every response, static assets, the /try demo
      // and error pages included; robots.txt still allows crawling so that
      // crawlers can fetch a page and see this.
      { key: 'X-Robots-Tag', value: 'noindex, nofollow, noarchive, nosnippet, noimageindex' },
    ];

    return [
      {
        source: '/(.*)',
        headers: securityHeaders,
      },
    ];
  },
};

export default config;
