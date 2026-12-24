"use client";

import { useState } from "react";
import { cn } from "@/lib/utils";
import { timeAgo } from "@/lib/time";
import { useWebhookDeliveries } from "@/hooks/use-webhooks";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { CheckCircle2, XCircle } from "lucide-react";

/** A webhook's delivery attempts, 10 per page, newest first. */
export function DeliveryLogPanel({ orgId, teamId, webhookId }: { orgId: string; teamId: string; webhookId: string }) {
  const [logPage, setLogPage] = useState(1);
  const { data, isLoading, isError, refetch } = useWebhookDeliveries(orgId, teamId, webhookId, logPage);

  if (isLoading) return <div className="py-3 text-xs text-muted-foreground">Loading deliveries…</div>;
  if (isError) return <ErrorState message="Failed to load delivery logs" onRetry={() => refetch()} />;
  if (!data?.data?.length) return <div className="py-3 text-xs text-muted-foreground">No delivery logs yet.</div>;

  return (
    <div className="space-y-2">
      <div className="overflow-x-auto rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="text-[11px]">Time</TableHead>
              <TableHead className="text-[11px]">Event</TableHead>
              <TableHead className="text-[11px]">Status</TableHead>
              <TableHead className="text-[11px]">Latency</TableHead>
              <TableHead className="text-[11px]">Result</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {data.data.map((l) => (
              <TableRow key={l.id}>
                <TableCell className="text-xs text-muted-foreground">{timeAgo(l.created_at)}</TableCell>
                <TableCell>
                  <span className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                    {l.event.split(".")[1]}
                  </span>
                </TableCell>
                <TableCell className={cn(
                  "text-xs font-mono tabular-nums",
                  l.response_status && l.response_status >= 200 && l.response_status < 300 ? "text-success" : l.response_status ? "text-destructive" : "text-muted-foreground",
                )}>
                  {l.response_status ?? "timeout"}
                </TableCell>
                <TableCell className="text-xs tabular-nums text-muted-foreground">
                  {l.response_time_ms != null ? `${l.response_time_ms}ms` : "—"}
                </TableCell>
                <TableCell>
                  {l.success
                    ? <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-label="Success" />
                    : <XCircle className="h-3.5 w-3.5 text-destructive" aria-label="Failed" />
                  }
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      {(data.total_pages ?? 1) > 1 && <Pagination page={logPage} totalPages={data.total_pages} onPageChange={setLogPage} />}
    </div>
  );
}
