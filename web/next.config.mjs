import createNextIntlPlugin from 'next-intl/plugin';

const withNextIntl = createNextIntlPlugin('./src/i18n/request.ts');

/** @type {import('next').NextConfig} */
const config = {
  output: 'standalone',
  async headers() {
    const siteUrl = process.env.NEXT_PUBLIC_SITE_URL || 'https://burnerbyte.com';
    const apiUrl = process.env.NEXT_PUBLIC_API_URL || 'http://localhost:8080/api/v1';

    // Content-Security-Policy is not set here: it carries a per-request
    // script nonce, so src/proxy.ts builds it (see src/lib/csp.ts).

    const securityHeaders = [
      { key: 'X-Frame-Options', value: 'DENY' },
      { key: 'X-Content-Type-Options', value: 'nosniff' },
      { key: 'Referrer-Policy', value: 'strict-origin-when-cross-origin' },
      { key: 'X-XSS-Protection', value: '0' },
      { key: 'Permissions-Policy', value: 'camera=(), microphone=(), geolocation=()' },
    ];

    return [
      {
        source: '/(.*)',
        headers: securityHeaders,
      },
      {
        source: '/',
        headers: [
          ...securityHeaders,
          {
            key: 'Link',
            value: `</.well-known/api-catalog>; rel="api-catalog", <${siteUrl}/docs/api>; rel="service-doc", <${apiUrl}/docs/openapi.json>; rel="service-desc"`,
          },
        ],
      },
    ];
  },
};

export default withNextIntl(config);
