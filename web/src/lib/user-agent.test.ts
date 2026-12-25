import { describe, expect, it } from "vitest";
import { parseUserAgent } from "./user-agent";

// Real User-Agent strings and the labels the session lists show for them
// (the same labels the earlier parser produced).
const cases: [string, string, { browser: string; os: string; device: string }][] = [
  ["Chrome on Windows 10", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", { browser: "Chrome", os: "Windows 10", device: "desktop" }],
  ["Edge on Windows 10", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0", { browser: "Edge", os: "Windows 10", device: "desktop" }],
  ["Firefox on Windows 10", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0", { browser: "Firefox", os: "Windows 10", device: "desktop" }],
  ["Chrome on Windows 7", "Mozilla/5.0 (Windows NT 6.1; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/109.0.0.0 Safari/537.36", { browser: "Chrome", os: "Windows 7", device: "desktop" }],
  ["Firefox on Windows 8.1", "Mozilla/5.0 (Windows NT 6.3; Win64; x64; rv:115.0) Gecko/20100101 Firefox/115.0", { browser: "Firefox", os: "Windows 8.1", device: "desktop" }],
  ["Chrome on macOS", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", { browser: "Chrome", os: "macOS 10.15.7", device: "desktop" }],
  ["Safari on macOS", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15", { browser: "Safari", os: "macOS 10.15.7", device: "desktop" }],
  ["Firefox on macOS", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0", { browser: "Firefox", os: "macOS 10.15", device: "desktop" }],
  ["Edge on macOS", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0", { browser: "Edge", os: "macOS 10.15.7", device: "desktop" }],
  ["Chrome on Linux", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", { browser: "Chrome", os: "Linux", device: "desktop" }],
  ["Firefox on Linux", "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", { browser: "Firefox", os: "Linux", device: "desktop" }],
  ["Firefox on Ubuntu", "Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", { browser: "Firefox", os: "Ubuntu", device: "desktop" }],
  ["Edge on Linux", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0", { browser: "Edge", os: "Linux", device: "desktop" }],
  ["Safari on iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1", { browser: "Mobile Safari", os: "iOS 18.1", device: "mobile" }],
  ["Chrome on iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_4_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1", { browser: "Mobile Chrome", os: "iOS 17.4.1", device: "mobile" }],
  ["Firefox on iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/133.0 Mobile/15E148 Safari/605.1.15", { browser: "Mobile Firefox", os: "iOS 18.1", device: "mobile" }],
  ["Edge on iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) EdgiOS/131.0.2903.68 Version/18.0 Mobile/15E148 Safari/604.1", { browser: "Edge", os: "iOS 18.1", device: "mobile" }],
  ["Safari on iPad", "Mozilla/5.0 (iPad; CPU OS 17_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.7 Mobile/15E148 Safari/604.1", { browser: "Mobile Safari", os: "iOS 17.7", device: "tablet" }],
  ["Chrome on Android (Pixel)", "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.81 Mobile Safari/537.36", { browser: "Mobile Chrome", os: "Android 14", device: "mobile" }],
  ["Chrome on Android (reduced UA)", "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36", { browser: "Mobile Chrome", os: "Android 10", device: "mobile" }],
  ["Firefox on Android", "Mozilla/5.0 (Android 14; Mobile; rv:133.0) Gecko/133.0 Firefox/133.0", { browser: "Mobile Firefox", os: "Android 14", device: "mobile" }],
  ["Samsung Internet", "Mozilla/5.0 (Linux; Android 14; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/26.0 Chrome/122.0.0.0 Mobile Safari/537.36", { browser: "Samsung Internet", os: "Android 14", device: "mobile" }],
  ["Edge on Android", "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36 EdgA/131.0.0.0", { browser: "Edge", os: "Android 10", device: "mobile" }],
  ["Chrome on an Android tablet", "Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", { browser: "Chrome", os: "Android 13", device: "tablet" }],
  ["Opera on Windows", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 OPR/115.0.0.0", { browser: "Opera", os: "Windows 10", device: "desktop" }],
  ["Headless Chrome (Playwright)", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/131.0.6778.33 Safari/537.36", { browser: "Chrome Headless", os: "Linux", device: "desktop" }],
  ["Chrome on ChromeOS", "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", { browser: "Chrome", os: "Chrome OS 14541.0.0", device: "desktop" }],
  ["curl", "curl/8.5.0", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["Go net/http", "Go-http-client/1.1", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["python-requests", "python-requests/2.32.3", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["Postman", "PostmanRuntime/7.43.0", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["Node fetch", "node", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["BurnerByte webhook client", "BurnerByte-Webhook/1", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["Wget", "Wget/1.21.4", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["empty", "", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
  ["not a browser", "something unparseable", { browser: "Unknown browser", os: "Unknown OS", device: "desktop" }],
];

describe("parseUserAgent", () => {
  it.each(cases)("%s", (_label, ua, want) => {
    expect(parseUserAgent(ua)).toEqual(want);
  });

  it("falls back for a missing User-Agent", () => {
    const unknown = { browser: "Unknown browser", os: "Unknown OS", device: "desktop" };
    expect(parseUserAgent(undefined)).toEqual(unknown);
    expect(parseUserAgent(null)).toEqual(unknown);
  });
});
