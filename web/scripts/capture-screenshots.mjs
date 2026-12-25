#!/usr/bin/env node
// Captures the product screenshots in web/public/screenshots from a running
// BurnerByte stack seeded with scripts/seed-demo.mjs. See "Product
// screenshots" in CONTRIBUTING.md for the whole procedure.
//
//   node web/scripts/capture-screenshots.mjs            # every shot
//   node web/scripts/capture-screenshots.mjs home email # only these
//
// Settings (environment, all optional):
//   BASE_URL       the web app, default http://localhost:3000
//   DEMO_EMAIL     default morgan@acme.test (the seeded owner)
//   DEMO_PASSWORD  default the seed script's local default
//   OUT_DIR        default web/public/screenshots
//
// Needs Playwright with Chromium (`npm i -g playwright && npx playwright
// install chromium`); it is not a dependency of the web app. Every shot is
// the 1440x900 viewport at device scale factor 2, i.e. 2880x1800 pixels.

import { createRequire } from "node:module";
import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const { chromium } = loadPlaywright();

// Playwright is not a dependency of the web app. It is found next to this
// script (a local install) or among the global npm packages, which Node does
// not search on its own unless NODE_PATH points there.
function loadPlaywright() {
  const from = [import.meta.url];
  try {
    from.push(path.join(execFileSync("npm", ["root", "-g"], { encoding: "utf8" }).trim(), "noop.js"));
  } catch {
    // npm not on PATH: only the local install can be used.
  }
  for (const f of from) {
    try {
      return createRequire(f)("playwright");
    } catch {
      // not installed there
    }
  }
  console.error("capture-screenshots: Playwright not found. Install it with `npm i -g playwright && npx playwright install chromium`.");
  process.exit(1);
}

const BASE = (process.env.BASE_URL || "http://localhost:3000").replace(/\/$/, "");
const EMAIL = process.env.DEMO_EMAIL || "morgan@acme.test";
const PASSWORD = process.env.DEMO_PASSWORD || "Demo-Passw0rd!";
const OUT = process.env.OUT_DIR || path.join(path.dirname(fileURLToPath(import.meta.url)), "..", "public", "screenshots");
const ONLY = new Set(process.argv.slice(2));

// A regular desktop browser, so the session list shows "Chrome on macOS"
// rather than a headless user agent.
const USER_AGENT = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
const CONTEXT = { viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, userAgent: USER_AGENT, colorScheme: "light", locale: "en-US", timezoneId: "UTC" };

const wanted = (name) => ONLY.size === 0 || ONLY.has(name);
const problems = [];

function watch(page) {
  page.on("pageerror", (e) => problems.push(`[${page.url()}] page error: ${e.message.slice(0, 200)}`));
  page.on("console", (m) => { if (m.type() === "error" && !/status of 401/.test(m.text())) problems.push(`[${page.url()}] console: ${m.text().slice(0, 200)}`); });
  page.on("response", (r) => {
    // A full page load starts without an access token (it is kept in memory
    // only): the first /auth/me answers 401 and the app refreshes. Expected.
    if (r.status() === 401 && r.url().endsWith("/auth/me")) return;
    if (r.status() >= 400 && !r.url().includes("/_next/")) problems.push(`[${page.url()}] HTTP ${r.status()} ${r.request().method()} ${r.url()}`);
  });
}

// Settles the page: network quiet, fonts loaded, no animations running, and
// toasts and the Next.js dev indicator out of the frame.
async function settle(page, extra = 800) {
  // Pages that poll never go fully idle; a few quiet seconds are enough.
  await page.waitForLoadState("networkidle", { timeout: 4000 }).catch(() => {});
  await page.evaluate(() => document.fonts.ready);
  await page.addStyleTag({
    content: `*,*::before,*::after{animation-duration:0s!important;animation-delay:0s!important;transition:none!important;caret-color:transparent!important}
      [data-sonner-toaster],nextjs-portal{display:none!important}`,
  });
  await page.waitForTimeout(extra);
}

async function shot(page, name) {
  await page.mouse.move(0, 899);
  await page.screenshot({ path: path.join(OUT, `${name}.png`), animations: "disabled" });
  console.log(`captured ${name}.png`);
}

async function go(page, route) {
  await page.goto(BASE + route, { waitUntil: "domcontentloaded" });
  await settle(page);
}

// Pages scoped to one team open on the first team; show Platform, where the
// seed put the webhooks and most API keys.
async function pickTeam(page, name) {
  const trigger = page.getByRole("combobox").first();
  if (!(await trigger.count()) || (await trigger.innerText()).trim() === name) return;
  await trigger.click();
  await page.getByRole("option", { name }).click();
  await page.evaluate(() => (document.activeElement instanceof HTMLElement) && document.activeElement.blur());
  await settle(page, 1200);
}

