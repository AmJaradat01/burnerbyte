"use client";

import { Suspense, useState, useCallback, useEffect, useMemo, useRef } from "react";
import { useParams, useRouter, useSearchParams } from "next/navigation";
import { api } from "@/lib/api";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { useInboxSocket, type SocketStatus } from "@/hooks/use-inbox-socket";
import { useKeyboardShortcuts } from "@/hooks/use-keyboard-shortcuts";
import { useDebounce } from "@/hooks/use-debounce";
import { copyToClipboard } from "@/lib/clipboard";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { toast } from "sonner";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmailList, senderLabel } from "@/components/inbox/email-list";
import { BulkActionBar } from "@/components/bulk/bulk-action-bar";
import { BulkConfirmDialog } from "@/components/bulk/bulk-confirm-dialog";
import { useBulkRunner } from "@/components/bulk/use-bulk-runner";
import { useBulkSelection } from "@/hooks/use-bulk-selection";
import { goneIds } from "@/lib/bulk";
import {
  DEFAULT_EMAIL_FILTERS, emailFilterParams, hasActiveFilters, matchReceivedEmail, parseEmailFilters, serializeEmailFilters,
  type EmailFilters, type ReceivedEmail,
} from "@/lib/email-filters";
import { EmailPreview } from "@/components/inbox/email-preview";
import { InboxEmptyPreview } from "@/components/inbox/inbox-empty-preview";
import {
  ArrowLeft, Check, CheckCircle2, Copy, Inbox as InboxIcon, Mail, MailOpen, CheckCheck, ShieldOff, Timer, Trash2, Wifi, WifiOff, XCircle, MailCheck, MailMinus,
} from "lucide-react";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { NotFoundState } from "@/components/not-found-state";
import { isForbiddenResource, isMissingResource, retryUnlessMissing } from "@/lib/missing-resource";
import type { BulkResult, EmailSummary, Email, Inbox, PaginatedResponse } from "@/types";
import { errorMessage } from "@/lib/errors";
import { createSeenEvents, liveEventKey } from "@/lib/live-events";

/* ── Countdown ──
   Renders the time remaining as monospace text. Color promotes to destructive
   when the inbox is within 10 minutes of expiry; otherwise stays muted. No
   surrounding pill: visual intensity is rationed (Quiet Accent Rule). */

/** Formats a Go-duration string for display: "1h0m0s" → "1h", "15m0s" → "15m" */
function formatTtlLabel(ttl: string): string {
  const h = ttl.match(/(\d+)h/);
  const m = ttl.match(/(\d+)m/);
  const hours = h ? parseInt(h[1]) : 0;
  const mins = m ? parseInt(m[1]) : 0;
  if (hours > 0 && mins > 0) return `${hours}h${mins}m`;
  if (hours > 0) return `${hours}h`;
  if (mins > 0) return `${mins}m`;
  return ttl;
}

function Countdown({ expiresAt }: { expiresAt: string }) {
  const [remaining, setRemaining] = useState("");
  const [urgent, setUrgent] = useState(false);
  useEffect(() => {
    const update = () => {
      const diff = new Date(expiresAt).getTime() - Date.now();
      if (diff <= 0) { setRemaining("Expired"); setUrgent(true); return; }
      setUrgent(diff < 600000);
      const h = Math.floor(diff / 3600000);
      const m = Math.floor((diff % 3600000) / 60000);
      const s = Math.floor((diff % 60000) / 1000);
      setRemaining(h > 0 ? `${h}h ${m}m ${s}s` : `${m}m ${s}s`);
    };
    update();
    const iv = setInterval(update, 1000);
    return () => clearInterval(iv);
  }, [expiresAt]);
  return (
    <span
      className={`font-mono text-xs tabular-nums ${urgent ? "text-destructive font-semibold" : "text-muted-foreground"}`}
      aria-label={urgent ? `Inbox expires in ${remaining}` : `Time remaining: ${remaining}`}
    >
      {remaining}
    </span>
  );
}

/* ── WebSocket status indicator ── */

