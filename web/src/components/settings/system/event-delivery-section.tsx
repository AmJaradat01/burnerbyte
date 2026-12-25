"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { TriangleExclamationPoint, CircleCheck, Clock, RotateCcw, Send, Trash } from "lucide-react";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { timeAgo } from "@/lib/time";
import {
  effectLabels,
  eventLabel,
  outboxState,
  outboxSummary,
  type OutboxCounts,
  type OutboxDeadEvent,
} from "@/lib/event-outbox";
import type { PaginatedResponse } from "@/types";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Pagination } from "@/components/pagination";
import { SectionHeading } from "./section-heading";

const PER_PAGE = 10;

/**
 * Event delivery: the event outbox's backlog and its dead-lettered events.
 * smtpd performs each stored email's webhook, audit entry and live update
 * at least once; an event whose effects kept failing past
 * workers.outbox_max_age waits here to be retried (once the cause is fixed)
 * or discarded.
 */
export function EventDeliverySection() {
  const qc = useQueryClient();
  const [page, setPage] = useState(1);
  const counts = useQuery({
    queryKey: ["admin-outbox"],
    queryFn: () => api.get<OutboxCounts>("/admin/outbox"),
    refetchInterval: 15000,
  });
  const dead = useQuery({
    queryKey: ["admin-outbox-dead", page],
    queryFn: () => api.get<PaginatedResponse<OutboxDeadEvent>>(`/admin/outbox/dead?page=${page}&per_page=${PER_PAGE}`),
    refetchInterval: 30000,
  });

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["admin-outbox"] });
    qc.invalidateQueries({ queryKey: ["admin-outbox-dead"] });
    qc.invalidateQueries({ queryKey: ["admin-health"] });
  };
  // A page emptied by the last action goes back one.
  const settled = () => {
    if (dead.data && dead.data.data.length === 1 && page > 1) setPage(page - 1);
    refresh();
  };
  const retry = useMutation({
    mutationFn: (ev: OutboxDeadEvent) => api.post(`/admin/outbox/${ev.id}/retry`),
    onSuccess: () => {
      toast.success("Event queued for delivery", { description: "smtpd delivers it on its next pass." });
      settled();
    },
    onError: (err) => {
      toast.error(errorMessage(err, "Failed to retry the event"));
      refresh();
    },
  });
  const discard = useMutation({
    mutationFn: (ev: OutboxDeadEvent) => api.del(`/admin/outbox/${ev.id}`),
    onSuccess: () => {
      toast.success("Event discarded");
      settled();
    },
    onError: (err) => {
      toast.error(errorMessage(err, "Failed to discard the event"));
      refresh();
    },
  });
  const busyId = retry.isPending ? retry.variables?.id : discard.isPending ? discard.variables?.id : undefined;

  return (
    <Card role="region" aria-label="Event delivery">
      <SectionHeading
        icon={Send}
        title="Event delivery"
        description="Webhooks, audit entries and live updates for received mail. Each is delivered at least once; events that keep failing are held here."
      />
      <CardContent className="space-y-4">
        {counts.isError ? (
          <ErrorState message="Failed to load event delivery status" onRetry={() => counts.refetch()} />
        ) : counts.isLoading || !counts.data ? (
          <div className="space-y-3" aria-busy="true" aria-label="Loading event delivery status">
            <Skeleton className="h-4 w-64" />
            <div className="grid grid-cols-3 gap-3">
              {Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-14 w-full" />)}
            </div>
          </div>
        ) : (
          <OutboxStatus counts={counts.data} />
        )}

        <div>
          <h3 className="mb-2 text-sm font-medium">Undelivered events</h3>
          {dead.isError ? (
            <ErrorState message="Failed to load undelivered events" onRetry={() => dead.refetch()} />
          ) : dead.isLoading || !dead.data ? (
            <div className="space-y-2" aria-busy="true" aria-label="Loading undelivered events">
              {Array.from({ length: 2 }).map((_, i) => <Skeleton key={i} className="h-20 w-full" />)}
            </div>
          ) : dead.data.data.length === 0 ? (
            <EmptyState
              variant="compact"
              icon={CircleCheck}
              title="No undelivered events"
              description="Events whose delivery keeps failing for longer than the outbox's max age appear here."
            />
          ) : (
            <>
              <ul className="divide-y divide-border rounded-lg border" aria-label="Undelivered events">
                {dead.data.data.map((ev) => (
                  <DeadEventRow
                    key={ev.id}
                    ev={ev}
                    busy={busyId === ev.id}
                    disabled={busyId !== undefined}
                    onRetry={() => retry.mutate(ev)}
                    onDiscard={() => discard.mutate(ev)}
                  />
                ))}
              </ul>
              <Pagination page={page} totalPages={dead.data.total_pages} onPageChange={setPage} />
            </>
          )}
        </div>
      </CardContent>
    </Card>
  );
}

