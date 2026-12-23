import { defineConfig, devices } from "@playwright/test";
import { WEB_URL } from "./fixtures/env";

const CI = !!process.env.CI;

export default defineConfig({
  testDir: "./tests",
  // Every test builds its own users, team and domain (fixtures/test.ts), so
  // tests run in parallel and in any order.
  fullyParallel: true,
  forbidOnly: CI,
  // A failure is a failure locally; CI allows one retry, which records a trace.
  retries: CI ? 1 : 0,
  workers: process.env.E2E_WORKERS ? Number(process.env.E2E_WORKERS) : CI ? 3 : 4,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: CI
    ? [["list"], ["github"], ["html", { open: "never" }]]
    : [["list"], ["html", { open: "never" }]],
  use: {
    baseURL: WEB_URL,
    trace: CI ? "on-first-retry" : "off",
    screenshot: "only-on-failure",
    video: "off",
    // Pin what the app formats: dates, numbers and the time zone.
    locale: "en-US",
    timezoneId: "UTC",
  },
  projects: [
    // Completes the first-run wizard on the fresh install and records the
    // platform owner, whom every other test's fixtures act through.
    { name: "setup", testMatch: /.*\.setup\.ts/ },
    {
      name: "desktop",
      dependencies: ["setup"],
      testIgnore: [/.*\.setup\.ts/, /mobile\.spec\.ts/],
      use: { ...devices["Desktop Chrome"], viewport: { width: 1440, height: 900 } },
    },
    {
      name: "mobile",
      dependencies: ["setup"],
      testMatch: /mobile\.spec\.ts/,
      use: { ...devices["Pixel 7"] },
    },
  ],
});
