"use client";

import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCheck, Clock, Inbox as InboxIcon, Mail, Plus, Search, SearchX, Timer, Trash2, X,
} from "lucide-react";
import { api } from "@/lib/api";
import { useDebounce } from "@/hooks/use-debounce";
import { useBulkSelection } from "@/hooks/use-bulk-selection";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { Pagination } from "@/components/pagination";
import { BulkActionBar } from "@/components/bulk/bulk-action-bar";
import { BulkConfirmDialog } from "@/components/bulk/bulk-confirm-dialog";
import { SelectCheckbox } from "@/components/bulk/select-checkbox";
import { useBulkRunner } from "@/components/bulk/use-bulk-runner";
import { goneIds } from "@/lib/bulk";
import { timeAgo } from "@/lib/time";
import { cn } from "@/lib/utils";
import {
  DEFAULT_INBOX_FILTERS, hasActiveInboxFilters, inboxFilterParams, inboxStatusOf, INBOX_SORT_OPTIONS,
  INBOX_STATUS_OPTIONS, parseInboxFilters, serializeInboxFilters, type InboxFilters, type InboxSort,
} from "@/lib/inbox-filters";
import type { BulkResult, DomainAssignment, Inbox, PaginatedResponse } from "@/types";

const PER_PAGE = 25;
const ANY = "any";

/** The current time, refreshed every `ms` so expiry labels stay current. */
function useNow(ms: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const iv = setInterval(() => setNow(Date.now()), ms);
    return () => clearInterval(iv);
  }, [ms]);
  return now;
}

function expiresLabel(inbox: Inbox, now: number): string {
  const left = new Date(inbox.expires_at).getTime() - now;
  if (!inbox.is_active || left <= 0) return `Expired ${timeAgo(inbox.expires_at, now)}`;
  const mins = Math.floor(left / 60_000);
  if (mins < 1) return "Expires in under a minute";
  if (mins < 60) return `Expires in ${mins}m`;
  const h = Math.floor(mins / 60);
  return `Expires in ${h}h${mins % 60 ? ` ${mins % 60}m` : ""}`;
}

function StatusBadge({ inbox, now }: { inbox: Inbox; now: number }) {
  const status = inboxStatusOf(inbox, now);
  if (status === "expired") return <Badge variant="outline" className="text-[10px]">Expired</Badge>;
  if (status === "expiring") return <Badge variant="outline" className="border-warning/40 text-[10px] text-warning">Expiring soon</Badge>;
  return <Badge variant="secondary" className="text-[10px]">Active</Badge>;
}

export default function InboxesPage() {
  return (
    <Suspense fallback={<InboxTableSkeleton />}>
      <InboxesView />
    </Suspense>
  );
}

