"use client";

import { NoAccessState } from "@/components/no-access-state";
import { useState, useMemo } from "react";
import Link from "next/link";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { NoOrgState } from "@/components/no-org-state";
import { timeAgo } from "@/lib/time";
import { useOrgStore } from "@/stores/org-store";
import { usePermissions } from "@/hooks/use-permissions";
import { useDebounce } from "@/hooks/use-debounce";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "sonner";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { cn } from "@/lib/utils";
import { clampPage } from "@/lib/pagination";
import { BULK_DOMAIN_LIMIT, chunk } from "@/lib/selection";
import { useBulkSelection } from "@/hooks/use-bulk-selection";
import { BulkActionBar } from "@/components/bulk/bulk-action-bar";
import { SelectCheckbox } from "@/components/bulk/select-checkbox";
import { useBulkRunner } from "@/components/bulk/use-bulk-runner";
import { TeamAssignDialog } from "./_components/team-assign-dialog";
import {
  mergeDeleteResults, mergeVerifyResults, summarizeDelete, summarizeVerify,
  type BulkDeleteResult, type BulkFailItem, type BulkVerifyResult,
} from "@/lib/domain-bulk";
import {
  AlertTriangle, Check, CheckCircle2, ChevronDown, ChevronUp,
  Circle, ExternalLink, Globe, Loader2, Plus, RefreshCw,
  Search, Trash2, UserMinus, UserPlus, X,
} from "lucide-react";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { Domain, PaginatedResponse } from "@/types";

/** Server-side status filters accepted by GET /orgs/{org}/domains. */
type StatusFilter = "all" | "verified" | "partially_verified" | "pending_verification" | "failed";
const STATUS_FILTERS: { value: StatusFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "verified", label: "Verified" },
  { value: "partially_verified", label: "Partial" },
  { value: "pending_verification", label: "Pending" },
  { value: "failed", label: "Failed" },
];

const PER_PAGE = 20;

