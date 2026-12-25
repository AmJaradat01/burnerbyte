"use client";

import { useState } from "react";
import { ArrowRightLeft, LoaderCircle } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { useStartMove } from "@/hooks/use-stored-files";
import {
  DELETION_LABELS, KIND_LABELS, formatBytes, moveBody, plural, selectionTotals, targetChoices,
  type FileSelection, type MoveForm, type SourceDeletionMode, type StorageMigration, type StorageProviderSummary, type StoredFileTotals,
} from "@/lib/stored-files";
import { useReverify } from "./reverify";

interface MoveDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  selection: FileSelection;
  /** Totals of every file matching the filter (for "all matching"). */
  matching: StoredFileTotals | undefined;
  providers: StorageProviderSummary[];
  defaultConcurrency: number;
  reauthenticated: boolean;
  onStarted: (job: StorageMigration) => void;
}

const INITIAL: MoveForm = {
  targetId: "", sourceDeletion: "delayed", deletionDays: 7, includeNewFiles: false, activateTarget: false, concurrency: null, bandwidthMBps: 0,
};

/**
 * Review and start a move: the files and their size, the target (only
 * providers whose last connection test passed), what happens to the old
 * copies, then the target's name typed back and the owner's password.
 */
export function MoveDialog(props: MoveDialogProps) {
  // Mounted only while open, so every opening starts from a clean form.
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      {props.open && <MoveDialogBody {...props} />}
    </Dialog>
  );
}

