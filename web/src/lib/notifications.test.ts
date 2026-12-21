import { describe, expect, it } from "vitest";
import { notificationHref } from "./notifications";

describe("notificationHref", () => {
  it("links a saved notification to its inbox", () => {
    expect(notificationHref({ inbox_id: "3f2a" })).toBe("/inboxes/3f2a");
  });

  it("encodes the id", () => {
    expect(notificationHref({ inbox_id: "a/b" })).toBe("/inboxes/a%2Fb");
  });

  it("has no link without an inbox", () => {
    expect(notificationHref({ inbox_id: null })).toBeNull();
    expect(notificationHref({})).toBeNull();
  });
});
