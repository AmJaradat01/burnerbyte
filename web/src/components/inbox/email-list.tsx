"use client";

import { useMemo, useState } from "react";
import { timeAgo } from "@/lib/time";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { Pagination } from "@/components/pagination";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { SelectCheckbox } from "@/components/bulk/select-checkbox";
import { cn } from "@/lib/utils";
import {
  activeFilterCount, dateRangeError, hasActiveFilters, highlightParts, MAX_QUERY_LENGTH,
  type EmailFilters, type ReadFilter,
} from "@/lib/email-filters";
import { ArrowDownUp, CalendarRange, Paperclip, RefreshCw, Search, SearchX, X } from "lucide-react";
import type { EmailSummary } from "@/types";

/** A readable sender: the From header's display name, else the address's local part. */
export function senderLabel(email: Pick<EmailSummary, "from_address" | "from_name">): string {
  if (email.from_name) return email.from_name;
  const local = email.from_address.split("@")[0] || email.from_address;
  return local.replace(/[._-]/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());
}

/* ── Date grouping ── */

function dateLabel(dateStr: string): string {
  const d = new Date(dateStr);
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const yesterday = new Date(today.getTime() - 86400000);
  const emailDate = new Date(d.getFullYear(), d.getMonth(), d.getDate());

  if (emailDate.getTime() === today.getTime()) return "Today";
  if (emailDate.getTime() === yesterday.getTime()) return "Yesterday";
  if (now.getTime() - emailDate.getTime() < 7 * 86400000) {
    return d.toLocaleDateString(undefined, { weekday: "long" });
  }
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric", year: now.getFullYear() !== d.getFullYear() ? "numeric" : undefined });
}

interface EmailGroup {
  key: string;
  label: string;
  emails: EmailSummary[];
}

function groupByDate(emails: EmailSummary[]): EmailGroup[] {
  const groups: EmailGroup[] = [];
  let currentLabel = "";
  for (const e of emails) {
    const label = dateLabel(e.received_at);
    if (label !== currentLabel) {
      currentLabel = label;
      groups.push({ key: `${label}-${groups.length}`, label, emails: [] });
    }
    groups[groups.length - 1].emails.push(e);
  }
  return groups;
}

/** Marks the parts of `text` that match the search. */
function Highlight({ text, query }: { text: string; query: string }) {
  const parts = useMemo(() => highlightParts(text, query), [text, query]);
  return (
    <>
      {parts.map((p, i) =>
        p.match ? (
          <mark key={i} className="rounded-sm bg-amber-200/80 px-0.5 text-foreground">{p.text}</mark>
        ) : (
          <span key={i}>{p.text}</span>
        ),
      )}
    </>
  );
}

/* ── Props ── */

interface EmailListProps {
  emails: EmailSummary[];
  totalEmails: number;
  totalPages: number;
  filters: EmailFilters;
  searchInput: string;
  selectedEmailId: string | null;
  isLoading: boolean;
  isFetching: boolean;
  isError: boolean;
  onSearchInput: (v: string) => void;
  onFiltersChange: (patch: Partial<EmailFilters>) => void;
  onClearFilters: () => void;
  onPageChange: (p: number) => void;
  onSelect: (id: string) => void;
  onRetry: () => void;
  /** Bulk selection. */
  checked: ReadonlySet<string>;
  pageState: "none" | "some" | "all";
  onToggleChecked: (id: string, shift: boolean) => void;
  onTogglePage: () => void;
  /** The bulk action bar, shown above the list while rows are checked (null otherwise). */
  bulkBar: React.ReactNode;
}

const READ_OPTIONS: { value: ReadFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "unread", label: "Unread" },
  { value: "read", label: "Read" },
];

const chip = "inline-flex h-7 shrink-0 items-center gap-1 rounded-full border px-2.5 text-xs font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary";
const chipOn = "border-primary/40 bg-primary/10 text-primary";
const chipOff = "bg-background text-muted-foreground hover:bg-muted hover:text-foreground";