function SocketIndicator({ status }: { status: SocketStatus }) {
  if (status === "connected") {
    return (
      <span
        className="flex items-center gap-1 text-xs text-success"
        title="Live, listening for new emails"
        role="status"
        aria-label="Connected, listening for new emails"
      >
        <span className="h-1.5 w-1.5 rounded-full bg-success" aria-hidden="true" />
        <Wifi className="h-3 w-3" aria-hidden="true" />
      </span>
    );
  }
  if (status === "connecting") {
    return (
      <span
        className="flex items-center gap-1 text-xs text-muted-foreground"
        title="Connecting"
        role="status"
        aria-label="Connecting to live updates"
      >
        <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/50" aria-hidden="true" />
        <Wifi className="h-3 w-3 opacity-60" aria-hidden="true" />
      </span>
    );
  }
  if (status === "closed") {
    return (
      <span
        className="flex items-center gap-1 text-xs text-muted-foreground"
        title="Live updates unavailable — reload the page to try again"
        role="status"
        aria-label="Live updates unavailable"
      >
        <span className="h-1.5 w-1.5 rounded-full bg-destructive/70" aria-hidden="true" />
        <WifiOff className="h-3 w-3 opacity-60" aria-hidden="true" />
      </span>
    );
  }
  return (
    <span
      className="flex items-center gap-1 text-xs text-muted-foreground"
      title="Disconnected, reconnecting"
      role="status"
      aria-label="Disconnected from live updates, reconnecting"
    >
      <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/50" aria-hidden="true" />
      <WifiOff className="h-3 w-3 opacity-60" aria-hidden="true" />
    </span>
  );
}

/* ── Missing, off-limits or failed inbox ── */

