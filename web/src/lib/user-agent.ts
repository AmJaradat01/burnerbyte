import Bowser from "bowser";

/** What the session lists show for a session's User-Agent. */
export interface ParsedUserAgent {
  /** Browser name, e.g. "Chrome", "Mobile Safari", "Edge". */
  browser: string;
  /** OS name with its version when the agent states one, e.g. "Windows 10", "iOS 18.1". */
  os: string;
  /** "desktop", "mobile" or "tablet" (other platform types pass through). */
  device: string;
}

const UNKNOWN: ParsedUserAgent = { browser: "Unknown browser", os: "Unknown OS", device: "desktop" };

// Bowser's names, shortened to the ones the session lists have always shown.
const BROWSER_NAMES: Record<string, string> = {
  "Microsoft Edge": "Edge",
  "Samsung Internet for Android": "Samsung Internet",
};

// Browsers shown as "Mobile <name>" when the agent says it is on a phone or
// tablet build (the "Mobile" token), as in "Mobile Safari".
const MOBILE_PREFIXED = new Set(["Chrome", "Firefox", "Safari"]);

function browserName(ua: string, name: string | undefined): string {
  if (!name) return UNKNOWN.browser;
  if (/HeadlessChrome\//.test(ua)) return "Chrome Headless";
  if (MOBILE_PREFIXED.has(name) && /\bMobile\b/.test(ua)) return `Mobile ${name}`;
  return BROWSER_NAMES[name] ?? name;
}

function osLabel(ua: string, name: string | undefined, version: string | undefined, versionName: string | undefined): string {
  if (!name) return UNKNOWN.os;
  switch (name) {
    case "Windows":
      // Bowser reports the NT version ("NT 10.0") and the marketing name ("10").
      return versionName ? `Windows ${versionName}` : "Windows";
    case "Linux":
      return /\bUbuntu\b/.test(ua) ? "Ubuntu" : "Linux";
    case "Chrome OS": {
      const build = /\bCrOS \S+ ([\d.]+)/.exec(ua)?.[1];
      return build ? `Chrome OS ${build}` : "Chrome OS";
    }
    default:
      return version ? `${name} ${version}` : name;
  }
}

/**
 * Parses a session's User-Agent into the labels the session lists show.
 * Agents that are not browsers (curl, API clients, scripts) and empty values
 * fall back to "Unknown browser" / "Unknown OS" on a desktop.
 */
export function parseUserAgent(ua?: string | null): ParsedUserAgent {
  if (!ua) return { ...UNKNOWN };
  let parsed: Bowser.Parser.ParsedResult;
  try {
    parsed = Bowser.parse(ua);
  } catch {
    return { ...UNKNOWN };
  }
  const { browser, os, platform } = parsed;
  return {
    browser: browserName(ua, browser.name),
    os: osLabel(ua, os.name, os.version, os.versionName),
    device: platform.type || UNKNOWN.device,
  };
}
