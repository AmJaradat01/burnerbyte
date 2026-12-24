"use client";

import { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { ArrowRightLeft, ChevronLeft, ChevronRight, FilePlusCorner, FolderOpen } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { SectionHeading } from "@/components/settings/system/section-heading";
import { sectionHref } from "@/components/settings/settings-sections";
import { consumeReauthResult } from "@/lib/reauth";
import {
  EMPTY_FILTER, EMPTY_SELECTION, KIND_LABELS, MAX_SELECTED_IDS, filterKey, formatBytes, isFiltered, plural, selectionTotals,
  togglePage, toggleRow, type FileFilter, type FileSelection, type FileSort,
} from "@/lib/stored-files";
import {
  useFileFilterChoices, useStorageMoves, useStorageOwner, useStorageProviders, useStoredFileTotals, useStoredFiles,
} from "@/hooks/use-stored-files";
import { FileFilters } from "./file-filters";
import { FilesTable } from "./files-table";
import { MoveDialog } from "./move-dialog";
import { MoveHistory } from "./move-history";
import { MovePanel } from "./move-panel";
import { NewFilesDialog } from "./new-files-dialog";
import { OwnerOnlyNote } from "@/components/settings/storage/owner-only-note";

/**
 * Stored files: every file the platform stores, where it is stored, and
 * moving files between storage providers. Every system admin can browse;
 * only the platform owner starts or controls a move.
 */
export function StoredFilesSection() {
  const owner = useStorageOwner();
  const providersQ = useStorageProviders();
  const moves = useStorageMoves();
  const choices = useFileFilterChoices();
  const [filter, setFilter] = useState<FileFilter>(EMPTY_FILTER);
  const [sort, setSort] = useState<FileSort>("created_desc");
  const [selection, setSelection] = useState<FileSelection>(EMPTY_SELECTION);
  const [moveOpen, setMoveOpen] = useState(false);
  const [newFilesOpen, setNewFilesOpen] = useState(false);
  const [detailsId, setDetailsId] = useState<string | null>(null);
  const [reauthenticated, setReauthenticated] = useState(false);

  const files = useStoredFiles(filter, sort);
  const totals = useStoredFileTotals(filter);

  // A new filter is a new list: what was selected no longer applies.
  const key = filterKey(filter);
  const [selKey, setSelKey] = useState(key);
  if (selKey !== key) {
    setSelKey(key);
    setSelection(EMPTY_SELECTION);
  }

  // Back from the identity provider: /settings?section=files&reauth=ok.
  useEffect(() => {
    const result = consumeReauthResult();
    if (!result) return;
    if (result.ok) {
      setReauthenticated(true); // eslint-disable-line react-hooks/set-state-in-effect -- one-time read of the return URL
      toast.success("Identity confirmed", { description: "Repeat the move or the action you started; it goes through without signing in again for a few minutes." });
    } else {
      toast.error(result.error);
    }
  }, []);

  const providers = useMemo(() => providersQ.data ?? [], [providersQ.data]);
  const providerMap = useMemo(() => new Map(providers.map((p) => [p.id, p])), [providers]);
  const isOwner = owner.data?.you_are_owner ?? false;
  const active = moves.data?.active ?? null;
  const rows = files.data?.entries ?? [];
  const selTotals = selectionTotals(selection, totals.data);
  const selCount = selTotals?.count ?? 0;
  const matchingCount = totals.data?.count ?? 0;
  const pageAllSelected = selection.kind === "ids" && rows.length > 0 && rows.every((r) => selection.sizes.has(r.id));

  if (providersQ.isError || owner.isError) {
    return <ErrorState message="Couldn't load storage providers" onRetry={() => { void providersQ.refetch(); void owner.refetch(); }} />;
  }

  return (
    <div className="space-y-4">
      <Card>
        <SectionHeading icon={FolderOpen} title="Stored files" description="Every stored file and the provider it is on. Move files between providers without interrupting downloads." />
        <CardContent className="space-y-4">
          {providersQ.isLoading ? (
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">{Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-16" />)}</div>
          ) : (
            <ul className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-label="Storage providers">
              {providers.map((p) => {
                const usage = totals.data && !isFiltered(filter) ? totals.data.by_provider.find((b) => b.provider_id === p.id) : undefined;
                const count = usage?.count ?? p.usage?.objects ?? 0;
                const bytes = usage?.bytes ?? p.usage?.bytes ?? 0;
                return (
                  <li key={p.id} className="rounded-lg border p-3">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate text-sm font-medium">{p.name}</span>
                      {p.active && <span className="rounded-full bg-info/15 px-2 py-0.5 text-xs font-medium text-info">Active</span>}
                    </div>
                    <p className="text-xs text-muted-foreground">{KIND_LABELS[p.kind] ?? p.kind}</p>
                    <p className="mt-1 text-sm tabular-nums">{plural(count, "file")} · {formatBytes(bytes)}</p>
                  </li>
                );
              })}
            </ul>
          )}
          <div className="flex flex-col gap-3 border-t pt-4 sm:flex-row sm:items-center sm:justify-between">
            {isOwner ? (
              <p className="text-sm text-muted-foreground">
                Add, test, activate or remove providers in{" "}
                <Link href={sectionHref("storage")} scroll={false} className="font-medium text-primary underline-offset-4 hover:underline">Storage</Link>.
              </p>
            ) : owner.data ? (
              <div className="flex-1 space-y-2">
                <OwnerOnlyNote owner={owner.data.owner} can="move stored files or change where new files go" />
                <p className="text-sm text-muted-foreground">
                  You can browse every stored file. The providers are listed in{" "}
                  <Link href={sectionHref("storage")} scroll={false} className="font-medium text-primary underline-offset-4 hover:underline">Storage</Link>.
                </p>
              </div>
            ) : null}
            {isOwner && (
              <Button variant="outline" size="sm" className="gap-1.5 self-start sm:self-auto" onClick={() => setNewFilesOpen(true)}>
                <FilePlusCorner className="h-3.5 w-3.5" aria-hidden="true" /> New files only…
              </Button>
            )}
          </div>
        </CardContent>
      </Card>

      {active && <MovePanel id={active.id} canControl={isOwner} reauthenticated={reauthenticated} />}
      {detailsId && detailsId !== active?.id && (
        <MovePanel id={detailsId} canControl={isOwner} reauthenticated={reauthenticated} onClose={() => setDetailsId(null)} />
      )}

      <Card>
        <CardContent className="space-y-4">
          <FileFilters filter={filter} onChange={setFilter} sort={sort} onSort={setSort} orgs={choices.data?.orgs ?? []} providers={providers} />

          <div className="flex flex-col gap-2 rounded-lg border bg-muted/30 px-3 py-2 text-sm sm:flex-row sm:items-center sm:justify-between" aria-live="polite">
            <span className="tabular-nums">
              {totals.isLoading ? "Counting…" : totals.data ? `${plural(totals.data.count, isFiltered(filter) ? "matching file" : "stored file")} · ${formatBytes(totals.data.bytes)}` : "—"}
            </span>
            {isOwner && selCount > 0 && (
              <span className="tabular-nums font-medium">{plural(selCount, "file")} selected · {formatBytes(selTotals?.bytes ?? 0)}</span>
            )}
          </div>

          {isOwner && (selCount > 0 || pageAllSelected) && (
            <div role="toolbar" aria-label="Selected files" className="flex flex-wrap items-center gap-2 rounded-lg border p-2">
              {selection.kind === "ids" && pageAllSelected && matchingCount > selection.sizes.size && (
                <Button variant="link" size="sm" className="h-8 px-1" onClick={() => setSelection({ kind: "all", filter })}>
                  Select all {plural(matchingCount, "matching file")}
                </Button>
              )}
              {selection.kind === "all" && <span className="px-1 text-sm">All {plural(matchingCount, "matching file")} selected.</span>}
              <div className="ml-auto flex items-center gap-2">
                <Button variant="ghost" size="sm" onClick={() => setSelection(EMPTY_SELECTION)}>Clear</Button>
                <Button size="sm" className="gap-1.5" disabled={!!active || selCount === 0 || (selection.kind === "ids" && selection.sizes.size > MAX_SELECTED_IDS)}
                  title={active ? "Another move is running" : undefined} onClick={() => setMoveOpen(true)}>
                  <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> Move…
                </Button>
              </div>
              {active && <p className="w-full px-1 text-xs text-muted-foreground">A move is running. Start another once it finishes or is cancelled.</p>}
            </div>
          )}

          {files.isError && !files.data ? (
            <ErrorState message="Couldn't load stored files" onRetry={() => files.refetch()} />
          ) : files.isLoading ? (
            <div className="space-y-2" aria-busy="true" aria-label="Loading stored files">{Array.from({ length: 6 }).map((_, i) => <Skeleton key={i} className="h-12" />)}</div>
          ) : rows.length === 0 ? (
            isFiltered(filter) ? (
              <EmptyState variant="compact" icon={FolderOpen} title="No files match" description="Try a different organization, type or age." action={{ label: "Clear filters", onClick: () => setFilter(EMPTY_FILTER) }} />
            ) : (
              <EmptyState variant="compact" icon={FolderOpen} title="No stored files yet" description="Attachments of received emails appear here once they are stored." />
            )
          ) : (
            <>
              <FilesTable rows={rows} providers={providerMap} selection={selection} selectable={isOwner}
                onToggleRow={(f) => setSelection((s) => toggleRow(s, f))} onTogglePage={() => setSelection((s) => togglePage(s, rows))}
                busy={files.isFetching && files.isPlaceholderData} />
              <nav aria-label="Stored files pages" className="flex items-center justify-between gap-2 border-t pt-3">
                <span className="text-sm text-muted-foreground tabular-nums">Page {files.pageIndex}</span>
                <div className="flex gap-2">
                  <Button variant="outline" size="sm" onClick={files.prev} disabled={!files.hasPrev} className="gap-1">
                    <ChevronLeft className="h-4 w-4" aria-hidden="true" /> Previous
                  </Button>
                  <Button variant="outline" size="sm" onClick={files.next} disabled={!files.hasNext} className="gap-1">
                    Next <ChevronRight className="h-4 w-4" aria-hidden="true" />
                  </Button>
                </div>
              </nav>
            </>
          )}
        </CardContent>
      </Card>

      {moves.isError ? (
        <ErrorState message="Couldn't load the move history" onRetry={() => moves.refetch()} />
      ) : moves.isLoading ? (
        <Skeleton className="h-32 w-full" />
      ) : (
        <MoveHistory moves={moves.data?.migrations ?? []} selectedId={detailsId ?? active?.id ?? null} onSelect={setDetailsId} />
      )}

      {isOwner && (
        <>
          <MoveDialog open={moveOpen} onOpenChange={setMoveOpen} selection={selection} matching={totals.data} providers={providers}
            defaultConcurrency={moves.data?.default_concurrency ?? 4} reauthenticated={reauthenticated}
            onStarted={() => setSelection(EMPTY_SELECTION)} />
          <NewFilesDialog open={newFilesOpen} onOpenChange={setNewFilesOpen} providers={providers} reauthenticated={reauthenticated} />
        </>
      )}
    </div>
  );
}
