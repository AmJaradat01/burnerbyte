"use client";

import type { ReactNode } from "react";
import { X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export interface BulkProgress {
  label: string;
  done: number;
  total: number;
}

interface BulkActionBarProps {
  count: number;
  /** What is selected, e.g. ["email", "emails"]. */
  noun: [string, string];
  onClear: () => void;
  progress: BulkProgress | null;
  children: ReactNode;
  className?: string;
}

/**
 * The bar shown while rows are selected: the count, the actions and, while
 * an action runs, its progress. It is a toolbar, so screen readers announce
 * it as a group of controls, and the count is a live region.
 */
export function BulkActionBar({ count, noun, onClear, progress, children, className }: BulkActionBarProps) {
  if (count === 0 && !progress) return null;
  const pct = progress && progress.total > 0 ? Math.round((progress.done / progress.total) * 100) : 0;
  // In a narrow place (a list pane, a phone) the count and Clear share the
  // first line and the actions wrap onto the next; with room, everything sits
  // on one line in reading order: count, actions, Clear.
  return (
    <div className={cn("@container z-20", className)}>
      <div
        role="toolbar"
        aria-label={`Actions for ${count} selected ${count === 1 ? noun[0] : noun[1]}`}
        className="flex flex-wrap items-center gap-2 rounded-lg border bg-background/95 p-2 shadow-md backdrop-blur supports-[backdrop-filter]:bg-background/85"
      >
        <span className="order-1 flex-1 px-1 text-sm font-medium tabular-nums whitespace-nowrap @xl:flex-none" aria-live="polite">
          {count} {count === 1 ? noun[0] : noun[1]} selected
        </span>
        {progress ? (
          <div className="order-3 flex w-full min-w-0 items-center gap-2 px-1 @xl:order-2 @xl:w-auto @xl:flex-1" aria-live="polite">
            <div
              role="progressbar"
              aria-label={progress.label}
              aria-valuemin={0}
              aria-valuemax={progress.total}
              aria-valuenow={progress.done}
              className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted"
            >
              <div className="h-full bg-primary transition-[width] duration-200" style={{ width: `${pct}%` }} />
            </div>
            <span className="text-xs text-muted-foreground tabular-nums whitespace-nowrap">
              {progress.label} {progress.done} of {progress.total}
            </span>
          </div>
        ) : (
          <div className="order-3 flex w-full flex-wrap items-center gap-1.5 @xl:order-2 @xl:w-auto @xl:flex-1">{children}</div>
        )}
        <Button
          variant="ghost"
          size="sm"
          className="order-2 h-8 shrink-0 gap-1 text-xs @xl:order-3"
          onClick={onClear}
          disabled={!!progress}
          aria-label="Clear selection"
        >
          <X className="h-3.5 w-3.5" aria-hidden="true" />
          Clear
        </Button>
      </div>
    </div>
  );
}