function MoveDialogBody({ onOpenChange, selection, matching, providers, defaultConcurrency, reauthenticated, onStarted }: MoveDialogProps) {
  const [form, setForm] = useState<MoveForm>(INITIAL);
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const reverify = useReverify(reauthenticated);
  const start = useStartMove();
  const set = <K extends keyof MoveForm>(k: K, v: MoveForm[K]) => setForm((f) => ({ ...f, [k]: v }));

  const totals = selectionTotals(selection, matching);
  const choices = targetChoices(providers);
  const target = providers.find((p) => p.id === form.targetId);
  const byProvider = selection.kind === "all" ? matching?.by_provider ?? [] : [];
  const alreadyThere = target ? byProvider.find((b) => b.provider_id === target.id)?.count ?? 0 : 0;
  const daysValid = form.sourceDeletion !== "delayed" || (Number.isInteger(form.deletionDays) && form.deletionDays >= 1 && form.deletionDays <= 365);
  const bandwidthValid = form.bandwidthMBps === 0 || form.bandwidthMBps >= 0.1;
  const canSubmit = !!target && confirm.trim() === target.name && reverify.ready && daysValid && bandwidthValid && !start.isPending && (totals?.count ?? 0) > 0;

  useUnsavedChanges(confirm !== "" || reverify.password !== "");

  const submit = async () => {
    if (!target) return;
    setError("");
    try {
      const res = await start.mutateAsync(moveBody(selection, form, reverify.password, confirm.trim()));
      toast.success("Move started", { description: `${plural(res.migration.total_items || totals?.count || 0, "file")} to ${target.name}. Progress is shown above the list.` });
      onStarted(res.migration);
      onOpenChange(false);
    } catch (err) {
      const msg = reverify.failure(err, "Couldn't start the move");
      if (msg === null) onOpenChange(false);
      else setError(msg);
    }
  };

  return (
    <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-lg">
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2"><ArrowRightLeft className="h-5 w-5" aria-hidden="true" /> Move stored files</DialogTitle>
        <DialogDescription>
          Each file is copied, read back and checked before it switches over. Downloads keep working throughout.
        </DialogDescription>
      </DialogHeader>

      <form className="space-y-5" onSubmit={(e) => { e.preventDefault(); if (canSubmit) void submit(); }}>
        <section aria-labelledby="mv-review" className="rounded-lg border bg-muted/40 p-3 text-sm">
          <h3 id="mv-review" className="sr-only">Files to move</h3>
          <p className="font-medium tabular-nums">
            {totals ? `${plural(totals.count, "file")} · ${formatBytes(totals.bytes)}` : "Counting files…"}
          </p>
          <p className="text-muted-foreground">
            {selection.kind === "all" ? "Every file matching the current filters, as they stand when the move starts." : "The files you selected."}
          </p>
          {byProvider.length > 0 && (
            <ul className="mt-2 space-y-0.5 text-xs text-muted-foreground">
              {byProvider.map((b) => (
                <li key={b.provider_id} className="tabular-nums">
                  {providers.find((p) => p.id === b.provider_id)?.name ?? "Unknown provider"}: {plural(b.count, "file")}, {formatBytes(b.bytes)}
                </li>
              ))}
            </ul>
          )}
        </section>

        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Move to</legend>
          <div className="space-y-2">
            {choices.map(({ provider: p, eligible, reason }) => (
              <label key={p.id} className={`flex items-start gap-3 rounded-md border p-3 text-sm ${eligible ? "cursor-pointer hover:bg-accent/50" : "cursor-not-allowed opacity-60"} ${form.targetId === p.id ? "border-primary ring-1 ring-primary" : ""}`}>
                <input type="radio" name="mv-target" value={p.id} checked={form.targetId === p.id} disabled={!eligible}
                  onChange={() => set("targetId", p.id)} className="mt-0.5 accent-primary" />
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{p.name}{p.active ? " (active)" : ""}</span>
                  <span className="block text-xs text-muted-foreground">
                    {KIND_LABELS[p.kind] ?? p.kind}{eligible ? " · connection test passed" : ` · ${reason}`}
                  </span>
                </span>
              </label>
            ))}
          </div>
          {target && alreadyThere > 0 && (
            <p className="text-xs text-muted-foreground">{plural(alreadyThere, "file")} already on {target.name} will be left as they are.</p>
          )}
        </fieldset>

        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Old copies</legend>
          {(["delayed", "immediate", "keep"] as SourceDeletionMode[]).map((m) => (
            <div key={m} className="space-y-2">
              <label className="flex items-start gap-3 text-sm">
                <input type="radio" name="mv-deletion" value={m} checked={form.sourceDeletion === m} onChange={() => set("sourceDeletion", m)} className="mt-0.5 accent-primary" />
                <span>
                  {DELETION_LABELS[m]}
                  {m === "immediate" && <span className="block text-xs text-muted-foreground">Download links already handed out keep working for a short safety window first.</span>}
                  {m === "keep" && <span className="block text-xs text-muted-foreground">They stay until you delete them from the move&apos;s details, and the old provider can&apos;t be removed meanwhile.</span>}
                </span>
              </label>
              {m === "delayed" && form.sourceDeletion === "delayed" && (
                <div className="flex items-center gap-2 pl-7">
                  <Label htmlFor="mv-days" className="text-sm">Days</Label>
                  <Input id="mv-days" type="number" min={1} max={365} value={Number.isFinite(form.deletionDays) ? form.deletionDays : ""}
                    onChange={(e) => set("deletionDays", e.target.valueAsNumber)} className="h-8 w-24" aria-invalid={!daysValid} aria-describedby={daysValid ? undefined : "mv-days-error"} />
                  {!daysValid && <span id="mv-days-error" className="text-xs text-destructive">1 to 365</span>}
                </div>
              )}
            </div>
          ))}
        </fieldset>

        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Options</legend>
          <label className={`flex items-start gap-3 text-sm ${selection.kind !== "all" ? "opacity-60" : ""}`}>
            <input type="checkbox" checked={selection.kind === "all" && form.includeNewFiles} disabled={selection.kind !== "all"}
              onChange={(e) => set("includeNewFiles", e.target.checked)} className="mt-0.5 accent-primary" />
            <span>
              Also move matching files that arrive while it runs
              <span className="block text-xs text-muted-foreground">
                {selection.kind === "all" ? "Checked again before the move finishes." : "Available when you select all files matching a filter."}
              </span>
            </span>
          </label>
          <label className="flex items-start gap-3 text-sm">
            <input type="checkbox" checked={form.activateTarget} onChange={(e) => set("activateTarget", e.target.checked)} className="mt-0.5 accent-primary" />
            <span>
              Store new files on {target?.name ?? "the target"} from now on
              <span className="block text-xs text-muted-foreground">Makes it the active provider when the move starts.</span>
            </span>
          </label>
          <div className="grid gap-3 pt-1 sm:grid-cols-2">
            <div className="space-y-1">
              <Label htmlFor="mv-concurrency" className="text-xs text-muted-foreground">Files at once</Label>
              <Input id="mv-concurrency" type="number" min={1} max={32} placeholder={String(defaultConcurrency)}
                value={form.concurrency ?? ""} onChange={(e) => set("concurrency", e.target.value === "" ? null : Math.min(32, Math.max(1, e.target.valueAsNumber || 1)))} className="h-8" />
            </div>
            <div className="space-y-1">
              <Label htmlFor="mv-bandwidth" className="text-xs text-muted-foreground">Bandwidth limit (MB/s, 0 = none)</Label>
              <Input id="mv-bandwidth" type="number" min={0} step={0.1} value={form.bandwidthMBps}
                onChange={(e) => set("bandwidthMBps", Math.max(0, e.target.valueAsNumber || 0))} className="h-8" aria-invalid={!bandwidthValid} />
            </div>
          </div>
        </fieldset>

        {target && (
          <div className="space-y-3 border-t pt-4">
            <div className="space-y-2">
              <Label htmlFor="mv-confirm">Type <span className="font-mono font-semibold">{target.name}</span> to confirm</Label>
              <Input id="mv-confirm" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={target.name} autoComplete="off" />
            </div>
            {reverify.fields("mv")}
          </div>
        )}

        {error && (
          <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">{error}</div>
        )}

        <DialogFooter className="gap-2">
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={start.isPending}>Cancel</Button>
          <Button type="submit" disabled={!canSubmit} className="gap-1.5">
            {start.isPending ? <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" /> : <ArrowRightLeft className="h-4 w-4" aria-hidden="true" />}
            {start.isPending ? "Testing and starting…" : totals ? `Move ${plural(totals.count, "file")}` : "Move files"}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  );
}
