"use client";

import { useState } from "react";
import { TriangleExclamationPoint, ArrowRightLeft, Info, Pause, Play, RotateCcw, Trash, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ErrorState } from "@/components/error-state";
import { useMoveItems, useMoveProgress } from "@/hooks/use-stored-files";
import { useDateFormat } from "@/hooks/use-date-format";
import {
  ACTION_LABELS, STATE_LABELS, availableActions, deletionSummary, formatBytes, formatDuration, formatRate, isFinal, plural,
  progressPercent, stateTone, type MoveAction,
} from "@/lib/stored-files";
import { ControlDialog } from "./control-dialog";

const ACTION_ICONS: Record<MoveAction, typeof Pause> = {
  pause: Pause, resume: Play, cancel: X, retry: RotateCcw, "release-sources": Trash,
};

interface MovePanelProps {
  id: string;
  /** Only the platform owner gets the controls. */
  canControl: boolean;
  reauthenticated: boolean;
  onClose?: () => void;
}

/** A move's live progress, its controls and its failure report. */
export function MovePanel({ id, canControl, reauthenticated, onClose }: MovePanelProps) {
  const { data: p, isLoading, isError, refetch } = useMoveProgress(id);
  const [action, setAction] = useState<MoveAction | null>(null);
  const [showFailures, setShowFailures] = useState(false);
  const { formatDateTime } = useDateFormat();

  if (isError && !p) {
    return <Card><CardContent><ErrorState message="Couldn't load the move's progress" onRetry={() => refetch()} /></CardContent></Card>;
  }
  if (isLoading || !p) {
    return (
      <Card aria-busy="true">
        <CardContent className="space-y-3">
          <Skeleton className="h-5 w-48" />
          <Skeleton className="h-2 w-full" />
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">{Array.from({ length: 4 }).map((_, i) => <Skeleton key={i} className="h-10" />)}</div>
        </CardContent>
      </Card>
    );
  }

  const j = p.job;
  const pct = progressPercent(j);
  const running = !isFinal(j.state);
  const actions = canControl ? availableActions(j, p.stats.kept_sources) : [];
  const stats: [string, string][] = [
    ["Files moved", `${j.moved_items.toLocaleString("en-US")} of ${j.total_items.toLocaleString("en-US")}`],
    ["Data moved", `${formatBytes(j.moved_bytes)} of ${formatBytes(j.total_bytes)}`],
    ...(running ? [["Rate", formatRate(p.rate_bytes_per_sec)], ["Time left", j.state === "running" ? formatDuration(p.eta_seconds) : "—"]] as [string, string][] : []),
    ["Failed", j.failed_items.toLocaleString("en-US")],
    ["Skipped", j.skipped_items.toLocaleString("en-US")],
    ...(j.cancelled_items > 0 ? [["Not moved (cancelled)", j.cancelled_items.toLocaleString("en-US")]] as [string, string][] : []),
    ...(running ? [["Copying now", p.stats.in_flight.toLocaleString("en-US")]] as [string, string][] : []),
  ];

  return (
    <Card aria-labelledby={`move-${id}-title`}>
      <CardHeader className="gap-2">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <CardTitle id={`move-${id}-title`} className="flex items-center gap-2 text-base">
            <span className="flex h-7 w-7 items-center justify-center rounded-md bg-muted"><ArrowRightLeft className="h-4 w-4 text-muted-foreground" aria-hidden="true" /></span>
            {j.mode === "new_files_only" ? `New files only: ${j.target_provider_name}` : `Move to ${j.target_provider_name}`}
          </CardTitle>
          <div className="flex items-center gap-2">
            <Badge variant={stateTone(j.state)} aria-live="polite">{STATE_LABELS[j.state]}</Badge>
            {onClose && (
              <Button variant="ghost" size="icon-sm" onClick={onClose} aria-label="Close move details"><X className="h-4 w-4" /></Button>
            )}
          </div>
        </div>
        <p className="text-xs text-muted-foreground">
          Started {formatDateTime(j.started_at ?? j.created_at)}
          {j.finished_at ? ` · finished ${formatDateTime(j.finished_at)}` : ""} · {deletionSummary(j)}
          {j.selection_kind === "filter" ? " · files matching a filter" : j.selection_kind === "ids" ? " · selected files" : ""}
          {j.include_new_files ? ", including new arrivals" : ""}
          {j.activated_target ? ` · ${j.target_provider_name} made active` : ""}
        </p>
      </CardHeader>
      <CardContent className="space-y-4">
        {j.mode === "move" && (
          <>
            <div className="space-y-1">
              <div role="progressbar" aria-label="Move progress" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}
                className="h-2 overflow-hidden rounded-full bg-muted">
                <div className="h-full bg-primary transition-[width] duration-500" style={{ width: `${pct}%` }} />
              </div>
              <p className="text-right text-xs tabular-nums text-muted-foreground">{pct}%</p>
            </div>
            <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
              {stats.map(([label, value]) => (
                <div key={label} className="min-w-0">
                  <dt className="text-xs text-muted-foreground">{label}</dt>
                  <dd className="text-sm font-medium tabular-nums">{value}</dd>
                </div>
              ))}
            </dl>
          </>
        )}

        {(j.state === "cancelled" || j.state === "cancelling") && j.moved_items > 0 && (
          <Notice>{plural(j.moved_items, "file")} moved before the cancel stay on {j.target_provider_name} and keep working.</Notice>
        )}
        {j.error && <Notice tone="error">{j.error}</Notice>}
        {p.stats.kept_sources > 0 && isFinal(j.state) && (
          <Notice>{plural(p.stats.kept_sources, "old copy", "old copies")} kept on their old provider. That provider can&apos;t be removed until they are deleted.</Notice>
        )}
        {p.stats.scheduled_source_deletions > 0 && (
          <Notice>{plural(p.stats.scheduled_source_deletions, "old copy", "old copies")} will be deleted from their old provider as scheduled.</Notice>
        )}

        {(actions.length > 0 || j.failed_items > 0) && (
          <div className="flex flex-wrap items-center gap-2 border-t pt-4">
            {actions.map((a) => {
              const Icon = ACTION_ICONS[a];
              return (
                <Button key={a} size="sm" variant={a === "cancel" || a === "release-sources" ? "outline" : "secondary"}
                  className={a === "cancel" || a === "release-sources" ? "gap-1.5 text-destructive hover:text-destructive" : "gap-1.5"}
                  onClick={() => setAction(a)}>
                  <Icon className="h-3.5 w-3.5" aria-hidden="true" /> {ACTION_LABELS[a]}
                </Button>
              );
            })}
            {j.failed_items > 0 && (
              <Button size="sm" variant="ghost" className="ml-auto gap-1.5" aria-expanded={showFailures} aria-controls={`move-${id}-failures`}
                onClick={() => setShowFailures((v) => !v)}>
                <TriangleExclamationPoint className="h-3.5 w-3.5 text-warning" aria-hidden="true" />
                {showFailures ? "Hide failures" : `Show ${plural(j.failed_items, "failure")}`}
              </Button>
            )}
          </div>
        )}
        {showFailures && <FailureList id={id} />}
      </CardContent>
      <ControlDialog action={action} progress={p} reauthenticated={reauthenticated} onClose={() => setAction(null)} />
    </Card>
  );
}