function InboxUnavailable({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  if (isMissingResource(error)) {
    return (
      <NotFoundState
        icon={InboxIcon}
        headingLevel={1}
        title="Inbox not found"
        description="This inbox does not exist. It may have expired and been removed, or been deleted."
        primary={{ href: "/", label: "Go to your inboxes" }}
      />
    );
  }
  if (isForbiddenResource(error)) {
    return (
      <NotFoundState
        icon={ShieldOff}
        headingLevel={1}
        title="No access to this inbox"
        description="This inbox belongs to a team you are not a member of. Ask a team lead if you need it."
        primary={{ href: "/", label: "Go to your inboxes" }}
      />
    );
  }
  return <ErrorState message="Failed to load this inbox" onRetry={onRetry} />;
}

/* ── Main page ── */

const EMAILS_PER_PAGE = 30;

/** Socket messages this page acts on (internal/realtime). */
interface SocketMessage {
  type?: string;
  data?: ReceivedEmail & { action?: string; email_ids?: string[] };
}

// useSearchParams needs a Suspense boundary for the page to render on the server.
export default function InboxDetailPage() {
  return (
    <Suspense fallback={null}>
      <InboxDetail />
    </Suspense>
  );
}

function InboxDetail() {
  const { id } = useParams<{ id: string }>();
  const router = useRouter();
  const searchParams = useSearchParams();
  const qc = useQueryClient();
  const [selectedEmailId, setSelectedEmailId] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  // The filters live in the URL, so a filtered view survives a reload and
  // can be shared; the search box keeps its own text while typing and
  // writes it to the URL once the typing pauses.
  const filters = useMemo(() => parseEmailFilters(new URLSearchParams(searchParams.toString())), [searchParams]);
  const filtersRef = useRef(filters);
  useEffect(() => { filtersRef.current = filters; }, [filters]);
  const setFilters = useCallback((patch: Partial<EmailFilters>) => {
    const next = { ...filtersRef.current, ...patch };
    const qs = serializeEmailFilters(next, new URLSearchParams(window.location.search)).toString();
    router.replace(qs ? `?${qs}` : window.location.pathname, { scroll: false });
  }, [router]);

  const [searchInput, setSearchInput] = useState(filters.q);
  const [urlQ, setUrlQ] = useState(filters.q);
  if (urlQ !== filters.q) {
    // The query changed from outside the box (clear filters, back button).
    setUrlQ(filters.q);
    setSearchInput(filters.q);
  }
  const debouncedSearch = useDebounce(searchInput, 300);
  useEffect(() => {
    if (debouncedSearch !== filtersRef.current.q) setFilters({ q: debouncedSearch, page: 1 });
  }, [debouncedSearch, setFilters]);

  const filterKey = serializeEmailFilters(filters).toString();
  const filtered = hasActiveFilters(filters);
  const clearFilters = useCallback(() => {
    setSearchInput("");
    setFilters({ ...DEFAULT_EMAIL_FILTERS, sort: filtersRef.current.sort });
  }, [setFilters]);

  const { data: inbox, error: inboxError, refetch: refetchInbox } = useQuery({
    queryKey: ["inbox", id],
    queryFn: () => api.get<Inbox>(`/inboxes/${id}`),
    retry: retryUnlessMissing,
  });

  useEffect(() => {
    if (inbox && !inbox.is_active) {
      toast.error("This inbox has expired");
      router.replace("/");
    }
  }, [inbox, router]);

  const { data: emailsData, isLoading: emailsLoading, isFetching: emailsFetching, isError: emailsError, refetch: refetchEmails } = useQuery({
    queryKey: ["emails", id, filterKey],
    queryFn: () => api.get<PaginatedResponse<EmailSummary>>(`/inboxes/${id}/emails`, emailFilterParams(filters, EMAILS_PER_PAGE)),
    placeholderData: (prev) => prev,
    retry: retryUnlessMissing,
  });

  // The unfiltered total for the header, while a filter narrows the list.
  const { data: allEmailsCount } = useQuery({
    queryKey: ["emails", id, "count"],
    queryFn: () => api.get<PaginatedResponse<EmailSummary>>(`/inboxes/${id}/emails`, { page: "1", per_page: "1" }),
    enabled: filtered,
  });

  // A page can empty out (deleted emails, a narrower filter): step back.
  const lastPage = Math.max(1, emailsData?.total_pages ?? 1);
  useEffect(() => {
    if (emailsData && filters.page > lastPage) setFilters({ page: lastPage });
  }, [emailsData, filters.page, lastPage, setFilters]);

  const pageEmails = useMemo(() => emailsData?.data ?? [], [emailsData]);
  const pageIds = useMemo(() => pageEmails.map((e) => e.id), [pageEmails]);
  // A new filter is a new list: what was checked in the old one is dropped.
  const selection = useBulkSelection(pageIds, `${id}|${serializeEmailFilters({ ...filters, page: 1 }).toString()}`);
  const { prune: pruneSelection } = selection;
  // Remember what each checked email looked like, to name it in a failure list.
  const known = useRef(new Map<string, string>());
  useEffect(() => {
    for (const e of pageEmails) known.current.set(e.id, `${senderLabel(e)}: ${e.subject || "(no subject)"}`);
  }, [pageEmails]);
  const bulk = useBulkRunner();
  const [confirmDelete, setConfirmDelete] = useState(false);

  const { data: selectedEmail } = useQuery({
    queryKey: ["email", selectedEmailId],
    queryFn: () => api.get<Email>(`/emails/${selectedEmailId}`),
    enabled: !!selectedEmailId,
  });

  const extend = useMutation({
    mutationFn: () => api.post(`/inboxes/${id}/extend`, {}),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["inbox", id] }); toast.success("Inbox renewed"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const toggleRead = useMutation({
    mutationFn: ({ emailId, is_read }: { emailId: string; is_read: boolean }) =>
      api.patch(`/emails/${emailId}`, { is_read }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["emails", id] });
      qc.invalidateQueries({ queryKey: ["email", selectedEmailId] });
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to update email")),
  });

  const deleteEmail = useMutation({
    mutationFn: (emailId: string) => api.del(`/emails/${emailId}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["emails", id] });
      setSelectedEmailId(null);
      toast.success("Email deleted");
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const deleteInbox = useMutation({
    mutationFn: () => api.del(`/inboxes/${id}`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["notifications"] }); toast.success("Inbox deleted"); router.push("/"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const markAllRead = useMutation({
    mutationFn: () => api.post<{ marked: number }>(`/inboxes/${id}/emails/mark-all-read`, {}),
    onSuccess: (data) => {
      qc.invalidateQueries({ queryKey: ["emails", id] });
      qc.invalidateQueries({ queryKey: ["inbox", id] });
      if (selectedEmailId) qc.invalidateQueries({ queryKey: ["email", selectedEmailId] });
      toast.success(`Marked ${data.marked} email${data.marked !== 1 ? "s" : ""} as read`);
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const runEmailBulk = async (action: "mark_read" | "mark_unread" | "delete") => {
    const ids = Array.from(selection.selected);
    const words = {
      mark_read: ["Marking read", "marked read"],
      mark_unread: ["Marking unread", "marked unread"],
      delete: ["Deleting", "deleted"],
    }[action];
    const res = await bulk.run({
      action,
      ids,
      send: (chunk) => api.post<BulkResult>("/emails/bulk", { action, ids: chunk }),
      progressLabel: words[0],
      noun: ["email", "emails"],
      verb: words[1],
      labelFor: (emailId) => known.current.get(emailId),
    });
    qc.invalidateQueries({ queryKey: ["emails", id] });
    qc.invalidateQueries({ queryKey: ["inbox", id] });
    if (selectedEmailId) qc.invalidateQueries({ queryKey: ["email", selectedEmailId] });
    if (!res) return;
    if (action === "delete") {
      const gone = goneIds(res);
      pruneSelection(gone);
      if (selectedEmailId && gone.includes(selectedEmailId)) setSelectedEmailId(null);
    }
  };

  // Live updates. A new email refreshes the list only when it can belong in
  // the current view; one that the active filters exclude is announced with
  // a way to show it. Bulk changes made elsewhere (another tab, the API)
  // refresh the list and close an email that was deleted.
  // Live events arrive at least once: a repeated email.received refreshes
  // the list but shows no second toast.
  const seenEvents = useRef(createSeenEvents());
  const onSocketMessage = useCallback((raw: unknown) => {
    const msg = (raw ?? {}) as SocketMessage;
    qc.invalidateQueries({ queryKey: ["inbox", id] });
    if (msg.type === "email.received") {
      if (!seenEvents.current.firstTime(liveEventKey(msg))) {
        qc.invalidateQueries({ queryKey: ["emails", id] });
        return;
      }
      if (matchReceivedEmail(msg.data ?? {}, filtersRef.current) === "no-match") {
        toast("New email received", {
          description: "It is hidden by your current filters.",
          action: { label: "Show all", onClick: clearFilters },
        });
        return;
      }
      qc.invalidateQueries({ queryKey: ["emails", id] });
      toast.success("New email received");
      return;
    }
    if (msg.type === "emails.changed") {
      qc.invalidateQueries({ queryKey: ["emails", id] });
      const ids = msg.data?.email_ids ?? [];
      if (msg.data?.action === "delete") {
        pruneSelection(ids);
        setSelectedEmailId((cur) => (cur && ids.includes(cur) ? null : cur));
      } else {
        // Read state changed: refresh the open email (only the shown one refetches).
        qc.invalidateQueries({ queryKey: ["email"] });
      }
    }
  }, [qc, id, clearFilters, pruneSelection]);

  // Only listen while the inbox is known to be live. A refused handshake
  // usually means it was deleted or expired since it loaded: re-check it, and
  // the inboxError / is_active handling above takes the reader away and
  // disables the socket instead of it retrying forever.
  const socketStatus = useInboxSocket(id, onSocketMessage, {
    enabled: !!inbox?.is_active && !inboxError,
    onConnectFailed: () => qc.invalidateQueries({ queryKey: ["inbox", id] }),
  });

  /* Keyboard navigation (j/k or arrows through the list, Escape to close).
     Shares the global shortcut guards: nothing happens while typing, while a
     dialog or menu is open, with modifier keys, or when something else has
     already handled the key — and the key is only claimed (preventDefault)
     when the selection actually moves, so arrows still scroll otherwise. */
  const moveSelection = (delta: 1 | -1): boolean => {
    const list = emailsData?.data ?? [];
    if (list.length === 0) return false;
    const idx = list.findIndex((em) => em.id === selectedEmailId);
    let next: number;
    if (idx === -1) next = delta === 1 ? 0 : list.length - 1;
    else next = (idx + delta + list.length) % list.length;
    if (list[next].id === selectedEmailId) return false;
    setSelectedEmailId(list[next].id);
    return true;
  };
  const closePreview = (): boolean => {
    if (!selectedEmailId) return false;
    setSelectedEmailId(null);
    return true;
  };
  const toggleChecked = (): boolean => {
    if (!selectedEmailId) return false;
    selection.toggle(selectedEmailId);
    return true;
  };
  useKeyboardShortcuts({
    x: toggleChecked,
    j: () => moveSelection(1),
    ArrowDown: () => moveSelection(1),
    k: () => moveSelection(-1),
    ArrowUp: () => moveSelection(-1),
    Escape: closePreview,
  });

  const copyAddress = () => {
    if (!inbox) return;
    copyToClipboard(inbox.full_address || inbox.address);
    setCopied(true);
    toast.success("Copied!");
    setTimeout(() => setCopied(false), 1500);
  };

  if (inboxError) return <InboxUnavailable error={inboxError} onRetry={() => refetchInbox()} />;

  const address = inbox?.full_address || inbox?.address || "";
  const emails = pageEmails;
  const totalEmails = emailsData?.total ?? 0;
  // The header counts the whole inbox, whatever the filters show.
  const inboxEmailCount = filtered ? (allEmailsCount?.total ?? 0) : totalEmails;

  return (
    <div className="flex min-w-0 flex-col h-[calc(100vh-4rem)]">
      {/* ── Top bar ── */}
      <div className="shrink-0 bg-background px-4 py-3 border-b">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            <Button variant="outline" size="sm" className="shrink-0 h-8 w-8 p-0" onClick={() => router.push("/")} aria-label="Back to inboxes">
              <ArrowLeft className="h-4 w-4" />
            </Button>
            <div className="min-w-0">
              {address ? (
                <div className="flex items-center gap-2">
                  <div className="h-9 w-9 rounded-lg bg-primary/10 flex items-center justify-center shrink-0" aria-hidden="true">
                    <Mail className="h-4.5 w-4.5 text-primary" />
                  </div>
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <h1 className="font-mono text-base font-bold truncate tracking-tight">{address}</h1>
                      <button
                        onClick={copyAddress}
                        className="shrink-0 text-muted-foreground hover:text-foreground transition-colors duration-150 rounded focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                        aria-label={copied ? "Address copied" : "Copy address"}
                        title={copied ? "Copied" : "Copy address"}
                      >
                        {copied ? <Check className="h-3.5 w-3.5 text-success" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
                      </button>
                    </div>
                    <div className="flex items-center gap-3 mt-0.5">
                      <span className="flex items-center gap-1.5 text-xs text-muted-foreground tabular-nums">
                        <MailOpen className="h-3 w-3" aria-hidden="true" />
                        {inboxEmailCount} {inboxEmailCount === 1 ? "email" : "emails"}
                      </span>
                      {inbox?.is_active && inbox?.expires_at && (
                        <Countdown expiresAt={inbox.expires_at} />
                      )}
                      <Badge variant={inbox?.is_active ? "secondary" : "outline"} className="gap-1 text-[10px] px-1.5 py-0">
                        {inbox?.is_active ? <CheckCircle2 className="h-2.5 w-2.5" aria-hidden="true" /> : <XCircle className="h-2.5 w-2.5" aria-hidden="true" />}
                        {inbox?.is_active ? "Active" : "Expired"}
                      </Badge>
                      <SocketIndicator status={socketStatus} />
                    </div>
                  </div>
                </div>
              ) : (
                <div className="flex items-center gap-2">
                  <Skeleton className="h-8 w-8 rounded-lg" />
                  <div className="space-y-1.5">
                    <Skeleton className="h-5 w-48" />
                    <Skeleton className="h-4 w-32" />
                  </div>
                </div>
              )}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {inboxEmailCount > 0 && (
              <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" onClick={() => markAllRead.mutate()} disabled={markAllRead.isPending}>
                <CheckCheck className="h-3.5 w-3.5" /> Read all
              </Button>
            )}
            {inbox?.is_active && (
              <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" onClick={() => extend.mutate()}>
                <Timer className="h-3.5 w-3.5" /> Renew{inbox.original_ttl ? ` (${formatTtlLabel(inbox.original_ttl)})` : ""}
              </Button>
            )}
            <ConfirmDialog
              trigger={
                <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs text-destructive hover:text-destructive">
                  <Trash2 className="h-3.5 w-3.5" /> Delete
                </Button>
              }
              title="Delete inbox?"
              description={`Permanently delete ${address} and all its emails.`}
              onConfirm={() => deleteInbox.mutate()}
            />
          </div>
        </div>
      </div>

      {/* ── Split pane ── */}
      <div className="flex flex-1 min-h-0">
        {/* ── Email list ── */}
        <div className={`w-full min-w-0 md:w-[340px] lg:w-[400px] shrink-0 border-r border-border/80 shadow-[1px_0_3px_-1px_rgba(30,27,75,0.08)] flex flex-col bg-muted/20 ${selectedEmailId ? "hidden md:flex" : "flex"}`}>
          <EmailList
            emails={emails}
            totalEmails={totalEmails}
            totalPages={emailsData?.total_pages ?? 1}
            filters={filters}
            searchInput={searchInput}
            selectedEmailId={selectedEmailId}
            isLoading={emailsLoading}
            isFetching={emailsFetching}
            isError={emailsError}
            onSearchInput={setSearchInput}
            onFiltersChange={setFilters}
            onClearFilters={clearFilters}
            onPageChange={(p) => setFilters({ page: p })}
            onSelect={setSelectedEmailId}
            onRetry={() => refetchEmails()}
            checked={selection.selected}
            pageState={selection.pageState}
            onToggleChecked={selection.toggle}
            onTogglePage={selection.togglePage}
            bulkBar={selection.count > 0 || bulk.running ? (
              <BulkActionBar
                count={selection.count}
                noun={["email", "emails"]}
                onClear={selection.clear}
                progress={bulk.progress}
                className="m-2 shrink-0 shadow-sm"
              >
                <Button variant="outline" size="sm" className="h-8 gap-1 text-xs" onClick={() => runEmailBulk("mark_read")}>
                  <MailCheck className="h-3.5 w-3.5" aria-hidden="true" /> Mark read
                </Button>
                <Button variant="outline" size="sm" className="h-8 gap-1 text-xs" onClick={() => runEmailBulk("mark_unread")}>
                  <MailMinus className="h-3.5 w-3.5" aria-hidden="true" /> Mark unread
                </Button>
                <Button variant="outline" size="sm" className="h-8 gap-1 text-xs text-destructive hover:text-destructive" onClick={() => setConfirmDelete(true)}>
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" /> Delete
                </Button>
              </BulkActionBar>
            ) : null}
          />
          <BulkConfirmDialog
            open={confirmDelete}
            onOpenChange={setConfirmDelete}
            title={`Delete ${selection.count} ${selection.count === 1 ? "email" : "emails"}?`}
            description={`${selection.count === 1 ? "This email and its attachments are" : `These ${selection.count} emails and their attachments are`} deleted permanently. This cannot be undone.`}
            confirmLabel={`Delete ${selection.count}`}
            onConfirm={() => { setConfirmDelete(false); void runEmailBulk("delete"); }}
          />
          {bulk.reportDialog}
        </div>

        {/* ── Email preview ── */}
        <div className={`flex-1 flex flex-col min-w-0 ${selectedEmailId ? "flex" : "hidden md:flex"}`}>
          {selectedEmail ? (
            <EmailPreview
              email={selectedEmail}
              onBack={() => setSelectedEmailId(null)}
              onToggleRead={() => toggleRead.mutate({ emailId: selectedEmail.id, is_read: !selectedEmail.is_read })}
              onDelete={() => deleteEmail.mutate(selectedEmail.id)}
            />
          ) : (
            <InboxEmptyPreview totalEmails={inboxEmailCount} />
          )}
        </div>
      </div>
    </div>
  );
}