export function EmailList({
  emails, totalEmails, totalPages, filters, searchInput, selectedEmailId,
  isLoading, isFetching, isError, onSearchInput, onFiltersChange, onClearFilters, onPageChange, onSelect, onRetry,
  checked, pageState, onToggleChecked, onTogglePage, bulkBar,
}: EmailListProps) {
  const groups = useMemo(() => groupByDate(emails), [emails]);
  const filtered = hasActiveFilters(filters);
  const query = filters.q.trim();

  return (
    <>
      {/* Search and filters */}
      <div className="space-y-2 border-b bg-background p-2.5" role="search" aria-label="Search and filter emails">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
          <Input
            type="search"
            value={searchInput}
            onChange={(e) => onSearchInput(e.target.value)}
            maxLength={MAX_QUERY_LENGTH}
            placeholder="Search sender, subject or text"
            aria-label="Search emails by sender, subject or text"
            className="h-8 bg-muted/50 pl-8 pr-8 text-sm [&::-webkit-search-cancel-button]:hidden"
          />
          {searchInput && (
            <button
              type="button"
              onClick={() => onSearchInput("")}
              className="absolute right-1.5 top-1/2 flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-primary"
              aria-label="Clear search"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <div role="group" aria-label="Read status" className="flex shrink-0 overflow-hidden rounded-full border">
            {READ_OPTIONS.map((o) => (
              <button
                key={o.value}
                type="button"
                aria-pressed={filters.read === o.value}
                onClick={() => onFiltersChange({ read: o.value, page: 1 })}
                className={cn(
                  "h-7 px-2.5 text-xs font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary",
                  filters.read === o.value ? "bg-primary/10 text-primary" : "bg-background text-muted-foreground hover:bg-muted hover:text-foreground",
                )}
              >
                {o.label}
              </button>
            ))}
          </div>
          <button
            type="button"
            aria-pressed={filters.attachments}
            onClick={() => onFiltersChange({ attachments: !filters.attachments, page: 1 })}
            className={cn(chip, filters.attachments ? chipOn : chipOff)}
          >
            <Paperclip className="h-3 w-3" aria-hidden="true" /> Attachments
          </button>
          <DateRangeChip filters={filters} onApply={(from, to) => onFiltersChange({ from, to, page: 1 })} />
          <button
            type="button"
            onClick={() => onFiltersChange({ sort: filters.sort === "newest" ? "oldest" : "newest", page: 1 })}
            className={cn(chip, chipOff)}
            aria-label={`Sorted ${filters.sort === "newest" ? "newest first" : "oldest first"}. Change sort order`}
          >
            <ArrowDownUp className="h-3 w-3" aria-hidden="true" />
            {filters.sort === "newest" ? "Newest" : "Oldest"}
          </button>
        </div>
      </div>

      {/* List header: select-all and the count, then the bulk bar while rows are checked */}
      {emails.length > 0 && (
        <div className="flex shrink-0 items-center gap-2.5 border-b bg-background px-3 py-1.5">
          <SelectCheckbox
            checked={pageState === "all"}
            indeterminate={pageState === "some"}
            onToggle={onTogglePage}
            label="Select all emails on this page"
          />
          <span className="text-xs text-muted-foreground tabular-nums" aria-live="polite">
            {filtered ? `${totalEmails} ${totalEmails === 1 ? "match" : "matches"}` : `${totalEmails} ${totalEmails === 1 ? "email" : "emails"}`}
          </span>
          {filtered && (
            <button
              type="button"
              onClick={onClearFilters}
              className="ml-auto text-xs font-medium text-primary hover:underline focus-visible:outline-2 focus-visible:outline-primary"
            >
              Clear filters ({activeFilterCount(filters)})
            </button>
          )}
        </div>
      )}
      {bulkBar}

      {/* List */}
      <div className={cn("flex-1 overflow-y-auto transition-opacity", isFetching && !isLoading && "opacity-70")} aria-busy={isFetching}>
        {isError ? (
          <div className="p-4"><ErrorState message="Failed to load" onRetry={onRetry} /></div>
        ) : isLoading ? (
          <EmailListSkeleton />
        ) : emails.length === 0 ? (
          <EmptyList filtered={filtered} onClearFilters={onClearFilters} />
        ) : (
          <>
            {groups.map((group) => (
              <div key={group.key} role="group" aria-label={group.label}>
                <div className="sticky top-0 z-10 border-b bg-muted/80 px-3 py-1.5 backdrop-blur-sm">
                  <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                    {group.label}
                  </span>
                </div>
                {group.emails.map((e) => (
                  <EmailRow
                    key={e.id}
                    email={e}
                    query={query}
                    selected={selectedEmailId === e.id}
                    checked={checked.has(e.id)}
                    onToggleChecked={(shift) => onToggleChecked(e.id, shift)}
                    onClick={() => onSelect(e.id)}
                  />
                ))}
              </div>
            ))}
            {totalPages > 1 && (
              <div className="border-t bg-background p-2">
                <Pagination page={filters.page} totalPages={totalPages} onPageChange={onPageChange} />
              </div>
            )}
          </>
        )}
      </div>
    </>
  );
}

/* ── Date range ── */

function formatDay(day: string): string {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function DateRangeChip({ filters, onApply }: { filters: EmailFilters; onApply: (from: string, to: string) => void }) {
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState(filters.from);
  const [to, setTo] = useState(filters.to);
  const active = !!(filters.from || filters.to);
  const error = dateRangeError({ from, to });
  const label = !active
    ? "Date"
    : filters.from && filters.to
      ? filters.from === filters.to ? formatDay(filters.from) : `${formatDay(filters.from)} – ${formatDay(filters.to)}`
      : filters.from ? `Since ${formatDay(filters.from)}` : `Until ${formatDay(filters.to)}`;

  return (
    <Popover
      open={open}
      onOpenChange={(o) => {
        if (o) { setFrom(filters.from); setTo(filters.to); }
        setOpen(o);
      }}
    >
      <PopoverTrigger asChild>
        <button type="button" className={cn(chip, active ? chipOn : chipOff)} aria-label={active ? `Received: ${label}. Change date range` : "Filter by date received"}>
          <CalendarRange className="h-3 w-3" aria-hidden="true" /> {label}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-64 space-y-3">
        <p className="text-sm font-medium">Received between</p>
        <div className="grid gap-2">
          <label className="grid gap-1 text-xs text-muted-foreground">
            From
            <Input type="date" value={from} max={to || undefined} onChange={(e) => setFrom(e.target.value)} className="h-8 text-sm" />
          </label>
          <label className="grid gap-1 text-xs text-muted-foreground">
            To
            <Input type="date" value={to} min={from || undefined} onChange={(e) => setTo(e.target.value)} className="h-8 text-sm" />
          </label>
        </div>
        {error && <p className="text-xs text-destructive" role="alert">{error}</p>}
        <div className="flex justify-between gap-2">
          <Button
            variant="ghost"
            size="sm"
            className="h-8 text-xs"
            onClick={() => { onApply("", ""); setOpen(false); }}
            disabled={!active && !from && !to}
          >
            Any date
          </Button>
          <Button size="sm" className="h-8 text-xs" disabled={!!error} onClick={() => { onApply(from, to); setOpen(false); }}>
            Apply
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

/* ── Email row ── */

function EmailRow({ email, query, selected, checked, onToggleChecked, onClick }: {
  email: EmailSummary;
  query: string;
  selected: boolean;
  checked: boolean;
  onToggleChecked: (shift: boolean) => void;
  onClick: () => void;
}) {
  const name = senderLabel(email);
  const unread = !email.is_read;
  // The address is shown under a display name only when the search matched
  // it, so the reader can see why the email is listed.
  const addressMatched = !!query && !!email.from_name && email.from_address.toLocaleLowerCase().includes(query.toLocaleLowerCase());

  return (
    <div
      className={cn(
        "group flex items-start gap-2.5 border-b px-3 py-2.5 transition-colors",
        selected ? "bg-primary/[0.08]" : checked ? "bg-primary/[0.04]" : unread ? "bg-background hover:bg-muted/60" : "hover:bg-muted/40",
      )}
    >
      <div className="flex h-8 shrink-0 items-center">
        <SelectCheckbox checked={checked} onToggle={onToggleChecked} label={`Select email from ${name}: ${email.subject || "no subject"}`} />
      </div>
      <button
        type="button"
        onClick={onClick}
        aria-current={selected ? "true" : undefined}
        className="min-w-0 flex-1 rounded text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
      >
        {/* Row 1: sender + time */}
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            {unread && (
              <>
                <span className="h-2 w-2 shrink-0 rounded-full bg-primary" aria-hidden="true" />
                <span className="sr-only">Unread.</span>
              </>
            )}
            <p dir="auto" className={cn("truncate text-start text-sm", unread ? "font-semibold text-foreground" : "text-muted-foreground")} title={email.from_address}>
              <Highlight text={name} query={query} />
            </p>
          </div>
          <span className="shrink-0 text-[10px] text-muted-foreground tabular-nums">{timeAgo(email.received_at)}</span>
        </div>
        {addressMatched && (
          <p className="truncate font-mono text-[11px] text-muted-foreground"><Highlight text={email.from_address} query={query} /></p>
        )}

        {/* Row 2: subject */}
        <p dir="auto" className={cn("mt-0.5 truncate text-start text-[13px]", unread ? "font-medium text-foreground" : "text-muted-foreground")}>
          {email.subject ? <Highlight text={email.subject} query={query} /> : "(no subject)"}
        </p>

        {/* Row 3: snippet + meta */}
        <div className="mt-0.5 flex items-center gap-1.5">
          <p dir="auto" className="min-w-0 flex-1 truncate text-start text-xs text-muted-foreground/80">
            {email.snippet ? <Highlight text={email.snippet} query={query} /> : "\u00A0"}
          </p>
          {email.has_attachments && (
            <>
              <Paperclip className="h-3 w-3 shrink-0 text-muted-foreground/60" aria-hidden="true" />
              <span className="sr-only">Has attachments.</span>
            </>
          )}
        </div>
      </button>
    </div>
  );
}

/* ── Empty state ── */

function EmptyList({ filtered, onClearFilters }: { filtered: boolean; onClearFilters: () => void }) {
  return (
    <div className="flex h-full flex-col items-center justify-start gap-1 p-6 pt-[12vh] text-center">
      {filtered ? (
        <>
          <SearchX className="mb-2 h-6 w-6 text-muted-foreground" aria-hidden="true" />
          <p className="text-sm font-medium">No emails match these filters</p>
          <p className="text-xs text-muted-foreground">Try other words, or widen the date range.</p>
          <Button variant="outline" size="sm" className="mt-3 h-8 text-xs" onClick={onClearFilters}>
            Clear filters
          </Button>
        </>
      ) : (
        <>
          <p className="text-sm font-medium">No emails yet</p>
          <p className="text-xs text-muted-foreground">Waiting for incoming mail</p>
          <span className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground/60">
            <RefreshCw className="h-3 w-3 motion-safe:animate-spin" aria-hidden="true" />
            Listening
          </span>
        </>
      )}
    </div>
  );
}

/* ── Skeleton ── */

export function EmailListSkeleton() {
  return (
    <div aria-label="Loading emails">
      {Array.from({ length: 6 }).map((_, i) => (
        <div key={i} className="border-b px-3 py-2.5">
          <div className="flex items-start gap-2.5">
            <Skeleton className="mt-2 h-4 w-4 shrink-0 rounded" />
            <div className="flex-1 space-y-1.5">
              <div className="flex justify-between">
                <Skeleton className="h-3.5 w-28" />
                <Skeleton className="h-3 w-10" />
              </div>
              <Skeleton className="h-3.5 w-4/5" />
              <Skeleton className="h-3 w-3/5" />
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}
