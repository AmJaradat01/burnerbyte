// Pages with a loading placeholder keep their layout when the data arrives:
// the header and the blocks under it stay where the placeholder put them,
// whether the list turns out empty, short or longer than a page, on a wide
// screen and on a phone. Every animation frame from the first paint of the
// page's title to the loaded page is recorded (the route's placeholder, the
// page's own placeholder while permissions and the list load, then the
// loaded page), and the browser's layout-shift entries for the page content
// are collected; the list responses are held back a little so the
// placeholders are on screen long enough to see.

import type { Locator, Page } from "@playwright/test";
import { test, expect, type World } from "../fixtures/test";
import { WEB_URL, WEBHOOK_HOST } from "../fixtures/env";

interface Box { top: number; left: number; width: number; height: number }
interface Frame { loading: boolean; header: Box; blocks: Box[] }
interface Shift { value: number; node: string; from: number; to: number }
interface Recording { frames: Frame[]; shifts: Shift[] }

// Runs in the page. Records, per animation frame, the box of the page header
// (the block holding the page title) and of each visible block after it,
// and whether a placeholder shape is visible; plus every layout shift of an
// element in the page content once the page's title is on screen. The footer is left out of the shifts: it
// sits under the content, so it follows the length of the list.
function record(title: string) {
  const rec: Recording = { frames: [], shifts: [] };
  (window as unknown as { __layout: Recording }).__layout = rec;
  const main = () => document.getElementById("main-content");
  const visible = (el: Element) => el.checkVisibility({ visibilityProperty: true, opacityProperty: false });
  const box = (el: Element): Box => {
    const r = el.getBoundingClientRect();
    const half = (n: number) => Math.round(n * 2) / 2;
    return { top: half(r.top), left: half(r.left), width: half(r.width), height: half(r.height) };
  };
  new PerformanceObserver((list) => {
    for (const entry of list.getEntries() as unknown as {
      startTime: number;
      value: number;
      hadRecentInput: boolean;
      sources?: { node?: Node; previousRect: DOMRectReadOnly; currentRect: DOMRectReadOnly }[];
    }[]) {
      // Only shifts on the page under test: none from the page it was
      // opened from, while that was still on screen.
      if (entry.hadRecentInput || startedAt === undefined || entry.startTime < startedAt) continue;
      for (const s of entry.sources ?? []) {
        const el = s.node?.nodeType === Node.ELEMENT_NODE ? (s.node as Element) : s.node?.parentElement;
        if (!el || !main()?.contains(el) || el.closest("footer")) continue;
        rec.shifts.push({
          value: entry.value,
          node: `${el.tagName.toLowerCase()}.${String(el.className).split(" ").slice(0, 3).join(".")}`,
          from: s.previousRect.top,
          to: s.currentRect.top,
        });
      }
    }
  }).observe({ type: "layout-shift", buffered: true });
  let last = "";
  let startedAt: number | undefined;
  const tick = () => {
    const titleEl = [...(main()?.querySelectorAll(".text-headline") ?? [])].find((e) => e.textContent?.trim() === title);
    if (titleEl) {
      const header = titleEl.closest("header") ?? titleEl.parentElement!.parentElement!;
      const blocks: Box[] = [];
      for (let el = header.nextElementSibling; el; el = el.nextElementSibling) {
        if (visible(el) && el.getBoundingClientRect().height > 0) blocks.push(box(el));
      }
      const loading = [...main()!.querySelectorAll('[data-slot="skeleton"]')].some(visible);
      const frame: Frame = { loading, header: box(header), blocks };
      const key = JSON.stringify(frame);
      if (key !== last) {
        startedAt ??= performance.now();
        rec.frames.push(frame);
        last = key;
      }
    }
    requestAnimationFrame(tick);
  };
  requestAnimationFrame(tick);
}

const pick = (b: Box) => ({ top: b.top, left: b.left, width: b.width });
const bottom = (b: Box) => b.top + b.height;

/**
 * Nothing moved between the placeholders and the loaded page: the header
 * keeps its box, and each loaded block starts where a placeholder block
 * started (blocks can be added only below everything the placeholder
 * covered, such as the pagination). A placeholder block with no loaded block
 * at its place is allowed only under an empty state that took over the
 * placeholder's room: it starts at an earlier placeholder block and reaches
 * at least as far down as the placeholder did.
 */
