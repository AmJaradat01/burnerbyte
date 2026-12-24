"use client";

import { useState } from "react";
import Link from "next/link";
import { FilePlusCorner, LoaderCircle } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { useStartMove } from "@/hooks/use-stored-files";
import { KIND_LABELS, newFilesOnlyBody, targetChoices, type StorageProviderSummary } from "@/lib/stored-files";
import { sectionHref } from "@/components/settings/settings-sections";
import { useReverify } from "./reverify";

interface NewFilesDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  providers: StorageProviderSummary[];
  reauthenticated: boolean;
}

/**
 * "New files only": the chosen provider becomes the active one, so new files
 * are stored there, and nothing already stored moves. The same switch as
 * Activate in Settings → Storage: the server tests the provider again first,
 * and records and emails it the same way.
 */
export function NewFilesDialog(props: NewFilesDialogProps) {
  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      {props.open && <NewFilesBody {...props} />}
    </Dialog>
  );
}

function NewFilesBody({ onOpenChange, providers, reauthenticated }: NewFilesDialogProps) {
  const [targetId, setTargetId] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const reverify = useReverify(reauthenticated);
  const start = useStartMove();
  const choices = targetChoices(providers).filter((c) => !c.provider.active);
  const target = providers.find((p) => p.id === targetId);
  const canSubmit = !!target && confirm.trim() === target.name && reverify.ready && !start.isPending;
  useUnsavedChanges(confirm !== "" || reverify.password !== "");

  const submit = async () => {
    if (!target) return;
    setError("");
    try {
      await start.mutateAsync(newFilesOnlyBody(target.id, reverify.password, confirm.trim()));
      toast.success(`${target.name} is now active`, { description: "New files are stored there. Files already stored stay where they are." });
      onOpenChange(false);
    } catch (err) {
      const msg = reverify.failure(err, "Couldn't activate the provider");
      if (msg === null) onOpenChange(false);
      else setError(msg);
    }
  };

  return (
    <DialogContent className="sm:max-w-md">
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2"><FilePlusCorner className="h-5 w-5" aria-hidden="true" /> New files only</DialogTitle>
        <DialogDescription>
          Make another provider the active one: every attachment received from now on is stored there. Files already stored are not
          moved and keep working from where they are. The provider&apos;s saved settings are tested again first; if the test fails,
          nothing changes. This is the same as Activate in{" "}
          <Link href={sectionHref("storage")} scroll={false} className="font-medium text-primary underline-offset-4 hover:underline">Storage</Link>.
        </DialogDescription>
      </DialogHeader>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (canSubmit) void submit(); }}>
        {choices.length === 0 ? (
          <p className="rounded-md bg-muted p-3 text-sm text-muted-foreground">
            There is no other provider to make active. Add one and test it in{" "}
            <Link href={sectionHref("storage")} scroll={false} className="font-medium text-primary underline-offset-4 hover:underline">Storage</Link>.
          </p>
        ) : (
          <fieldset className="space-y-2">
            <legend className="text-sm font-medium">Store new files on</legend>
            {choices.map(({ provider: p, eligible, reason }) => (
              <label key={p.id} className={`flex items-start gap-3 rounded-md border p-3 text-sm ${eligible ? "cursor-pointer hover:bg-accent/50" : "cursor-not-allowed opacity-60"} ${targetId === p.id ? "border-primary ring-1 ring-primary" : ""}`}>
                <input type="radio" name="nf-target" value={p.id} checked={targetId === p.id} disabled={!eligible} onChange={() => setTargetId(p.id)} className="mt-0.5 accent-primary" />
                <span>
                  <span className="block font-medium">{p.name}</span>
                  <span className="block text-xs text-muted-foreground">{KIND_LABELS[p.kind] ?? p.kind}{eligible ? " · connection test passed" : ` · ${reason}`}</span>
                </span>
              </label>
            ))}
          </fieldset>
        )}
        {target && (
          <div className="space-y-3 border-t pt-4">
            <div className="space-y-2">
              <Label htmlFor="nf-confirm">Type <span className="font-mono font-semibold">{target.name}</span> to confirm</Label>
              <Input id="nf-confirm" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={target.name} autoComplete="off" />
            </div>
            {reverify.fields("nf")}
          </div>
        )}
        {error && <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">{error}</div>}
        <DialogFooter className="gap-2">
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={start.isPending}>Cancel</Button>
          <Button type="submit" disabled={!canSubmit} className="gap-1.5">
            {start.isPending && <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" />}
            {start.isPending ? "Testing and activating…" : "Activate"}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  );
}