async function signIn(page) {
  await page.goto(BASE + "/login", { waitUntil: "domcontentloaded" });
  await page.getByLabel(/^Email/i).fill(EMAIL);
  await page.getByLabel(/^Password/i).fill(PASSWORD);
  await page.getByRole("button", { name: /^Sign in$/i }).click();
  // A full session list asks which session to end; the oldest goes.
  const conflict = page.getByRole("button", { name: /Sign Out & Continue/i });
  await Promise.race([
    page.waitForURL((u) => !u.pathname.startsWith("/login"), { timeout: 20000 }),
    conflict.first().waitFor({ timeout: 20000 }).then(() => conflict.first().click()),
  ]);
  await page.waitForURL((u) => !u.pathname.startsWith("/login"), { timeout: 20000 });
  await settle(page, 1500);
}

async function main() {
  mkdirSync(OUT, { recursive: true });
  const browser = await chromium.launch();

  // ── signed out ──
  {
    const ctx = await browser.newContext(CONTEXT);
    const page = await ctx.newPage();
    watch(page);
    if (wanted("landing")) {
      await go(page, "/");
      await shot(page, "landing");
    }
    if (wanted("login")) {
      await go(page, "/login");
      await page.getByLabel(/^Email/i).fill(EMAIL);
      await page.getByLabel(/^Password/i).fill(PASSWORD);
      await page.evaluate(() => (document.activeElement instanceof HTMLElement) && document.activeElement.blur());
      await settle(page, 300);
      await shot(page, "login");
    }
    await ctx.close();
  }

  // ── signed in as the seeded owner ──
  const ctx = await browser.newContext(CONTEXT);
  const page = await ctx.newPage();
  watch(page);
  await signIn(page);

  if (wanted("home")) {
    await go(page, "/");
    await shot(page, "home");
  }

  if (wanted("inbox") || wanted("email")) {
    await go(page, "/");
    const card = page.locator("text=signup-flow@").first();
    await card.waitFor();
    // Open the signup-flow inbox from its card.
    const cardRoot = card.locator(`xpath=ancestor::*[.//*[normalize-space(text())="Open"]][1]`);
    await cardRoot.getByText("Open", { exact: true }).click();
    await page.waitForURL(/\/inboxes\//);
    await settle(page, 1200);
    if (wanted("inbox")) await shot(page, "inbox");
    if (wanted("email")) {
      await page.getByText("Confirm your email address").first().click();
      await settle(page, 1500);
      await shot(page, "email");
    }
  }

  const simple = [
    ["dashboard", "/dashboard"],
    ["domains", "/domains"],
    ["teams", "/teams"],
    ["analytics", "/analytics"],
    ["audit", "/audit"],
    ["webhooks", "/webhooks", "Platform"],
    ["api-keys", "/api-keys", "Platform"],
    ["sessions", "/profile/sessions"],
  ];
  for (const [name, route, team] of simple) {
    if (!wanted(name)) continue;
    await go(page, route);
    if (team) await pickTeam(page, team);
    await settle(page, 1200);
    await shot(page, name);
  }

  // Settings sections are pages of their own (/settings?section=…), listed
  // in the settings navigation.
  if (wanted("settings")) {
    await go(page, "/settings?section=system");
    await settle(page, 1200);
    await shot(page, "settings");
  }

  if (wanted("roles")) {
    await go(page, "/settings?section=roles");
    // Org roles: the custom "Auditor" role next to the built-in ones, with
    // each role's share of the permissions it can hold.
    await settle(page, 1200);
    await shot(page, "roles");
  }

  if (wanted("storage")) {
    // The seeded owner is the platform owner: the providers with their
    // usage, after a connection test of the first one so its last test is
    // fresh. Escape dismisses the test's notification.
    await go(page, "/settings?section=storage");
    await page.getByRole("button", { name: /^Test$/ }).first().click().catch(() => {});
    await page.waitForTimeout(3000);
    await page.keyboard.press("Escape");
    await settle(page, 1200);
    await shot(page, "storage");
  }

  // Sign out, so repeated runs do not pile up sessions for the demo user.
  await page.getByRole("button", { name: /sign out|log out/i }).last().click().catch(() => {});
  await page.waitForTimeout(1500);
  await browser.close();
  if (problems.length) {
    console.log(`\n${problems.length} problem(s) seen while capturing:`);
    for (const p of [...new Set(problems)]) console.log("  " + p);
    process.exitCode = 1;
  }
}

main().catch((e) => { console.error(e); process.exit(1); });
