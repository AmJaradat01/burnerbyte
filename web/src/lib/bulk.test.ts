import { describe, it, expect, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { bulkFailures, combineResults, goneIds, runBulk, succeededIds, summarizeBulk } from "./bulk";
import type { BulkResult } from "@/types";
import { loadOpenAPI, validateBody } from "@/test/openapi-schema";

const ok = (ids: string[]): BulkResult => combineResults("delete", ids.map((id) => ({ id, status: "ok" as const })));

describe("runBulk", () => {
  it("sends distinct ids in request-sized chunks, in order, and reports progress", async () => {
    const ids = Array.from({ length: 250 }, (_, i) => `id-${i}`);
    const send = vi.fn(async (part: string[]) => ok(part));
    const progress: number[] = [];
    const res = await runBulk("delete", [...ids, "id-0", "id-1"], send, (done) => progress.push(done));
    expect(send.mock.calls.map((c) => c[0].length)).toEqual([100, 100, 50]);
    expect(send.mock.calls[0][0][0]).toBe("id-0");
    expect(progress).toEqual([0, 100, 200, 250]);
    expect(res.ok).toBe(250);
    expect(res.results).toHaveLength(250);
  });

  it("marks a chunk failed when its request fails as a whole and carries on", async () => {
    const send = vi.fn()
      .mockRejectedValueOnce(new ApiError("service unavailable", 503))
      .mockImplementationOnce(async (part: string[]) => ok(part));
    const res = await runBulk("delete", ["a", "b", "c"], send, undefined, 2);
    expect(res.failed).toBe(2);
    expect(res.ok).toBe(1);
    expect(res.results[0]).toEqual({ id: "a", status: "failed", error: "service unavailable" });
  });

  it("stops on a client error that every chunk would hit", async () => {
    const send = vi.fn().mockRejectedValue(new ApiError("insufficient API key scope", 403));
    await expect(runBulk("delete", ["a", "b", "c"], send, undefined, 1)).rejects.toThrow("scope");
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("builds request bodies the API documents", () => {
    const doc = loadOpenAPI();
    expect(validateBody(doc, "BulkRequest", { action: "delete", ids: ["6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60"] })).toEqual([]);
    expect(validateBody(doc, "BulkRequest", { action: "extend", ids: ["6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60"], duration: "1h" })).toEqual([]);
    expect(validateBody(doc, "BulkAssignRequest", {
      team_id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60", domain_ids: ["6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60"], access_level: "full",
    })).toEqual([]);
    expect(validateBody(doc, "BulkAssignRequest", {
      team_id: "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60", domain_ids: ["6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60"], force: true,
    })).toEqual([]);
  });
});

describe("bulk result summaries", () => {
  const res = combineResults("delete", [
    { id: "a", status: "ok" }, { id: "b", status: "not_found" }, { id: "c", status: "forbidden" },
    { id: "d", status: "failed", error: "has 2 active inbox(es)" }, { id: "e", status: "ok" },
  ]);

  it("counts each outcome", () => {
    expect(summarizeBulk(res, ["email", "emails"], "deleted")).toBe("2 emails deleted, 1 not found, 1 not permitted, 1 failed");
    expect(summarizeBulk(combineResults("x", [{ id: "a", status: "ok" }]), ["email", "emails"], "deleted")).toBe("1 email deleted");
  });

  it("lists each failure with a label and a reason", () => {
    const labels: Record<string, string> = { b: "old@x.test", d: "busy.example" };
    expect(bulkFailures(res, (id) => labels[id])).toEqual([
      { id: "b", label: "old@x.test", status: "not_found", reason: "Not found (already gone, or not yours)" },
      { id: "c", label: "c", status: "forbidden", reason: "You do not have permission" },
      { id: "d", label: "busy.example", status: "failed", reason: "has 2 active inbox(es)" },
    ]);
  });

  it("tells which ids succeeded and which are gone", () => {
    expect(succeededIds(res)).toEqual(["a", "e"]);
    expect(goneIds(res)).toEqual(["a", "b", "e"]);
  });
});
