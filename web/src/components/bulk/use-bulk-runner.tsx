"use client";

import { useCallback, useState } from "react";
import { toast } from "sonner";
import { bulkFailures, runBulk, summarizeBulk, type BulkFailure } from "@/lib/bulk";
import { errorMessage } from "@/lib/errors";
import type { BulkResult } from "@/types";
import type { BulkProgress } from "./bulk-action-bar";
import { BulkResultDialog } from "./bulk-result-dialog";

export interface BulkRun {
  action: string;
  ids: readonly string[];
  send: (ids: string[]) => Promise<BulkResult>;
  /** Shown beside the progress bar, e.g. "Deleting". */
  progressLabel: string;
  noun: [string, string];
  /** Past participle for the summary, e.g. "deleted". */
  verb: string;
  /** A readable name for an id in the failure list (an address, a subject). */
  labelFor: (id: string) => string | undefined;
  chunkSize?: number;
}

/**
 * Runs bulk actions with progress, then reports: a success toast when every
 * item went through, otherwise a toast with the counts and a "Details"
 * button that lists each item not processed and why.
 */
export function useBulkRunner() {
  const [progress, setProgress] = useState<BulkProgress | null>(null);
  const [report, setReport] = useState<{ title: string; summary: string; failures: BulkFailure[] } | null>(null);

  const run = useCallback(async (opts: BulkRun): Promise<BulkResult | null> => {
    setProgress({ label: opts.progressLabel, done: 0, total: new Set(opts.ids).size });
    let res: BulkResult;
    try {
      res = await runBulk(opts.action, opts.ids, opts.send,
        (done, total) => setProgress({ label: opts.progressLabel, done, total }), opts.chunkSize);
    } catch (err) {
      toast.error(errorMessage(err, "The bulk action failed"));
      return null;
    } finally {
      setProgress(null);
    }
    const summary = summarizeBulk(res, opts.noun, opts.verb);
    const failures = bulkFailures(res, opts.labelFor);
    if (failures.length === 0) {
      toast.success(summary);
    } else {
      const details = { title: `${failures.length} not processed`, summary, failures };
      const show = res.ok === 0 ? toast.error : toast.warning;
      show(summary, { action: { label: "Details", onClick: () => setReport(details) }, duration: 10_000 });
    }
    return res;
  }, []);

  const reportDialog = (
    <BulkResultDialog
      open={report !== null}
      onOpenChange={(open) => { if (!open) setReport(null); }}
      title={report?.title ?? ""}
      summary={report?.summary ?? ""}
      failures={report?.failures ?? []}
    />
  );

  return { progress, running: progress !== null, run, reportDialog };
}
