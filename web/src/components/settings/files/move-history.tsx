"use client";

import { RotateCcwClock } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { SectionHeading } from "@/components/settings/system/section-heading";
import { useDateFormat } from "@/hooks/use-date-format";
import { STATE_LABELS, deletionSummary, formatBytes, stateTone, type StorageMigration } from "@/lib/stored-files";

/** Past moves and switches, newest first; each opens its details. */
export function MoveHistory({ moves, selectedId, onSelect }: {
  moves: StorageMigration[];
  selectedId: string | null;
  onSelect: (id: string) => void;
}) {
  const { formatDateTime } = useDateFormat();
  return (
    <Card>
      <SectionHeading icon={RotateCcwClock} title="Move history" description="Every move and provider switch, newest first." />
      <CardContent>
        {moves.length === 0 ? (
          <p className="text-sm text-muted-foreground">No files have been moved yet.</p>
        ) : (
          <div className="@container">
            <div className="hidden @min-[46rem]:block">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Started</TableHead>
                    <TableHead>To</TableHead>
                    <TableHead>State</TableHead>
                    <TableHead className="text-right">Files</TableHead>
                    <TableHead className="text-right">Data</TableHead>
                    <TableHead>Old copies</TableHead>
                    <TableHead><span className="sr-only">Details</span></TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {moves.map((m) => (
                    <TableRow key={m.id} data-state={m.id === selectedId ? "selected" : undefined}>
                      <TableCell className="whitespace-nowrap tabular-nums">{formatDateTime(m.created_at)}</TableCell>
                      <TableCell>{m.target_provider_name}</TableCell>
                      <TableCell><Badge variant={stateTone(m.state)}>{m.mode === "new_files_only" ? "New files only" : STATE_LABELS[m.state]}</Badge></TableCell>
                      <TableCell className="text-right tabular-nums">{m.mode === "move" ? `${m.moved_items.toLocaleString("en-US")} / ${m.total_items.toLocaleString("en-US")}` : "—"}</TableCell>
                      <TableCell className="text-right tabular-nums">{m.mode === "move" ? formatBytes(m.moved_bytes) : "—"}</TableCell>
                      <TableCell className="min-w-40 whitespace-normal text-xs text-muted-foreground">{m.mode === "move" ? deletionSummary(m) : "—"}</TableCell>
                      <TableCell className="text-right">
                        {m.mode === "move" && (
                          <Button variant="ghost" size="sm" onClick={() => onSelect(m.id)} aria-pressed={m.id === selectedId}>Details</Button>
                        )}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
            <ul className="divide-y @min-[46rem]:hidden">
              {moves.map((m) => (
                <li key={m.id} className="flex items-start justify-between gap-3 py-3">
                  <div className="min-w-0 space-y-1">
                    <p className="text-sm font-medium">To {m.target_provider_name}</p>
                    <p className="text-xs text-muted-foreground tabular-nums">{formatDateTime(m.created_at)}</p>
                    {m.mode === "move" && (
                      <p className="text-xs text-muted-foreground tabular-nums">
                        {m.moved_items.toLocaleString("en-US")} / {m.total_items.toLocaleString("en-US")} files · {formatBytes(m.moved_bytes)}
                      </p>
                    )}
                  </div>
                  <div className="flex shrink-0 flex-col items-end gap-1">
                    <Badge variant={stateTone(m.state)}>{m.mode === "new_files_only" ? "New files only" : STATE_LABELS[m.state]}</Badge>
                    {m.mode === "move" && <Button variant="ghost" size="xs" onClick={() => onSelect(m.id)}>Details</Button>}
                  </div>
                </li>
              ))}
            </ul>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
