"use client";

import { useState } from "react";
import { LoaderCircle } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useControlMove } from "@/hooks/use-stored-files";
import { ACTION_LABELS, confirmWord, controlBody, plural, type MoveAction, type MigrationProgress } from "@/lib/stored-files";
import { useReverify } from "./reverify";

function explain(action: MoveAction, p: MigrationProgress): string {
  const j = p.job;
  switch (action) {
    case "pause":
      return "Files being copied right now finish; no new ones start until you resume.";
    case "resume":
      return "The move picks up where it stopped.";
    case "cancel":
      return j.moved_items > 0
        ? `${plural(j.moved_items, "file")} already moved stay on ${j.target_provider_name} and keep working. The rest stay where they are.`
        : "Files that haven't moved yet stay where they are.";
    case "retry":
      return `${plural(j.failed_items, "failed file")} will be tried again.`;
    case "release-sources":
      return `${plural(p.stats.kept_sources, "old copy", "old copies")} kept by this move will be deleted from their old provider. The moved files are not affected. This cannot be undone.`;
  }
}

interface ControlDialogProps {
  action: MoveAction | null;
  progress: MigrationProgress;
  reauthenticated: boolean;
  onClose: () => void;
}

/** Confirms a move control: the action's word typed back and re-verification. */
export function ControlDialog(props: ControlDialogProps) {
  return (
    <Dialog open={!!props.action} onOpenChange={(o) => { if (!o) props.onClose(); }}>
      {props.action && <ControlBody {...props} action={props.action} />}
    </Dialog>
  );
}

function ControlBody({ action, progress, reauthenticated, onClose }: ControlDialogProps & { action: MoveAction }) {
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const reverify = useReverify(reauthenticated);
  const control = useControlMove();
  const word = confirmWord(action);
  const destructive = action === "cancel" || action === "release-sources";
  const canSubmit = confirm.trim().toLowerCase() === word && reverify.ready && !control.isPending;

  const submit = async () => {
    setError("");
    try {
      const res = await control.mutateAsync({ id: progress.job.id, action, body: controlBody(reverify.password, confirm.trim()) });
      const done: Record<MoveAction, string> = {
        pause: "Move paused",
        resume: "Move resumed",
        cancel: res.migration.moved_items > 0 ? `Move cancelled; ${plural(res.migration.moved_items, "file")} already moved stay moved` : "Move cancelled",
        retry: `${plural(res.count, "file")} queued again`,
        "release-sources": `${plural(res.count, "old copy", "old copies")} queued for deletion`,
      };
      toast.success(done[action]);
      onClose();
    } catch (err) {
      const msg = reverify.failure(err, `Couldn't ${ACTION_LABELS[action].toLowerCase()}`);
      if (msg === null) onClose();
      else setError(msg);
    }
  };

  return (
    <DialogContent className="sm:max-w-md">
      <DialogHeader>
        <DialogTitle>{ACTION_LABELS[action]}</DialogTitle>
        <DialogDescription>{explain(action, progress)}</DialogDescription>
      </DialogHeader>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (canSubmit) void submit(); }}>
        <div className="space-y-2">
          <Label htmlFor="mc-confirm">Type <span className="font-mono font-semibold">{word}</span> to confirm</Label>
          <Input id="mc-confirm" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={word} autoComplete="off" />
        </div>
        {reverify.fields("mc")}
        {error && <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">{error}</div>}
        <DialogFooter className="gap-2">
          <Button type="button" variant="outline" onClick={onClose} disabled={control.isPending}>Back</Button>
          <Button type="submit" variant={destructive ? "destructive" : "default"} disabled={!canSubmit} className="gap-1.5">
            {control.isPending && <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" />}
            {ACTION_LABELS[action]}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  );
}
