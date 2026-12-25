// A BurnerByte instance is self-hosted software and is never meant to be in
// search results: "/" is no public page, every response says noindex, and
// there is no search-engine metadata to find.

import { test, expect } from "../fixtures/test";
import { API_URL } from "../fixtures/env";

const WEB_NOINDEX = "noindex, nofollow, noarchive, nosnippet, noimageindex";
const API_NOINDEX = "noindex, nofollow, noarchive";
const API_ORIGIN = API_URL.replace(/\/api\/v1$/, "");

test.describe("no indexing", () => {
  test("/ sends a signed-out visitor to sign in", async ({ page }) => {
    await page.goto("/");
    await expect(page).toHaveURL(/\/login$/);
    await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    await expect(page).toHaveTitle("Sign in — BurnerByte");
  });

  test("/ is the home page once signed in", async ({ signedIn: page }) => {
    await page.goto("/");
    await expect(page.getByRole("button", { name: "Generate Email Address" })).toBeVisible();
    await expect(page).toHaveURL(/\/$/);
  });

  test("every page, asset and API response says noindex", async ({ request }) => {
    const html = await (await request.get("/login")).text();
    const asset = html.match(/\/_next\/static\/[^"']+\.js/)?.[0];
    expect(asset, "a static script on /login").toBeTruthy();

    for (const path of ["/", "/login", "/try", "/dashboard", "/setup", "/nowhere", "/robots.txt", "/manifest.json", "/favicon.svg", asset!]) {
      const res = await request.get(path, { maxRedirects: 0 });
      expect(res.headers()["x-robots-tag"], path).toBe(WEB_NOINDEX);
    }
    const notFound = await request.get("/nowhere");
    expect(notFound.status()).toBe(404);

    for (const url of [`${API_URL}/auth/sso-status`, `${API_URL}/docs`, `${API_URL}/no-such-route`, `${API_ORIGIN}/healthz`]) {
      const res = await request.get(url, { maxRedirects: 0 });
      expect(res.headers()["x-robots-tag"], url).toBe(API_NOINDEX);
    }
  });

  test("robots.txt allows crawling, so crawlers see the noindex, and names no sitemap", async ({ request }) => {
    const res = await request.get("/robots.txt");
    expect(res.status()).toBe(200);
    const body = await res.text();
    expect(body).toMatch(/User-Agent: \*/i);
    expect(body).toMatch(/Allow: \/\s*$/m);
    expect(body).not.toMatch(/Disallow/i);
    expect(body).not.toMatch(/Sitemap/i);
    expect((await request.get("/sitemap.xml")).status()).toBe(404);
  });

  for (const path of ["/login", "/try"]) {
    test(`${path} carries no search-engine metadata`, async ({ page }) => {
      await page.goto(path);
      await expectNoSearchMetadata(page);
    });
  }

  test.describe("as an org admin", () => {
    test.use({ orgRole: "admin" });

    test("/dashboard carries no search-engine metadata", async ({ signedIn: page }) => {
      await page.goto("/dashboard");
      await expect(page.getByRole("heading", { name: /^Good (morning|afternoon|evening)/ })).toBeVisible();
      await expect(page).toHaveTitle("Dashboard — BurnerByte");
      await expectNoSearchMetadata(page);
    });
  });
});

async function expectNoSearchMetadata(page: import("@playwright/test").Page) {
  await expect(page.locator('meta[name="robots"]')).toHaveAttribute("content", /noindex, nofollow/);
  await expect(page.locator('meta[name="googlebot"]')).toHaveAttribute("content", /noindex, nofollow/);
  await expect(page.locator('script[type="application/ld+json"]')).toHaveCount(0);
  await expect(page.locator('meta[property^="og:"]')).toHaveCount(0);
  await expect(page.locator('meta[name^="twitter:"]')).toHaveCount(0);
  await expect(page.locator('meta[name="keywords"]')).toHaveCount(0);
  await expect(page.locator('meta[name="description"]')).toHaveCount(0);
  await expect(page.locator('link[rel="canonical"]')).toHaveCount(0);
}
