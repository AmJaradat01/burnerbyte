import { describe, expect, it } from "vitest";
import { effectLabels, eventLabel, outboxState, outboxSummary } from "./event-outbox";

describe("outboxState", () => {
  it("is healthy with nothing overdue or dead, however much is pending", () => {
    expect(outboxState({ pending: 40, overdue: 0, dead: 0 })).toBe("healthy");
    expect(outboxSummary({ pending: 0, overdue: 0, dead: 0 })).toBe("Every event is delivered");
  });

  it("is behind when events are overdue", () => {
    expect(outboxState({ pending: 3, overdue: 2, dead: 0 })).toBe("behind");
    expect(outboxSummary({ pending: 3, overdue: 2, dead: 0 })).toBe("2 overdue: is smtpd running?");
  });

  it("needs attention when events are dead-lettered, whatever else", () => {
    expect(outboxState({ pending: 3, overdue: 2, dead: 1 })).toBe("dead");
    expect(outboxSummary({ pending: 0, overdue: 0, dead: 1 })).toBe("1 event could not be delivered and needs your attention");
    expect(outboxSummary({ pending: 0, overdue: 0, dead: 4 })).toBe("4 events could not be delivered and need your attention");
  });
});

describe("labels", () => {
  it("names effects and events, passing unknown ones through", () => {
    expect(effectLabels(["webhook", "audit", "realtime", "other"])).toEqual(["Webhook", "Audit entry", "Live update", "other"]);
    expect(eventLabel("email.received")).toBe("Email received");
    expect(eventLabel("inbox.created")).toBe("inbox.created");
  });
});
