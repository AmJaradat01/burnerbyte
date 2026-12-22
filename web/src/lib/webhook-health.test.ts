import { describe, it, expect } from "vitest";
import {
  webhookHealth, failureStreakLabel, disableWarning, rotationOverlapActive,
  rotateSecretBody, createWebhookBody, updateWebhookBody,
  canEnableWebhook, secretUnavailableMessage,
} from "./webhook-health";
import type { Webhook } from "@/types";

const hook = (over: Partial<Webhook> = {}): Webhook => ({
  id: "w1", team_id: "t1", url: "https://example.com/h", events: ["email.received"], active: true,
  failure_count: 0, consecutive_failures: 0, disable_after: 20, created_at: "2026-01-01T00:00:00Z", ...over,
});

describe("webhookHealth", () => {
  it("uses the consecutive streak, not the lifetime failure count", () => {
    // Many failures in the past, working now.
    const h = webhookHealth(hook({ failure_count: 57, consecutive_failures: 0, last_status: 200 }));
    expect(h.state).toBe("healthy");
    const f = webhookHealth(hook({ failure_count: 3, consecutive_failures: 3, last_status: 500 }));
    expect(f.state).toBe("failing");
    expect(failureStreakLabel(f)).toBe("3 of 20 consecutive failures");
    expect(f.remaining).toBe(17);
  });

  it("warns before auto-disable", () => {
    expect(disableWarning(webhookHealth(hook({ consecutive_failures: 3 })))).toBeNull();
    expect(disableWarning(webhookHealth(hook({ consecutive_failures: 15 })))).toBe("5 more failed deliveries disable this webhook automatically.");
    expect(disableWarning(webhookHealth(hook({ consecutive_failures: 19 })))).toBe("1 more failed delivery disables this webhook automatically.");
    expect(disableWarning(webhookHealth(hook({ consecutive_failures: 2, disable_after: 3 })))).toBe("1 more failed delivery disables this webhook automatically.");
  });

  it("never warns when auto-disable is off", () => {
    const h = webhookHealth(hook({ consecutive_failures: 500, disable_after: 0 }));
    expect(h.remaining).toBeNull();
    expect(disableWarning(h)).toBeNull();
    expect(failureStreakLabel(h)).toBe("500 consecutive failures");
  });

  it("distinguishes manual, automatic and secret problems", () => {
    expect(webhookHealth(hook({ active: false })).state).toBe("disabled");
    expect(webhookHealth(hook({ active: false, disabled_reason: "x" })).state).toBe("auto-disabled");
    expect(webhookHealth(hook({ secret_unavailable: true })).state).toBe("secret-unavailable");
    expect(webhookHealth(hook()).state).toBe("idle");
    expect(failureStreakLabel(webhookHealth(hook({ consecutive_failures: 1 })))).toBe("1 of 20 consecutive failures");
  });
});

describe("unreadable signing secret", () => {
  it("takes precedence over the disabled states", () => {
    // A webhook 000059's rollback deactivated, then re-upgraded without the
    // key: its reason says "upgrade again", but the secret is the problem.
    expect(webhookHealth(hook({ active: false, secret_unavailable: true })).state).toBe("secret-unavailable");
    expect(webhookHealth(hook({ active: false, disabled_reason: "upgrade again", secret_unavailable: true })).state).toBe("secret-unavailable");
    expect(webhookHealth(hook({ active: true, secret_unavailable: true, consecutive_failures: 4 })).state).toBe("secret-unavailable");
  });

  it("cannot be turned on until rotated", () => {
    expect(canEnableWebhook(hook({ active: false, secret_unavailable: true }))).toBe(false);
    // Turning it off stays possible.
    expect(canEnableWebhook(hook({ active: true, secret_unavailable: true }))).toBe(true);
    expect(canEnableWebhook(hook({ active: false }))).toBe(true);
    expect(canEnableWebhook(hook({ active: false, secret_unavailable: false }))).toBe(true);
  });

  it("tells the user how to recover", () => {
    const off = secretUnavailableMessage(hook({ active: false }));
    expect(off.detail).toContain("cannot be turned on");
    expect(off.detail).toContain("Rotate the secret");
    expect(off.detail).toContain("ENCRYPTION_KEY");
    expect(secretUnavailableMessage(hook()).detail).not.toContain("cannot be turned on");
  });
});

describe("secret rotation", () => {
  it("builds the rotate body", () => {
    expect(rotateSecretBody(0)).toEqual({});
    expect(rotateSecretBody(24)).toEqual({ overlap: "24h" });
    expect(rotateSecretBody(500)).toEqual({ overlap: "168h" });
    expect(rotateSecretBody(Number.NaN)).toEqual({});
  });

  it("knows when the overlap window is open", () => {
    const now = new Date("2026-06-01T00:00:00Z");
    expect(rotationOverlapActive(hook(), now)).toBe(false);
    expect(rotationOverlapActive(hook({ previous_secret_expires_at: "2026-06-01T01:00:00Z" }), now)).toBe(true);
    expect(rotationOverlapActive(hook({ previous_secret_expires_at: "2026-05-31T23:00:00Z" }), now)).toBe(false);
  });
});

describe("webhook request bodies", () => {
  it("sends only changed fields on edit", () => {
    const w = hook();
    expect(updateWebhookBody(w, "https://example.com/h", ["email.received"])).toEqual({});
    expect(updateWebhookBody(w, " https://example.com/new ", ["email.received"])).toEqual({ url: "https://example.com/new" });
    expect(updateWebhookBody(w, w.url, ["inbox.created"])).toEqual({ events: ["inbox.created"] });
    expect(createWebhookBody(" https://a.example ", ["email.received"])).toEqual({ url: "https://a.example", events: ["email.received"] });
  });
});