export default function DomainsPage() {
  const currentOrg = useOrgStore((s) => s.currentOrg);
  const { can, loaded } = usePermissions();
  const qc = useQueryClient();
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const debouncedSearch = useDebounce(search.trim(), 300);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");

  const canView = can("org.domains.view");
  const canManage = can("org.domains.manage");

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["domains", currentOrg?.id, page, debouncedSearch, statusFilter],
    queryFn: () => {
      const params: Record<string, string> = { page: String(page), per_page: String(PER_PAGE) };
      if (debouncedSearch) params.search = debouncedSearch;
      if (statusFilter !== "all") params.status = statusFilter;
      return api.get<PaginatedResponse<Domain>>(`/orgs/${currentOrg!.id}/domains`, params);
    },
    enabled: !!currentOrg && canView,
  });

  const afterChange = (removedCount = 0) => {
    qc.invalidateQueries({ queryKey: ["domains"] });
    qc.invalidateQueries({ queryKey: ["domains-all"] });
    if (removedCount > 0 && data) {
      const remaining = Math.max(0, data.total - removedCount);
      setPage((p) => clampPage(p, Math.max(1, Math.ceil(remaining / PER_PAGE))));
    }
  };

  const verify = useMutation({
    mutationFn: (id: string) => api.post(`/orgs/${currentOrg!.id}/domains/${id}/verify`),
    onSuccess: () => { afterChange(); toast.success("DNS verification triggered"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const remove = useMutation({
    mutationFn: (id: string) => api.del(`/orgs/${currentOrg!.id}/domains/${id}?force=true`),
    onSuccess: (_, id) => {
      pruneSelection([id]);
      afterChange(1);
      toast.success("Domain removed");
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to remove domain")),
  });

  const bulkVerify = useMutation({
    mutationFn: async (ids: string[]) => {
      const parts: BulkVerifyResult[] = [];
      for (const part of chunk(ids, BULK_DOMAIN_LIMIT)) {
        parts.push(await api.post<BulkVerifyResult>(`/orgs/${currentOrg!.id}/domains/bulk-verify`, { domain_ids: part }));
      }
      return mergeVerifyResults(parts);
    },
    onSuccess: (res) => {
      afterChange();
      clearSelection();
      const msg = summarizeVerify(res);
      if (res.failed.length) toast.warning(msg, { description: describeFailures(res.failed, data?.data) });
      else toast.success(msg);
    },
    onError: (err) => { afterChange(); toast.error(err instanceof Error ? err.message : "Bulk verify failed"); },
  });

  const domains = useMemo(() => data?.data ?? [], [data?.data]);
  const totalDomains = data?.total ?? 0;
  const pageIds = useMemo(() => domains.map((d) => d.id), [domains]);
  // Selection is per page and per filter, as before; shift-click selects a range.
  const selection = useBulkSelection(pageIds, `${page}|${debouncedSearch}|${statusFilter}`);
  const { selected, clear: clearSelection, prune: pruneSelection } = selection;
  const selectedIds = [...selected];
  const bulk = useBulkRunner();
  const [teamDialog, setTeamDialog] = useState<"assign" | "unassign" | null>(null);
  const domainNames = useMemo(() => new Map(domains.map((d) => [d.id, d.domain_name])), [domains]);
  const filtering = !!debouncedSearch || statusFilter !== "all";

  if (!currentOrg) return <NoOrgState />;
  if (!loaded) return <DomainListSkeleton />;
  if (!canView) return <NoAccessState what="the organization's domains" />;

  const resetPaging = () => { setPage(1); };

  return (
    <div className="space-y-6">
      {/* Header */}
      <header className="flex items-start justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Globe className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">Domains</h1>
            <p className="text-sm text-muted-foreground tabular-nums">
              {totalDomains > 0 || filtering
                ? `${totalDomains} ${totalDomains === 1 ? "domain" : "domains"}${filtering ? " matching" : ""}`
                : canManage ? "Add a domain to start receiving email." : "No domains have been added to this organization yet."}
            </p>
          </div>
        </div>
        {canManage && <AddDomainDialog orgId={currentOrg.id} />}
      </header>

      {/* Filters */}
      {(totalDomains > 0 || filtering) && (
        <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="relative max-w-sm flex-1">
            <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" aria-hidden="true" />
            <Input
              placeholder="Search domains…"
              value={search}
              onChange={(e) => { setSearch(e.target.value); resetPaging(); }}
              className="pl-9"
              aria-label="Search domains by name"
            />
          </div>
          <div className="flex flex-wrap items-center gap-1" role="tablist" aria-label="Status filter">
            {STATUS_FILTERS.map((s) => (
              <button
                key={s.value}
                type="button"
                role="tab"
                aria-selected={statusFilter === s.value}
                onClick={() => { setStatusFilter(s.value); resetPaging(); }}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors duration-150",
                  statusFilter === s.value ? "bg-primary/10 text-primary" : "text-muted-foreground hover:bg-muted/80"
                )}
              >
                {s.label}
              </button>
            ))}
          </div>
        </div>
      )}

      {/* Bulk actions: a sticky bar while domains are selected */}
      {canManage && (
        <BulkActionBar
          count={selection.count}
          noun={["domain", "domains"]}
          onClear={clearSelection}
          progress={bulk.progress}
          className="sticky top-2 sm:top-4"
        >
          <Button
            variant="outline" size="sm" className="h-8 gap-1.5 text-xs"
            disabled={bulkVerify.isPending}
            onClick={() => bulkVerify.mutate(selectedIds)}
          >
            {bulkVerify.isPending ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <RefreshCw className="h-3 w-3" aria-hidden="true" />}
            Verify DNS
          </Button>
          <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" onClick={() => setTeamDialog("assign")}>
            <UserPlus className="h-3 w-3" aria-hidden="true" /> Assign to team
          </Button>
          <Button variant="outline" size="sm" className="h-8 gap-1.5 text-xs" onClick={() => setTeamDialog("unassign")}>
            <UserMinus className="h-3 w-3" aria-hidden="true" /> Unassign
          </Button>
          <BulkDeleteDialog
            orgId={currentOrg.id}
            ids={selectedIds}
            domains={domains}
            onDone={(deletedIds, deletedCount) => {
              pruneSelection(deletedIds);
              afterChange(deletedCount);
            }}
          />
        </BulkActionBar>
      )}
      <TeamAssignDialog
        mode={teamDialog}
        onClose={() => setTeamDialog(null)}
        orgId={currentOrg.id}
        ids={selectedIds}
        labelFor={(id) => domainNames.get(id)}
        run={bulk.run}
        onDone={() => {
          afterChange();
          qc.invalidateQueries({ queryKey: ["teams"] });
          qc.invalidateQueries({ queryKey: ["my-domains"] });
          clearSelection();
        }}
      />
      {bulk.reportDialog}

      {/* Domain list */}
      {isError ? <ErrorState message="Failed to load domains" onRetry={() => refetch()} /> :
      isLoading ? <DomainListSkeleton /> : (
      <>
        {domains.length === 0 ? (
          <EmptyState
            icon={Globe}
            title={filtering ? "No matching domains" : "No domains yet"}
            description={filtering ? "Try a different search or status filter." : canManage ? "Add a domain to start receiving email." : "Ask an organization admin to add a domain."}
          >
            {!filtering && canManage && (
              <div className="mt-5">
                <AddDomainDialog orgId={currentOrg.id} />
              </div>
            )}
          </EmptyState>
        ) : (
          <>
            {/* Desktop: table view */}
            <div className="hidden sm:block rounded-xl border overflow-hidden">
              <Table>
                <TableHeader>
                  <TableRow className="hover:bg-transparent">
                    {canManage && (
                      <TableHead className="w-8">
                        <SelectCheckbox
                          className="align-middle"
                          label="Select all domains on this page"
                          checked={selection.pageState === "all"}
                          indeterminate={selection.pageState === "some"}
                          onToggle={selection.togglePage}
                        />
                      </TableHead>
                    )}
                    <TableHead className="text-xs font-medium">Domain</TableHead>
                    <TableHead className="text-xs font-medium">Status</TableHead>
                    <TableHead className="text-xs font-medium">DNS</TableHead>
                    <TableHead className="text-xs font-medium text-right">Inboxes</TableHead>
                    <TableHead className="text-xs font-medium">Added</TableHead>
                    <TableHead className="text-xs font-medium w-[100px]"><span className="sr-only">Actions</span></TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {domains.map((d) => (
                    <DomainTableRow
                      key={d.id}
                      domain={d}
                      canManage={canManage}
                      selected={selected.has(d.id)}
                      onToggleSelect={(shift) => selection.toggle(d.id, shift)}
                      onVerify={() => verify.mutate(d.id)}
                      onDelete={() => remove.mutate(d.id)}
                      verifying={verify.isPending && verify.variables === d.id}
                    />
                  ))}
                </TableBody>
              </Table>
            </div>

            {/* Mobile: stacked rows */}
            <div className="sm:hidden rounded-xl border divide-y">
              {domains.map((d) => (
                <DomainMobileRow
                  key={d.id}
                  domain={d}
                  canManage={canManage}
                  selected={selected.has(d.id)}
                  onToggleSelect={(shift) => selection.toggle(d.id, shift)}
                  onVerify={() => verify.mutate(d.id)}
                  onDelete={() => remove.mutate(d.id)}
                  verifying={verify.isPending && verify.variables === d.id}
                />
              ))}
            </div>

            <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
          </>
        )}
      </>
      )}
    </div>
  );
}

function describeFailures(items: readonly BulkFailItem[], domains: readonly Domain[] | undefined): string {
  const names = new Map((domains ?? []).map((d) => [d.id, d.domain_name]));
  return items.slice(0, 5).map((f) => `${names.get(f.domain_id) ?? f.domain_id}: ${f.reason}`).join("; ")
    + (items.length > 5 ? ` (+${items.length - 5} more)` : "");
}

/* ── Bulk delete dialog ── */

function BulkDeleteDialog({ orgId, ids, domains, onDone }: {
  orgId: string;
  ids: string[];
  domains: readonly Domain[];
  onDone: (deletedIds: string[], deletedCount: number) => void;
}) {
  const [open, setOpen] = useState(false);
  const [force, setForce] = useState(false);
  const [confirmText, setConfirmText] = useState("");
  const [result, setResult] = useState<ReturnType<typeof mergeDeleteResults> | null>(null);
  const names = useMemo(() => new Map(domains.map((d) => [d.id, d.domain_name])), [domains]);
  const phrase = `delete ${ids.length}`;

  const del = useMutation({
    mutationFn: async () => {
      const parts: BulkDeleteResult[] = [];
      for (const part of chunk(ids, BULK_DOMAIN_LIMIT)) {
        parts.push(await api.post<BulkDeleteResult>(`/orgs/${orgId}/domains/bulk-delete`, { domain_ids: part, force }));
      }
      return mergeDeleteResults(parts);
    },
    onSuccess: (res) => {
      const notDeleted = new Set([...res.skipped, ...res.failed].map((f) => f.domain_id));
      onDone(ids.filter((id) => !notDeleted.has(id)), res.deleted_count);
      const msg = summarizeDelete(res);
      if (notDeleted.size) { toast.warning(msg); setResult(res); }
      else { toast.success(msg); close(); }
    },
    onError: (err) => { onDone([], 0); toast.error(errorMessage(err, "Bulk delete failed")); },
  });

  function close() {
    setOpen(false);
    setForce(false);
    setConfirmText("");
    setResult(null);
  }

  return (
    <Dialog open={open} onOpenChange={(v) => (v ? setOpen(true) : close())}>
      <DialogTrigger asChild>
        <Button variant="destructive" size="sm" className="h-8 gap-1.5 text-xs">
          <Trash2 className="h-3 w-3" /> Delete
        </Button>
      </DialogTrigger>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <AlertTriangle className="h-5 w-5 text-destructive" />
            Delete {ids.length} {ids.length === 1 ? "domain" : "domains"}
          </DialogTitle>
          <DialogDescription>
            Deleting a domain permanently removes its inboxes, emails and attachments.
          </DialogDescription>
        </DialogHeader>

        {result ? (
          <div className="space-y-3 text-sm">
            <p className="font-medium">{summarizeDelete(result)}</p>
            <ul className="max-h-48 overflow-y-auto rounded-lg border divide-y">
              {[...result.skipped.map((f) => ({ ...f, kind: "Skipped" })), ...result.failed.map((f) => ({ ...f, kind: "Failed" }))].map((f) => (
                <li key={f.domain_id} className="px-3 py-2 flex items-start justify-between gap-3">
                  <span className="font-mono text-xs">{names.get(f.domain_id) ?? f.domain_id}</span>
                  <span className="text-xs text-muted-foreground text-right">{f.kind}: {f.reason}</span>
                </li>
              ))}
            </ul>
            {!force && result.skipped.length > 0 && (
              <p className="text-xs text-muted-foreground">Domains with active inboxes are skipped unless you also delete their inboxes.</p>
            )}
            <DialogFooter><Button onClick={close}>Done</Button></DialogFooter>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="flex items-start justify-between gap-4 rounded-lg border p-3">
              <div className="text-sm">
                <Label htmlFor="bulk-delete-force" className="font-medium">Also delete active inboxes</Label>
                <p className="text-xs text-muted-foreground">Without this, domains that still have active inboxes are skipped.</p>
              </div>
              <Switch id="bulk-delete-force" checked={force} onCheckedChange={setForce} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="bulk-delete-confirm" className="text-sm">Type <span className="font-mono font-semibold">{phrase}</span> to confirm</Label>
              <Input id="bulk-delete-confirm" value={confirmText} onChange={(e) => setConfirmText(e.target.value)} placeholder={phrase} />
            </div>
            <Button
              variant="destructive"
              className="w-full gap-1.5"
              disabled={confirmText.trim() !== phrase || del.isPending}
              onClick={() => del.mutate()}
            >
              {del.isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Trash2 className="h-4 w-4" />}
              Delete {ids.length} {ids.length === 1 ? "domain" : "domains"}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

/* ── Desktop table row ── */

interface RowProps {
  domain: Domain;
  canManage: boolean;
  selected: boolean;
  onToggleSelect: (shift: boolean) => void;
  onVerify: () => void;
  onDelete: () => void;
  verifying: boolean;
}

function DomainTableRow({ domain: d, canManage, selected, onToggleSelect, onVerify, onDelete, verifying }: RowProps) {
  const fullyVerified = d.mx_verified && d.txt_verified;

  return (
    <TableRow className="group" data-state={selected ? "selected" : undefined}>
      {canManage && (
        <TableCell className="w-8">
          <SelectCheckbox className="align-middle" label={`Select ${d.domain_name}`} checked={selected} onToggle={onToggleSelect} />
        </TableCell>
      )}
      {/* Domain name */}
      <TableCell>
        <Link href={`/domains/${d.id}`} className="inline-flex items-center gap-2 group/link">
          <span className={cn(
            "h-7 w-7 rounded-md flex items-center justify-center shrink-0",
            fullyVerified ? "bg-primary/10" : "bg-muted",
          )}>
            <Globe className={cn("h-3.5 w-3.5", fullyVerified ? "text-primary" : "text-muted-foreground")} />
          </span>
          <span className="font-mono text-sm font-medium group-hover/link:text-primary transition-colors duration-150">
            {d.domain_name}
          </span>
        </Link>
      </TableCell>

      {/* Status */}
      <TableCell>
        <StatusBadge verified={fullyVerified} />
      </TableCell>

      {/* DNS chips */}
      <TableCell>
        <div className="flex items-center gap-1.5">
          <DnsChip verified={d.mx_verified} label="MX" />
          <DnsChip verified={d.txt_verified} label="TXT" />
        </div>
      </TableCell>

      {/* Inboxes */}
      <TableCell className="text-right">
        <span className="text-sm tabular-nums">{d.active_inboxes ?? 0}</span>
        <span className="text-xs text-muted-foreground ml-1">/ {d.inboxes_created_count ?? 0}</span>
      </TableCell>

      {/* Added */}
      <TableCell>
        <span className="text-xs text-muted-foreground">{timeAgo(d.created_at)}</span>
      </TableCell>

      {/* Actions */}
      <TableCell>
        <div className="flex items-center justify-end gap-1 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity duration-150">
          {canManage && !fullyVerified && (
            <Button variant="ghost" size="sm" className="h-7 w-7 p-0" onClick={onVerify} disabled={verifying} aria-label="Verify DNS">
              <RefreshCw className={cn("h-3.5 w-3.5", verifying && "animate-spin")} />
            </Button>
          )}
          <Link href={`/domains/${d.id}`}>
            <Button variant="ghost" size="sm" className="h-7 w-7 p-0" aria-label={canManage ? "Manage domain" : "View domain"}>
              <ExternalLink className="h-3.5 w-3.5" />
            </Button>
          </Link>
          {canManage && <DeleteDomainDialog domain={d} onConfirm={onDelete} />}
        </div>
      </TableCell>
    </TableRow>
  );
}

/* ── Mobile stacked row ── */

function DomainMobileRow({ domain: d, canManage, selected, onToggleSelect, onVerify, onDelete, verifying }: RowProps) {
  const fullyVerified = d.mx_verified && d.txt_verified;

  return (
    <div className="px-4 py-3 space-y-2">
      {/* Top: name + status */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          {canManage && (
            <SelectCheckbox label={`Select ${d.domain_name}`} checked={selected} onToggle={onToggleSelect} />
          )}
          <Link href={`/domains/${d.id}`} className="flex items-center gap-2 min-w-0 group/link">
            <span className={cn(
              "h-7 w-7 rounded-md flex items-center justify-center shrink-0",
              fullyVerified ? "bg-primary/10" : "bg-muted",
            )}>
              <Globe className={cn("h-3.5 w-3.5", fullyVerified ? "text-primary" : "text-muted-foreground")} />
            </span>
            <span className="font-mono text-sm font-medium truncate group-hover/link:text-primary transition-colors duration-150">
              {d.domain_name}
            </span>
          </Link>
        </div>
        <StatusBadge verified={fullyVerified} className="shrink-0" />
      </div>

      {/* Middle: meta row */}
      <div className="flex items-center gap-3 text-xs text-muted-foreground">
        <div className="flex items-center gap-1.5">
          <DnsChip verified={d.mx_verified} label="MX" />
          <DnsChip verified={d.txt_verified} label="TXT" />
        </div>
        <span className="tabular-nums">{d.active_inboxes ?? 0} active</span>
        <span className="ml-auto">{timeAgo(d.created_at)}</span>
      </div>

      {/* Bottom: actions */}
      <div className="flex items-center gap-1.5 pt-1">
        {canManage && !fullyVerified && (
          <Button variant="outline" size="sm" className="h-7 gap-1 text-xs flex-1" onClick={onVerify} disabled={verifying}>
            <RefreshCw className={cn("h-3 w-3", verifying && "animate-spin")} />
            {verifying ? "Verifying" : "Verify DNS"}
          </Button>
        )}
        <Link href={`/domains/${d.id}`} className="flex-1">
          <Button variant="outline" size="sm" className="w-full h-7 gap-1 text-xs">
            <ExternalLink className="h-3 w-3" /> {canManage ? "Manage" : "View"}
          </Button>
        </Link>
        {canManage && <DeleteDomainDialog domain={d} onConfirm={onDelete} />}
      </div>
    </div>
  );
}

function StatusBadge({ verified, className }: { verified: boolean; className?: string }) {
  return verified ? (
    <Badge variant="success" className={cn("gap-1 text-[10px]", className)}>
      <CheckCircle2 className="h-2.5 w-2.5" /> Verified
    </Badge>
  ) : (
    <Badge variant="warning" className={cn("gap-1 text-[10px]", className)}>
      <Circle className="h-2.5 w-2.5" /> Pending
    </Badge>
  );
}

/* ── DNS chip (compact) ── */

function DnsChip({ verified, label }: { verified: boolean; label: string }) {
  return (
    <span className={cn(
      "inline-flex items-center gap-0.5 rounded-full px-1.5 py-0.5 text-[10px] font-medium",
      verified ? "bg-success/10 text-success" : "bg-muted text-muted-foreground",
    )}>
      {verified ? <CheckCircle2 className="h-2.5 w-2.5" /> : <Circle className="h-2.5 w-2.5" />}
      {label}
    </span>
  );
}

/* ── Skeleton ── */

function DomainListSkeleton() {
  return (
    <div className="rounded-xl border overflow-hidden">
      <div className="divide-y">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="flex items-center gap-4 px-4 py-3">
            <Skeleton className="h-7 w-7 rounded-md shrink-0" />
            <Skeleton className="h-4 w-40" />
            <Skeleton className="h-5 w-16 rounded-full ml-4" />
            <div className="flex gap-1.5 ml-4">
              <Skeleton className="h-5 w-10 rounded-full" />
              <Skeleton className="h-5 w-10 rounded-full" />
            </div>
            <Skeleton className="h-4 w-12 ml-auto" />
            <Skeleton className="h-4 w-16" />
          </div>
        ))}
      </div>
    </div>
  );
}

/* ── Delete domain dialog with impact preview ── */

interface DomainImpact {
  active_inboxes: number;
  total_emails: number;
  inboxes: {
    id: string;
    address: string;
    full_address: string;
    created_by_email: string;
    email_count: number;
    expires_at: string;
  }[];
}

function DeleteDomainDialog({ domain: d, onConfirm }: { domain: Domain; onConfirm: () => void }) {
  const { currentOrg } = useOrgStore();
  const [open, setOpen] = useState(false);
  const [confirmText, setConfirmText] = useState("");
  const [expanded, setExpanded] = useState(false);

  const { data: impact, isLoading } = useQuery({
    queryKey: ["domain-impact", d.id],
    queryFn: () => api.get<DomainImpact>(`/orgs/${currentOrg!.id}/domains/${d.id}/impact`),
    enabled: open && !!currentOrg,
  });

  const handleDelete = () => {
    onConfirm();
    setOpen(false);
    setConfirmText("");
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setConfirmText(""); setExpanded(false); } }}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="sm" className="h-7 w-7 p-0 text-destructive hover:text-destructive" aria-label={`Delete ${d.domain_name}`}>
          <Trash2 className="h-3.5 w-3.5" />
        </Button>
      </DialogTrigger>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <AlertTriangle className="h-5 w-5 text-destructive" />
            Delete {d.domain_name}
          </DialogTitle>
          <DialogDescription>
            This will permanently delete the domain, all inboxes, emails, and attachments.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          {isLoading ? (
            <div className="flex items-center justify-center py-6">
              <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
            </div>
          ) : impact && impact.active_inboxes > 0 ? (
            <>
              <div className="rounded-lg border border-warning/20 bg-warning/5 p-3 text-sm text-warning flex items-start gap-2">
                <AlertTriangle className="h-4 w-4 mt-0.5 shrink-0" />
                <span>This domain has <strong>{impact.active_inboxes}</strong> active inbox{impact.active_inboxes !== 1 ? "es" : ""} receiving email ({impact.total_emails} total email{impact.total_emails !== 1 ? "s" : ""})</span>
              </div>
              <div>
                <button
                  onClick={() => setExpanded(!expanded)}
                  className="flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground transition-colors duration-150"
                >
                  {expanded ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
                  {expanded ? "Hide" : "Show"} affected inboxes
                </button>
                {expanded && (
                  <div className="mt-2 rounded-lg border max-h-48 overflow-y-auto">
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead className="text-xs">Address</TableHead>
                          <TableHead className="text-xs">Created By</TableHead>
                          <TableHead className="text-xs text-right">Emails</TableHead>
                          <TableHead className="text-xs text-right">Expires</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {impact.inboxes.map((inbox) => (
                          <TableRow key={inbox.id}>
                            <TableCell className="text-xs font-mono">{inbox.address}</TableCell>
                            <TableCell className="text-xs">{inbox.created_by_email}</TableCell>
                            <TableCell className="text-xs text-right">{inbox.email_count}</TableCell>
                            <TableCell className="text-xs text-right">{new Date(inbox.expires_at).toLocaleDateString()}</TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  </div>
                )}
              </div>
            </>
          ) : impact ? (
            <div className="rounded-lg border border-success/20 bg-success/5 p-3 text-sm text-success flex items-center gap-2">
              <CheckCircle2 className="h-4 w-4 shrink-0" />
              No active inboxes on this domain
            </div>
          ) : null}

          <div className="space-y-2">
            <Label className="text-sm">Type <span className="font-mono font-semibold">{d.domain_name}</span> to confirm deletion</Label>
            <Input
              value={confirmText}
              onChange={(e) => setConfirmText(e.target.value)}
              placeholder={d.domain_name}
            />
          </div>

          <Button
            variant="destructive"
            className="w-full gap-1.5"
            disabled={confirmText !== d.domain_name}
            onClick={handleDelete}
          >
            <Trash2 className="h-4 w-4" />
            Delete Domain
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

/* ── Add domain dialog ── */

function sanitizeDomain(input: string): string {
  let d = input.trim().toLowerCase();
  d = d.replace(/^https?:\/\//, "").replace(/^www\./, "").replace(/\/.*$/, "");
  return d;
}

function validateDomain(input: string): string | null {
  if (!input) return null;
  if (input.length > 253) return "Domain too long (max 253 characters)";
  if (!input.includes(".")) return "Domain must contain at least one dot";
  const labels = input.split(".");
  const tld = labels[labels.length - 1];
  if (!/^[a-z]{2,}$/.test(tld)) return "Invalid TLD: must be at least 2 letters";
  for (const label of labels) {
    if (label.length === 0 || label.length > 63) return "Each label must be 1-63 characters";
    if (!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(label)) return "Labels must be alphanumeric (hyphens allowed, not at start/end)";
  }
  return null;
}

function AddDomainDialog({ orgId }: { orgId: string }) {
  const [rawInput, setRawInput] = useState("");
  const [open, setOpen] = useState(false);
  const [adding, setAdding] = useState(false);
  const qc = useQueryClient();

  const domain = sanitizeDomain(rawInput);
  const error = domain ? validateDomain(domain) : null;
  const isValid = !!domain && !error;

  const handleAdd = async () => {
    if (!isValid) return;
    setAdding(true);
    try {
      await api.post(`/orgs/${orgId}/domains`, { domain_name: domain });
      qc.invalidateQueries({ queryKey: ["domains"] });
      toast.success("Domain added. Configure DNS records to verify.");
      setOpen(false);
      setRawInput("");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed");
    } finally {
      setAdding(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) setRawInput(""); }}>
      <DialogTrigger asChild>
        <Button className="gap-2"><Plus className="h-4 w-4" /> Add Domain</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Add a domain</DialogTitle>
          <DialogDescription>Enter the domain you want to receive emails on. You&apos;ll need to add DNS records to verify ownership.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label>Domain name</Label>
            <div className="relative">
              <Input
                value={rawInput}
                onChange={(e) => setRawInput(e.target.value)}
                placeholder="example.com"
                onKeyDown={(e) => e.key === "Enter" && handleAdd()}
                className={cn(
                  domain && (isValid ? "pr-9 border-success/40 focus-visible:ring-success/40" : "pr-9 border-destructive focus-visible:ring-destructive"),
                )}
              />
              {domain && (
                <span className="absolute right-2.5 top-1/2 -translate-y-1/2">
                  {isValid
                    ? <Check className="h-4 w-4 text-success" />
                    : <X className="h-4 w-4 text-destructive" />}
                </span>
              )}
            </div>
            {rawInput && domain !== rawInput.trim().toLowerCase() && (
              <p className="text-xs text-muted-foreground">Will be added as: <span className="font-mono">{domain}</span></p>
            )}
            {error && <p className="text-xs text-destructive">{error}</p>}
            <p className="text-xs text-muted-foreground">Don&apos;t include http:// or www. Just the bare domain (e.g. example.com)</p>
          </div>

          <Button onClick={handleAdd} className="w-full" disabled={!isValid || adding}>
            {adding ? "Adding…" : "Add Domain"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