function expectNoShift(rec: Recording) {
  const { frames, shifts } = rec;
  expect(frames.some((f) => f.loading), `a placeholder was on screen: ${JSON.stringify(frames)}`).toBe(true);
  const loaded = frames[frames.length - 1];
  expect(loaded.loading, "the page finished loading").toBe(false);
  expect(loaded.blocks.length).toBeGreaterThan(0);
  for (const f of frames) {
    const at = `${JSON.stringify(f)}\nloaded: ${JSON.stringify(loaded)}`;
    expect(f.header, `header in ${at}`).toEqual(loaded.header);
    expect(pick(f.blocks[0]), `first block in ${at}`).toEqual(pick(loaded.blocks[0]));
    if (!f.loading) continue;
    const end = bottom(f.blocks[f.blocks.length - 1]);
    for (const b of loaded.blocks) {
      if (b.top >= end - 0.5) continue;
      expect(f.blocks.map(pick), `loaded block at ${b.top} has a placeholder block at its place in ${at}`).toContainEqual(pick(b));
    }
    for (const p of f.blocks) {
      if (loaded.blocks.some((b) => b.top === p.top)) continue;
      const room = loaded.blocks.find((b) => b.top < p.top && bottom(b) >= end - 0.5 && f.blocks.some((q) => q.top === b.top));
      expect(room, `placeholder block at ${p.top} is taken over by an empty state keeping the room in ${at}`).toBeTruthy();
    }
  }
  expect(shifts, "layout shifts in the page content").toEqual([]);
}

/** Holds each matching response back, so the placeholders stay on screen. */
async function slow(page: Page, url: RegExp, ms = 700) {
  await page.route(url, async (route) => {
    await new Promise((r) => setTimeout(r, ms));
    await route.fallback();
  });
}

async function readRecording(page: Page, loaded: Locator): Promise<Recording> {
  await expect(loaded).toBeVisible({ timeout: 20_000 });
  // A few more frames, for anything that would still move after it.
  await page.waitForTimeout(600);
  return page.evaluate(() => (window as unknown as { __layout: Recording }).__layout);
}

/** Loads the page from scratch, as a reload or a typed address does. */
async function hardLoad(page: Page, path: string, title: string, api: RegExp, loaded: Locator) {
  await slow(page, api);
  await page.addInitScript(record, title);
  await page.goto(path);
  return readRecording(page, loaded);
}

/** Opens the page from inside the app with the command palette, as a
 *  sidebar link does: the route's own placeholder (loading.tsx) first. */
async function clientLoad(page: Page, path: string, title: string, api: RegExp, loaded: Locator) {
  await slow(page, api);
  await slow(page, new RegExp(`^${WEB_URL}${path}\\?_rsc=`));
  await page.evaluate(record, title);
  await page.keyboard.press("ControlOrMeta+k");
  const palette = page.getByRole("dialog", { name: "Command palette" });
  await palette.getByRole("combobox").fill(title);
  await expect(palette.getByRole("option", { name: new RegExp(title) }).first()).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`${path}$`));
  return readRecording(page, loaded);
}

/** Switches to another organization with the switcher (in the menu on phones). */
async function switchOrg(page: Page, name: string) {
  const menu = page.getByRole("button", { name: "Open menu" });
  const switcher = page.getByRole("button", { name: /Switch organization/ }).first();
  // Below the md breakpoint (768 px) the switcher is in the menu. Decided by
  // the viewport, not by whether the menu button is on screen at a given
  // moment: during the switch the page re-renders, and such a check could
  // take a phone for a wide screen.
  const phone = (page.viewportSize()?.width ?? 0) < 768;
  if (phone) await menu.click();
  await switcher.click();
  await page.getByRole("menuitem", { name }).click();
  // Switching opens the home page of the organization switched to.
  await expect(page).toHaveURL(`${WEB_URL}/`);
  const sheet = page.getByRole("dialog", { name: "Navigation" });
  const current = page.getByRole("button", { name: `Organization: ${name}. Switch organization` }).first();
  if (phone) {
    // The menu closes itself when the route changes; open it once that is done.
    await expect(async () => {
      if (!(await sheet.isVisible())) await menu.click({ timeout: 1_000 });
      await expect(current).toBeVisible({ timeout: 1_000 });
    }).toPass();
    await page.keyboard.press("Escape");
    await expect(sheet).toBeHidden();
  } else {
    await expect(current).toBeVisible();
  }
}

const API = {
  keys: /\/api\/v1\/orgs\/[^/]+\/teams\/[^/]+\/api-keys\?/,
  webhooks: /\/api\/v1\/orgs\/[^/]+\/teams\/[^/]+\/webhooks\?/,
  domains: /\/api\/v1\/orgs\/[^/]+\/domains\?/,
  teams: /\/api\/v1\/orgs\/[^/]+\/teams\?/,
  audit: /\/api\/v1\/orgs\/[^/]+\/audit/,
  inboxes: /\/api\/v1\/inboxes\?/,
};

