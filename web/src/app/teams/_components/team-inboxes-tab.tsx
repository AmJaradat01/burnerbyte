"use client";

import { useState } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { Inbox as InboxIcon } from "lucide-react";
import { api } from "@/lib/api";
import { timeAgo } from "@/lib/time";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Pagination } from "@/components/pagination";
import type { Inbox, PaginatedResponse, Team } from "@/types";

type Status = "active" | "expired" | "all";

/**
 * The caller's inboxes on this team's domains (GET .../teams/{id}/inboxes).
 * Inboxes are private to the person who created them, so this never lists
 * other members' inboxes, for leads included.
 */
export function TeamInboxesTab({ orgId, team }: { orgId: string; team: Team }) {
  const [status, setStatus] = useState<Status>("active");
  const [page, setPage] = useState(1);

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["team-inboxes", team.id, status, page],
    queryFn: () =>
      api.get<PaginatedResponse<Inbox>>(`/orgs/${orgId}/teams/${team.id}/inboxes`, { status, page: String(page), per_page: "20" }),
  });
  const inboxes = data?.data ?? [];

  return (
    <div className="space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <p className="text-sm text-muted-foreground">Your inboxes on this team&apos;s domains. Inboxes are private to whoever created them.</p>
        <div className="flex items-center gap-1" role="tablist" aria-label="Inbox status">
          {(["active", "expired", "all"] as const).map((s) => (
            <button
              key={s}
              type="button"
              role="tab"
              aria-selected={status === s}
              onClick={() => { setStatus(s); setPage(1); }}
              className={cn(
                "rounded-md px-2.5 py-1 text-xs font-medium capitalize transition-colors duration-150",
                status === s ? "bg-primary/10 text-primary" : "text-muted-foreground hover:bg-muted/80",
              )}
            >
              {s}
            </button>
          ))}
        </div>
      </div>
      <div className="rounded-lg border overflow-hidden">
        {isLoading ? (
          <div className="p-4 space-y-3">{Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
        ) : isError ? (
          <ErrorState message="Failed to load inboxes" onRetry={() => refetch()} />
        ) : inboxes.length === 0 ? (
          <EmptyState icon={InboxIcon} title={status === "expired" ? "No expired inboxes" : status === "all" ? "No inboxes yet" : "No active inboxes"} description="Create an inbox on one of this team's domains from the home page." variant="compact" />
        ) : (
          <Table className="table-striped">
            <TableHeader>
              <TableRow className="bg-muted/50">
                <TableHead className="font-medium">Address</TableHead>
                <TableHead className="font-medium">Status</TableHead>
                <TableHead className="font-medium text-right">Emails</TableHead>
                <TableHead className="font-medium hidden sm:table-cell">Expires</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {inboxes.map((i) => {
                const live = i.is_active && new Date(i.expires_at) > new Date();
                return (
                  <TableRow key={i.id}>
                    <TableCell>
                      <Link href={`/inboxes/${i.id}`} className="font-mono text-sm hover:text-primary transition-colors duration-150">{i.full_address}</Link>
                    </TableCell>
                    <TableCell>
                      {live ? <Badge variant="success" className="text-[10px]">Active</Badge> : <Badge variant="secondary" className="text-[10px]">Expired</Badge>}
                    </TableCell>
                    <TableCell className="text-right tabular-nums text-sm">
                      {i.email_count}
                      {i.unread_count > 0 && <span className="ml-1 text-xs text-primary">({i.unread_count} new)</span>}
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground hidden sm:table-cell">{live ? new Date(i.expires_at).toLocaleString() : timeAgo(i.expires_at)}</TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </div>
      <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
    </div>
  );
}
