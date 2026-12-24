"use client";

import { ArrowRightLeft, FileText } from "lucide-react";
import { SelectCheckbox } from "@/components/bulk/select-checkbox";
import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useDateFormat } from "@/hooks/use-date-format";
import {
  TYPE_LABELS, formatBytes, isSelected, pageState,
  type FileSelection, type StorageProviderSummary, type StoredFile,
} from "@/lib/stored-files";
import { cn } from "@/lib/utils";

interface FilesTableProps {
  rows: StoredFile[];
  providers: Map<string, StorageProviderSummary>;
  selection: FileSelection;
  /** Read-only viewers (admins who are not the platform owner) select nothing. */
  selectable: boolean;
  onToggleRow: (f: StoredFile) => void;
  onTogglePage: () => void;
  busy?: boolean;
}

/** A provider's name as a badge; the active provider is marked. */
export function ProviderBadge({ provider, id }: { provider: StorageProviderSummary | undefined; id: string }) {
  if (!provider) return <Badge variant="outline" className="font-mono">{id.slice(0, 8)}</Badge>;
  return (
    <Badge variant={provider.active ? "info" : "outline"} title={provider.active ? "Active provider: new files are stored here" : undefined}>
      {provider.name}
    </Badge>
  );
}

/**
 * The stored files on one page: a table on wide screens and a list of cards
 * on phones, with the same selection checkboxes.
 */
export function FilesTable({ rows, providers, selection, selectable, onToggleRow, onTogglePage, busy }: FilesTableProps) {
  const { formatDateTime } = useDateFormat();
  const state = pageState(selection, rows);
  const moving = (f: StoredFile) => f.move && (
    <Badge variant="warning" className="gap-1">
      <ArrowRightLeft aria-hidden="true" />
      {f.move.state === "copying" ? "Moving" : "Queued"}
      {f.move.target_provider_id && providers.get(f.move.target_provider_id) ? ` to ${providers.get(f.move.target_provider_id)!.name}` : ""}
    </Badge>
  );

  return (
    <div aria-busy={busy || undefined} className={cn("@container transition-opacity", busy && "opacity-60")}>
      {/* The table needs about 52rem; narrower cards get the list. */}
      <div className="hidden @min-[52rem]:block">
        <Table>
          <TableHeader>
            <TableRow>
              {selectable && (
                <TableHead className="w-10">
                  <SelectCheckbox checked={state === "all"} indeterminate={state === "some"} onToggle={onTogglePage}
                    label={state === "all" ? "Clear this page" : "Select this page"} disabled={selection.kind === "all"} />
                </TableHead>
              )}
              <TableHead>File</TableHead>
              <TableHead>Organization and inbox</TableHead>
              <TableHead>Received</TableHead>
              <TableHead className="text-right">Size</TableHead>
              <TableHead>Stored on</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((f) => {
              const on = isSelected(selection, f.id);
              return (
                <TableRow key={f.id} data-state={on ? "selected" : undefined}>
                  {selectable && (
                    <TableCell>
                      <SelectCheckbox checked={on} onToggle={() => onToggleRow(f)} label={`Select ${f.filename}`} disabled={selection.kind === "all"} />
                    </TableCell>
                  )}
                  <TableCell className="max-w-[18rem]">
                    <div className="truncate font-medium" title={f.filename}>{f.filename}</div>
                    <div className="truncate text-xs text-muted-foreground" title={f.email_subject}>
                      {TYPE_LABELS[f.type_group] ?? f.type_group} · {f.email_subject || "(no subject)"}
                    </div>
                  </TableCell>
                  <TableCell className="max-w-[16rem]">
                    <div className="truncate">{f.org_name}</div>
                    <div className="truncate text-xs text-muted-foreground">{f.inbox_address}</div>
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-sm tabular-nums">{formatDateTime(f.created_at)}</TableCell>
                  <TableCell className="whitespace-nowrap text-right tabular-nums">{formatBytes(f.size_bytes)}</TableCell>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-1">
                      <ProviderBadge provider={providers.get(f.provider_id)} id={f.provider_id} />
                      {moving(f)}
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      </div>

      <ul className="divide-y @min-[52rem]:hidden" aria-label="Stored files">
        {selectable && rows.length > 0 && (
          <li className="flex items-center gap-3 py-2">
            <SelectCheckbox checked={state === "all"} indeterminate={state === "some"} onToggle={onTogglePage}
              label={state === "all" ? "Clear this page" : "Select this page"} disabled={selection.kind === "all"} />
            <span className="text-xs text-muted-foreground">Select this page</span>
          </li>
        )}
        {rows.map((f) => (
          <li key={f.id} className="flex gap-3 py-3">
            {selectable && (
              <SelectCheckbox checked={isSelected(selection, f.id)} onToggle={() => onToggleRow(f)} label={`Select ${f.filename}`}
                disabled={selection.kind === "all"} className="mt-1" />
            )}
            <FileText className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex items-baseline justify-between gap-2">
                <span className="truncate font-medium" title={f.filename}>{f.filename}</span>
                <span className="shrink-0 text-sm tabular-nums">{formatBytes(f.size_bytes)}</span>
              </div>
              <p className="truncate text-xs text-muted-foreground">{f.org_name} · {f.inbox_address}</p>
              <p className="text-xs text-muted-foreground tabular-nums">{formatDateTime(f.created_at)}</p>
              <div className="flex flex-wrap items-center gap-1">
                <ProviderBadge provider={providers.get(f.provider_id)} id={f.provider_id} />
                {moving(f)}
              </div>
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}
