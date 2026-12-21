import { describe, it, expect } from "vitest";
import { auditExportFilename, auditExportParams } from "./audit-export";

describe("auditExportParams", () => {
  it("passes only the filters that are set", () => {
    const p = auditExportParams("csv", { action: "domain.created", actor_email: " ", resource_type: "", resource_name: "acme.io" });
    expect(Object.fromEntries(p)).toEqual({ format: "csv", action: "domain.created", resource_name: "acme.io" });
  });

  it("turns dates into RFC 3339 and includes the whole end day", () => {
    const p = auditExportParams("json", { date_from: "2026-03-01", date_to: "2026-03-02" });
    expect(p.get("date_from")).toBe(new Date("2026-03-01").toISOString());
    expect(p.get("date_to")).toBe(new Date("2026-03-02T23:59:59").toISOString());
  });
});

describe("auditExportFilename", () => {
  it("names the file after the org and time", () => {
    const now = new Date(2026, 0, 2, 15, 4, 5);
    expect(auditExportFilename("csv", "Acme Corp!", now)).toBe("audit-acmecorp-20260102-150405.csv");
    expect(auditExportFilename("json", undefined, now)).toBe("audit-20260102-150405.json");
  });
});