async function createKeys(world: World, n: number) {
  for (let i = 0; i < n; i++) {
    await world.user.client.post(`/orgs/${world.orgId}/teams/${world.team.id}/api-keys`, {
      name: `Layout key ${world.uid} ${i + 1}`,
      scopes: ["team.inboxes.view"],
    });
  }
}

const viewports = [
  { name: "desktop", use: { viewport: { width: 1440, height: 900 } } },
  { name: "phone", use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true } },
];

for (const vp of viewports) {
  test.describe(`no layout shift while loading, ${vp.name}`, () => {
    test.use(vp.use);

    // The team-scoped pages, as the lead of the world's team (an org admin
    // would see the first of every team in the organization).
    test.describe("API keys", () => {
      for (const nav of ["reload", "in-app"] as const) {
        const load = nav === "reload" ? hardLoad : clientLoad;
        const start = async (page: Page) => {
          if (nav === "in-app") {
            await page.goto("/inboxes");
            await expect(page.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();
          }
        };

        test(`no keys (${nav})`, async ({ signedIn: page }) => {
          await start(page);
          const rec = await load(page, "/api-keys", "API Keys", API.keys, page.getByText("No API keys"));
          expectNoShift(rec);
        });

        test(`two keys (${nav})`, async ({ signedIn: page, world }) => {
          await createKeys(world, 2);
          await start(page);
          const rec = await load(page, "/api-keys", "API Keys", API.keys,
            page.getByRole("button", { name: `View API key Layout key ${world.uid} 2` }));
          expectNoShift(rec);
          await expect(page.getByRole("button", { name: /^View API key / })).toHaveCount(2);
        });

        test(`more keys than a page holds (${nav})`, async ({ signedIn: page, world }) => {
          await createKeys(world, 23);
          await start(page);
          const rec = await load(page, "/api-keys", "API Keys", API.keys, page.getByText("Page 1 of 2"));
          expectNoShift(rec);
          await expect(page.getByRole("button", { name: /^View API key / })).toHaveCount(20);
        });
      }

    });

    test("webhooks, none", async ({ signedIn: page }) => {
      const rec = await hardLoad(page, "/webhooks", "Webhooks", API.webhooks, page.getByText("No webhooks"));
      expectNoShift(rec);
    });

    test("webhooks, one", async ({ signedIn: page, world }) => {
      test.skip(!WEBHOOK_HOST, "a webhook needs an address the stack allows (E2E_WEBHOOK_HOST)");
      const url = `https://${WEBHOOK_HOST}/hooks/layout-${world.uid}`;
      await world.user.client.post(`/orgs/${world.orgId}/teams/${world.team.id}/webhooks`, { url, events: ["email.received"] });
      const rec = await hardLoad(page, "/webhooks", "Webhooks", API.webhooks, page.getByText(url).locator("visible=true").first());
      expectNoShift(rec);
    });

    test.describe("organization pages, as an org admin", () => {
      test.use({ orgRole: "admin" });

      test("domains and teams, with some", async ({ signedIn: page, world }) => {
        let rec = await hardLoad(page, "/domains", "Domains", API.domains, page.getByText(/^\d+ domains?$/));
        expectNoShift(rec);
        rec = await clientLoad(page, "/teams", "Teams", API.teams, page.getByText(/^\d+ teams?$/));
        expectNoShift(rec);
      });

      test("domains and teams, none (another organization)", async ({ signedIn: page, world }) => {
        const other = await world.secondOrg();
        await page.goto("/inboxes");
        await expect(page.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();
        await switchOrg(page, other.name);
        let rec = await clientLoad(page, "/domains", "Domains", API.domains, page.getByRole("heading", { name: "No domains yet" }));
        expectNoShift(rec);
        rec = await clientLoad(page, "/teams", "Teams", API.teams, page.getByRole("heading", { name: "No teams yet" }));
        expectNoShift(rec);
      });

      test("audit log", async ({ signedIn: page }) => {
        const rec = await hardLoad(page, "/audit", "Audit Log", API.audit, page.getByText(/ entries · /));
        expectNoShift(rec);
      });
    });

    test("inboxes, none and two", async ({ signedIn: page, world }) => {
      let rec = await hardLoad(page, "/inboxes", "Inboxes", API.inboxes, page.getByText("No active inboxes"));
      expectNoShift(rec);
      await world.newInbox(`layout-a-${world.uid}`);
      await world.newInbox(`layout-b-${world.uid}`);
      await page.unrouteAll();
      await page.goto("/api-keys");
      await expect(page.getByRole("heading", { name: "API Keys", level: 1 })).toBeVisible();
      rec = await clientLoad(page, "/inboxes", "Inboxes", API.inboxes, page.getByText(`layout-b-${world.uid}`).locator("visible=true").first());
      expectNoShift(rec);
    });
  });
}