function InboxesView() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const qc = useQueryClient();
  const now = useNow(30_000);

  const filters = useMemo(() => parseInboxFilters(new URLSearchParams(searchParams.toString())), [searchParams]);
  const filtersRef = useRef(filters);
  useEffect(() => { filtersRef.current = filters; }, [filters]);
  const setFilters = useCallback((patch: Partial<InboxFilters>) => {
    const qs = serializeInboxFilters({ ...filtersRef.current, ...patch }).toString();
    router.replace(qs ? `/inboxes?${qs}` : "/inboxes", { scroll: false });
  }, [router]);

  const [searchInput, setSearchInput] = useState(filters.q);
  const [urlQ, setUrlQ] = useState(filters.q);
  if (urlQ !== filters.q) {
    setUrlQ(filters.q);
    setSearchInput(filters.q);
  }
  const debouncedSearch = useDebounce(searchInput.trim(), 300);
  useEffect(() => {
    if (debouncedSearch !== filtersRef.current.q) setFilters({ q: debouncedSearch, page: 1 });
  }, [debouncedSearch, setFilters]);
  const clearFilters = () => {
    setSearchInput("");
    setFilters({ ...DEFAULT_INBOX_FILTERS, sort: filters.sort });
  };

  const { data, isLoading, isFetching, isError, refetch } = useQuery({
    queryKey: ["inboxes", serializeInboxFilters(filters).toString()],
    queryFn: () => api.get<PaginatedResponse<Inbox>>("/inboxes", inboxFilterParams(filters, PER_PAGE)),
    placeholderData: (prev) => prev,
    refetchInterval: 30_000,
    refetchOnWindowFocus: true,
  });

  // Domain and team choices: every domain the caller can create inboxes on,
  // with its team.
  const { data: assignments } = useQuery({
    queryKey: ["my-domains"],
    queryFn: () => api.get<{ data: DomainAssignment[] }>("/my/domains"),
    staleTime: 60_000,
  });
  const domainOptions = useMemo(() => {
    const m = new Map<string, string>();
    for (const a of assignments?.data ?? []) if (a.domain_name) m.set(a.domain_id, a.domain_name);
    return [...m].sort((a, b) => a[1].localeCompare(b[1]));
  }, [assignments]);
  const teamOptions = useMemo(() => {
    const m = new Map<string, string>();
    for (const a of assignments?.data ?? []) if (a.team_name) m.set(a.team_id, a.team_name);
    return [...m].sort((a, b) => a[1].localeCompare(b[1]));
  }, [assignments]);
  const teamName = useCallback((id?: string) => (id ? teamOptions.find(([t]) => t === id)?.[1] : undefined), [teamOptions]);

  const lastPage = Math.max(1, data?.total_pages ?? 1);
  useEffect(() => {
    if (data && filters.page > lastPage) setFilters({ page: lastPage });
  }, [data, filters.page, lastPage, setFilters]);

  const inboxes = useMemo(() => data?.data ?? [], [data]);
  const pageIds = useMemo(() => inboxes.map((i) => i.id), [inboxes]);
  const selection = useBulkSelection(pageIds, serializeInboxFilters({ ...filters, page: 1 }).toString());
  const known = useRef(new Map<string, string>());
  useEffect(() => {
    for (const i of inboxes) known.current.set(i.id, i.full_address || i.address);
  }, [inboxes]);

  const bulk = useBulkRunner();
  const [confirm, setConfirm] = useState<null | "delete" | "extend">(null);
  const count = selection.count;
  const noun: [string, string] = ["inbox", "inboxes"];

  const runInboxBulk = async (action: "delete" | "extend" | "mark_read") => {
    const words = { delete: ["Deleting", "deleted"], extend: ["Renewing", "renewed"], mark_read: ["Marking read", "marked read"] }[action];
    const res = await bulk.run({
      action,
      ids: Array.from(selection.selected),
      send: (ids) => api.post<BulkResult>("/inboxes/bulk", { action, ids }),
      progressLabel: words[0],
      noun,
      verb: words[1],
      labelFor: (id) => known.current.get(id),
    });
    qc.invalidateQueries({ queryKey: ["inboxes"] });
    qc.invalidateQueries({ queryKey: ["home-inboxes"] });
    qc.invalidateQueries({ queryKey: ["notifications"] });
    if (!res) return;
    if (action === "delete") selection.prune(goneIds(res));
    else selection.clear();
  };

  const filtered = hasActiveInboxFilters(filters);
  const total = data?.total ?? 0;

  return (
    <div className="space-y-4 pb-24">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-headline">Inboxes</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            Search, filter and manage every inbox you can reach.
          </p>
        </div>
        <Button asChild size="sm" className="h-9 gap-1.5">
          <Link href="/"><Plus className="h-4 w-4" aria-hidden="true" /> New inbox</Link>
        </Button>
      </div>

      {/* Filters */}
      <div role="search" aria-label="Search and filter inboxes" className="space-y-3 rounded-xl border bg-card p-3">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <div className="relative flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input
              type="search"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              maxLength={200}
              placeholder="Search by address or domain"
              aria-label="Search inboxes by address or domain"
              className="h-9 pl-8 pr-8 [&::-webkit-search-cancel-button]:hidden"
            />
            {searchInput && (
              <button
                type="button"
                onClick={() => setSearchInput("")}
                className="absolute right-2 top-1/2 flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-primary"
                aria-label="Clear search"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            )}
          </div>
          <Select value={filters.sort} onValueChange={(v) => setFilters({ sort: v as InboxSort, page: 1 })}>
            <SelectTrigger className="h-9 w-full sm:w-48" aria-label="Sort inboxes"><SelectValue /></SelectTrigger>
            <SelectContent>
              {INBOX_SORT_OPTIONS.map((o) => <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div role="group" aria-label="Status" className="flex overflow-hidden rounded-lg border">
            {INBOX_STATUS_OPTIONS.map((o) => (
              <button
                key={o.value}
                type="button"
                aria-pressed={filters.status === o.value}
                onClick={() => setFilters({ status: o.value, page: 1 })}
                className={cn(
                  "h-8 px-3 text-xs font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary",
                  filters.status === o.value ? "bg-primary/10 text-primary" : "bg-background text-muted-foreground hover:bg-muted hover:text-foreground",
                )}
              >
                {o.label}
              </button>
            ))}
          </div>
          <Select value={filters.domain || ANY} onValueChange={(v) => setFilters({ domain: v === ANY ? "" : v, page: 1 })}>
            <SelectTrigger className="h-8 w-[calc(50%-0.25rem)] text-xs sm:w-48" aria-label="Filter by domain"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value={ANY}>All domains</SelectItem>
              {domainOptions.map(([id, name]) => <SelectItem key={id} value={id}>{name}</SelectItem>)}
              {filters.domain && !domainOptions.some(([id]) => id === filters.domain) && (
                <SelectItem value={filters.domain}>Selected domain</SelectItem>
              )}
            </SelectContent>
          </Select>
          <Select value={filters.team || ANY} onValueChange={(v) => setFilters({ team: v === ANY ? "" : v, page: 1 })}>
            <SelectTrigger className="h-8 w-[calc(50%-0.25rem)] text-xs sm:w-44" aria-label="Filter by team"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value={ANY}>All teams</SelectItem>
              {teamOptions.map(([id, name]) => <SelectItem key={id} value={id}>{name}</SelectItem>)}
              {filters.team && !teamOptions.some(([id]) => id === filters.team) && (
                <SelectItem value={filters.team}>Selected team</SelectItem>
              )}
            </SelectContent>
          </Select>
          <button
            type="button"
            aria-pressed={filters.unread}
            onClick={() => setFilters({ unread: !filters.unread, page: 1 })}
            className={cn(
              "inline-flex h-8 items-center gap-1.5 rounded-lg border px-3 text-xs font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary",
              filters.unread ? "border-primary/40 bg-primary/10 text-primary" : "bg-background text-muted-foreground hover:bg-muted hover:text-foreground",
            )}
          >
            <Mail className="h-3.5 w-3.5" aria-hidden="true" /> Has unread
          </button>
          {filtered && (
            <Button variant="ghost" size="sm" className="h-8 text-xs" onClick={clearFilters}>
              Clear filters
            </Button>
          )}
        </div>
      </div>

      {/* List */}
      {isError ? (
        <ErrorState message="Failed to load inboxes" onRetry={() => refetch()} />
      ) : isLoading ? (
        <InboxTableSkeleton />
      ) : inboxes.length === 0 ? (
        filtered ? (
          <EmptyState
            icon={SearchX}
            title="No inboxes match these filters"
            description="Try another search, status or domain."
            action={{ label: "Clear filters", onClick: clearFilters }}
          />
        ) : (
          <EmptyState
            icon={InboxIcon}
            title="No active inboxes"
            description="Create a disposable inbox to start receiving mail."
            action={{ label: "Create an inbox", onClick: () => router.push("/") }}
          />
        )
      ) : (
        <div className={cn("overflow-hidden rounded-xl border bg-card transition-opacity", isFetching && "opacity-80")} aria-busy={isFetching}>
          <div className="flex items-center gap-3 border-b bg-muted/30 px-4 py-2">
            <SelectCheckbox
              checked={selection.pageState === "all"}
              indeterminate={selection.pageState === "some"}
              onToggle={selection.togglePage}
              label="Select all inboxes on this page"
            />
            <span className="text-xs text-muted-foreground tabular-nums" aria-live="polite">
              {total} {total === 1 ? "inbox" : "inboxes"}{filtered ? " match" : ""}
            </span>
            <span className="ml-auto hidden text-[11px] text-muted-foreground lg:inline">Shift-click to select a range</span>
          </div>

          {/* Desktop table */}
          <table className="hidden w-full table-fixed text-sm md:table">
            <caption className="sr-only">Inboxes, page {filters.page} of {lastPage}</caption>
            <thead>
              <tr className="border-b text-left text-xs text-muted-foreground">
                <th scope="col" className="w-12 px-4 py-2"><span className="sr-only">Selected</span></th>
                <th scope="col" className="px-2 py-2 font-medium">Address</th>
                <th scope="col" className="w-[13%] px-2 py-2 font-medium">Team</th>
                <th scope="col" className="w-[13%] px-2 py-2 font-medium">Emails</th>
                <th scope="col" className="w-[11%] px-2 py-2 font-medium">Last mail</th>
                <th scope="col" className="w-[11%] px-2 py-2 font-medium">Status</th>
                <th scope="col" className="w-[14%] px-4 py-2 text-right font-medium">Expiry</th>
              </tr>
            </thead>
            <tbody>
              {inboxes.map((inbox) => {
                const addr = inbox.full_address || inbox.address;
                const checked = selection.selected.has(inbox.id);
                return (
                  <tr key={inbox.id} className={cn("border-b last:border-0 transition-colors hover:bg-muted/40", checked && "bg-primary/[0.04]")}>
                    <td className="px-4 py-2.5">
                      <SelectCheckbox checked={checked} onToggle={(shift) => selection.toggle(inbox.id, shift)} label={`Select ${addr}`} />
                    </td>
                    <td className="px-2 py-2.5">
                      <Link href={`/inboxes/${inbox.id}`} className="block truncate font-mono text-[13px] font-medium hover:text-primary focus-visible:outline-2 focus-visible:outline-primary" title={addr}>
                        {addr.split("@")[0]}<span className="text-muted-foreground">@{addr.split("@")[1]}</span>
                      </Link>
                    </td>
                    <td className="truncate px-2 py-2.5 text-xs text-muted-foreground">{teamName(inbox.team_id) ?? "—"}</td>
                    <td className="px-2 py-2.5 tabular-nums">
                      <span className="text-xs">{inbox.email_count}</span>
                      {inbox.unread_count > 0 && (
                        <Badge className="ml-1.5 px-1.5 py-0 text-[10px]">{inbox.unread_count} unread</Badge>
                      )}
                    </td>
                    <td className="px-2 py-2.5 text-xs text-muted-foreground tabular-nums">
                      {inbox.last_email_at ? timeAgo(inbox.last_email_at, now) : "No mail yet"}
                    </td>
                    <td className="px-2 py-2.5"><StatusBadge inbox={inbox} now={now} /></td>
                    <td className="px-4 py-2.5 text-right text-xs text-muted-foreground tabular-nums whitespace-nowrap">{expiresLabel(inbox, now)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>

          {/* Mobile cards */}
          <ul className="divide-y md:hidden" aria-label="Inboxes">
            {inboxes.map((inbox) => {
              const addr = inbox.full_address || inbox.address;
              const checked = selection.selected.has(inbox.id);
              return (
                <li key={inbox.id} className={cn("flex items-start gap-3 px-4 py-3", checked && "bg-primary/[0.04]")}>
                  <div className="pt-0.5">
                    <SelectCheckbox checked={checked} onToggle={(shift) => selection.toggle(inbox.id, shift)} label={`Select ${addr}`} />
                  </div>
                  <div className="min-w-0 flex-1">
                    <Link href={`/inboxes/${inbox.id}`} className="block truncate font-mono text-[13px] font-medium focus-visible:outline-2 focus-visible:outline-primary">
                      {addr}
                    </Link>
                    <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
                      <StatusBadge inbox={inbox} now={now} />
                      <span className="tabular-nums">{inbox.email_count} {inbox.email_count === 1 ? "email" : "emails"}</span>
                      {inbox.unread_count > 0 && <Badge className="px-1.5 py-0 text-[10px]">{inbox.unread_count} unread</Badge>}
                      {teamName(inbox.team_id) && <span>{teamName(inbox.team_id)}</span>}
                    </div>
                    <div className="mt-1 flex items-center gap-1 text-[11px] text-muted-foreground tabular-nums">
                      <Clock className="h-3 w-3" aria-hidden="true" />
                      {expiresLabel(inbox, now)}
                      {inbox.last_email_at && <span> · last mail {timeAgo(inbox.last_email_at, now)}</span>}
                    </div>
                  </div>
                </li>
              );
            })}
          </ul>

          {lastPage > 1 && (
            <div className="border-t px-2">
              <Pagination page={filters.page} totalPages={lastPage} onPageChange={(p) => setFilters({ page: p })} />
            </div>
          )}
        </div>
      )}

      <BulkActionBar
        count={count}
        noun={noun}
        onClear={selection.clear}
        progress={bulk.progress}
        className="sticky bottom-4 mx-auto max-w-3xl"
      >
        <Button variant="outline" size="sm" className="h-8 gap-1 text-xs" onClick={() => runInboxBulk("mark_read")}>
          <CheckCheck className="h-3.5 w-3.5" aria-hidden="true" /> Mark read
        </Button>
        <Button variant="outline" size="sm" className="h-8 gap-1 text-xs" onClick={() => setConfirm("extend")}>
          <Timer className="h-3.5 w-3.5" aria-hidden="true" /> Renew
        </Button>
        <Button variant="outline" size="sm" className="h-8 gap-1 text-xs text-destructive hover:text-destructive" onClick={() => setConfirm("delete")}>
          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" /> Delete
        </Button>
      </BulkActionBar>

      <BulkConfirmDialog
        open={confirm === "delete"}
        onOpenChange={(o) => setConfirm(o ? "delete" : null)}
        title={`Delete ${count} ${count === 1 ? "inbox" : "inboxes"}?`}
        description={`${count === 1 ? "The inbox stops" : `All ${count} inboxes stop`} receiving mail at once, and every email and attachment in ${count === 1 ? "it is" : "them is"} deleted permanently. This cannot be undone.`}
        confirmLabel={`Delete ${count}`}
        onConfirm={() => { setConfirm(null); void runInboxBulk("delete"); }}
      />
      <BulkConfirmDialog
        open={confirm === "extend"}
        onOpenChange={(o) => setConfirm(o ? "extend" : null)}
        title={`Renew ${count} ${count === 1 ? "inbox" : "inboxes"}?`}
        description="Each selected inbox is renewed from now by your organization's renewal policy (its original lifetime unless set otherwise), up to its team's maximum. Expired inboxes cannot be renewed and are listed as not processed."
        confirmLabel={`Renew ${count}`}
        destructive={false}
        onConfirm={() => { setConfirm(null); void runInboxBulk("extend"); }}
      />
      {bulk.reportDialog}
    </div>
  );
}

function InboxTableSkeleton() {
  return (
    <div className="space-y-2 rounded-xl border p-4" aria-label="Loading inboxes">
      {Array.from({ length: 6 }).map((_, i) => (
        <div key={i} className="flex items-center gap-3">
          <Skeleton className="h-4 w-4 rounded" />
          <Skeleton className="h-4 flex-1" />
          <Skeleton className="h-4 w-16" />
          <Skeleton className="h-4 w-20" />
        </div>
      ))}
    </div>
  );
}
