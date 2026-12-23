"use client";

import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import type { BulkFailure } from "@/lib/bulk";

interface BulkResultDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  summary: string;
  failures: readonly BulkFailure[];
}

/** The items a bulk action could not process, each with its reason. */
export function BulkResultDialog({ open, onOpenChange, title, summary, failures }: BulkResultDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{summary}</DialogDescription>
        </DialogHeader>
        <ul className="max-h-[50vh] divide-y overflow-y-auto rounded-md border text-sm" aria-label="Items not processed">
          {failures.map((f) => (
            <li key={f.id} className="flex flex-col gap-0.5 px-3 py-2 sm:flex-row sm:items-baseline sm:justify-between sm:gap-3">
              <span className="min-w-0 break-all font-mono text-xs">{f.label}</span>
              <span className="shrink-0 text-xs text-muted-foreground sm:max-w-[55%] sm:text-right">{f.reason}</span>
            </li>
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  );
}
