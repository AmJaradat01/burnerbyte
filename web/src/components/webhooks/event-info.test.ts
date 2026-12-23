import { describe, it, expect } from "vitest";
import { EVENT_INFO, isValidWebhookUrl, toggleEvent } from "./event-info";

describe("webhook event helpers", () => {
  it("lists the three subscribable events", () => {
    expect(EVENT_INFO.map((e) => e.key)).toEqual(["email.received", "inbox.created", "inbox.expired"]);
  });

  it("accepts only https URLs", () => {
    expect(isValidWebhookUrl("https://hooks.example.com/x")).toBe(true);
    expect(isValidWebhookUrl("http://hooks.example.com/x")).toBe(false);
    expect(isValidWebhookUrl("not a url")).toBe(false);
    expect(isValidWebhookUrl("")).toBe(false);
  });

  it("toggles one event and keeps the order of the rest", () => {
    expect(toggleEvent(["email.received", "inbox.created"], "email.received")).toEqual(["inbox.created"]);
    expect(toggleEvent(["inbox.created"], "inbox.expired")).toEqual(["inbox.created", "inbox.expired"]);
  });
});
