import { describe, expect, it } from "vitest";
import { createSeenEvents, liveEventKey } from "./live-events";

describe("liveEventKey", () => {
  it("keys a received email by its id", () => {
    expect(liveEventKey({ type: "email.received", data: { id: "e1" } })).toBe("email.received:e1");
    expect(liveEventKey({ type: "email.received", data: { email_id: "e2" } })).toBe("email.received:e2");
  });

  it("has no key for other events or without an id", () => {
    expect(liveEventKey({ type: "emails.changed", data: { id: "e1" } })).toBeNull();
    expect(liveEventKey({ type: "email.received", data: {} })).toBeNull();
    expect(liveEventKey({ type: "email.received" })).toBeNull();
    expect(liveEventKey({})).toBeNull();
  });
});

describe("createSeenEvents", () => {
  it("drops a repeated event", () => {
    const seen = createSeenEvents();
    expect(seen.firstTime("email.received:a")).toBe(true);
    expect(seen.firstTime("email.received:a")).toBe(false);
    expect(seen.firstTime("email.received:b")).toBe(true);
  });

  it("always lets events without a key through", () => {
    const seen = createSeenEvents();
    expect(seen.firstTime(null)).toBe(true);
    expect(seen.firstTime(null)).toBe(true);
  });

  it("forgets the oldest keys past its limit", () => {
    const seen = createSeenEvents(2);
    seen.firstTime("a");
    seen.firstTime("b");
    seen.firstTime("c");
    expect(seen.firstTime("b")).toBe(false);
    expect(seen.firstTime("c")).toBe(false);
    expect(seen.firstTime("a")).toBe(true);
  });
});