function Notice({ children, tone = "info" }: { children: React.ReactNode; tone?: "info" | "error" }) {
  return (
    <p className={`flex items-start gap-2 rounded-md border px-3 py-2 text-sm ${tone === "error" ? "border-destructive/30 bg-destructive/5 text-destructive" : "bg-muted/40 text-muted-foreground"}`}>
      {tone === "error" ? <TriangleExclamationPoint className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" /> : <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />}
      <span>{children}</span>
    </p>
  );
}

/** The failure report: each failed file with its last error and attempts. */
function FailureList({ id }: { id: string }) {
  const { data, isLoading, isError, refetch } = useMoveItems(id, "failed");
  return (
    <div id={`move-${id}-failures`} className="rounded-md border">
      {isLoading ? (
        <div className="space-y-2 p-3">{Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-6" />)}</div>
      ) : isError ? (
        <ErrorState message="Couldn't load the failed files" onRetry={() => refetch()} />
      ) : !data || data.items.length === 0 ? (
        <p className="p-3 text-sm text-muted-foreground">No failed files right now.</p>
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>File</TableHead>
                <TableHead>Error</TableHead>
                <TableHead className="text-right">Attempts</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {data.items.map((it) => (
                <TableRow key={it.id}>
                  <TableCell className="max-w-[12rem]"><span className="block truncate" title={it.filename}>{it.filename}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">{formatBytes(it.size_bytes)}</span></TableCell>
                  <TableCell className="max-w-[20rem] whitespace-normal break-words text-xs text-destructive">{it.error || "Unknown error"}</TableCell>
                  <TableCell className="text-right tabular-nums">{it.attempts}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          {data.has_more && <p className="border-t p-2 text-xs text-muted-foreground">Showing the first {data.items.length} failed files.</p>}
        </>
      )}
    </div>
  );
}