function OutboxStatus({ counts }: { counts: OutboxCounts }) {
  const state = outboxState(counts);
  const tiles: { label: string; value: number; hint: string; tone?: string }[] = [
    { label: "Pending", value: counts.pending, hint: "Being delivered" },
    { label: "Overdue", value: counts.overdue, hint: "Due over a minute ago", tone: counts.overdue > 0 ? "text-warning" : undefined },
    { label: "Undelivered", value: counts.dead, hint: "Need your attention", tone: counts.dead > 0 ? "text-destructive" : undefined },
  ];
  return (
    <div className="space-y-3">
      <p className="flex items-center gap-2 text-sm" role="status" aria-live="polite">
        {state === "healthy" ? (
          <CircleCheck className="h-4 w-4 shrink-0 text-success" aria-hidden="true" />
        ) : state === "behind" ? (
          <Clock className="h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
        ) : (
          <TriangleExclamationPoint className="h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
        )}
        <span className="font-medium">{outboxSummary(counts)}</span>
      </p>
      <dl className="grid grid-cols-3 gap-2 sm:gap-3">
        {tiles.map((t) => (
          <div key={t.label} className="rounded-lg border bg-muted/30 px-3 py-2">
            <dt className="text-xs text-muted-foreground">{t.label}</dt>
            <dd className={`text-lg font-semibold tabular-nums ${t.tone ?? ""}`}>{t.value.toLocaleString()}</dd>
            <dd className="hidden text-xs text-muted-foreground sm:block">{t.hint}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

function DeadEventRow({ ev, busy, disabled, onRetry, onDiscard }: {
  ev: OutboxDeadEvent;
  busy: boolean;
  disabled: boolean;
  onRetry: () => void;
  onDiscard: () => void;
}) {
  const label = eventLabel(ev.event);
  const where = ev.org_name ?? (ev.org_id ? "Deleted organization" : "No organization");
  return (
    <li className="flex flex-col gap-3 p-3 sm:flex-row sm:items-start sm:justify-between" aria-busy={busy}>
      <div className="min-w-0 space-y-1.5">
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
          <span className="font-medium">{label}</span>
          <span className="text-muted-foreground">· {where}</span>
          <time className="text-xs text-muted-foreground" dateTime={ev.created_at} title={new Date(ev.created_at).toLocaleString()}>
            {timeAgo(ev.created_at)}
          </time>
        </p>
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-xs text-muted-foreground">Not delivered:</span>
          {effectLabels(ev.pending).map((e) => (
            <Badge key={e} variant="outline" className="text-xs">{e}</Badge>
          ))}
          <span className="text-xs text-muted-foreground">· {ev.attempts} {ev.attempts === 1 ? "attempt" : "attempts"}</span>
        </div>
        {ev.last_error && (
          <p className="break-all font-mono text-xs text-destructive">{ev.last_error}</p>
        )}
        <p className="truncate font-mono text-xs text-muted-foreground" title={`Event ${ev.id}, email ${ev.aggregate_id}`}>
          Event {ev.id}
        </p>
      </div>
      <div className="flex shrink-0 gap-2">
        <Button
          variant="outline"
          size="sm"
          className="gap-1.5"
          onClick={onRetry}
          disabled={disabled}
          aria-label={`Retry ${label} event ${ev.id}`}
        >
          <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
          {busy ? "Working…" : "Retry"}
        </Button>
        <ConfirmDialog
          trigger={
            <Button
              variant="outline"
              size="sm"
              className="gap-1.5 text-destructive hover:text-destructive"
              disabled={disabled}
              aria-label={`Discard ${label} event ${ev.id}`}
            >
              <Trash className="h-3.5 w-3.5" aria-hidden="true" />
              Discard
            </Button>
          }
          title="Discard this event?"
          description={`Its remaining effects (${effectLabels(ev.pending).join(", ").toLowerCase()}) will never be delivered. This cannot be undone.`}
          onConfirm={onDiscard}
        />
      </div>
    </li>
  );
}
