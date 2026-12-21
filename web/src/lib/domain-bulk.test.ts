import { describe, it, expect } from "vitest";
import { mergeDeleteResults, mergeVerifyResults, summarizeDelete, summarizeVerify, type BulkVerifyItem } from "./domain-bulk";

const item = (id: string, ok: boolean): BulkVerifyItem => ({
  domain_id: id, domain_name: `${id}.io`, mx_verified: ok, txt_verified: ok, spf_verified: false, status: ok ? "verified" : "pending_verification",
});

describe("domain bulk results", () => {
  it("merges chunked verify responses, tolerating null arrays", () => {
    const merged = mergeVerifyResults([
      { results: [item("a", true), item("b", false)], failed: null },
      { results: null, failed: [{ domain_id: "c", reason: "not found" }] },
      undefined,
    ]);
    expect(merged.results.map((r) => r.domain_id)).toEqual(["a", "b"]);
    expect(merged.failed).toHaveLength(1);
    expect(summarizeVerify(merged)).toBe("1 domain verified, 1 still pending, 1 failed");
  });

  it("merges chunked delete responses", () => {
    const merged = mergeDeleteResults([
      { deleted_count: 50, skipped: [{ domain_id: "x", reason: "has active inboxes" }], failed: null },
      { deleted_count: 2, skipped: null, failed: null },
    ]);
    expect(merged.deleted_count).toBe(52);
    expect(summarizeDelete(merged)).toBe("52 domains deleted, 1 skipped");
    expect(summarizeDelete(mergeDeleteResults([]))).toBe("0 domains deleted");
  });
});
