"use client";

import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Ban, Eye } from "lucide-react";

/**
 * The bar above a page of keys, for a key manager: select-all for the keys on
 * the page that can still be revoked, and Revoke N. It is there whenever the
 * page lists keys, with select-all turned off when none can be revoked, so
 * the list starts at the same place whatever the keys are (and where its
 * placeholder put it).
 */
export function ApiKeyBulkBar({
  selectable,
  selected,
  onSelectedChange,
  onRevoke,
  pending,
}: {
  selectable: string[];
  selected: Set<string>;
  onSelectedChange: (ids: Set<string>) => void;
  onRevoke: (ids: string[]) => void;
  pending: boolean;
}) {
  const selectedOnPage = selectable.filter((id) => selected.has(id));
  const allSelected = selectable.length > 0 && selectedOnPage.length === selectable.length;
  const setSelected = onSelectedChange;
  return (
    <div className="flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2 text-sm">
      <label className={selectable.length === 0 ? "flex items-center gap-2 text-muted-foreground" : "flex items-center gap-2 cursor-pointer"}>
        <input
          type="checkbox"
          className="h-4 w-4 accent-primary"
          checked={allSelected}
          disabled={selectable.length === 0}
          onChange={(e) => {
            const next = new Set(selected);
            for (const id of selectable) {
              if (e.target.checked) next.add(id);
              else next.delete(id);
            }
            setSelected(next);
          }}
          aria-label="Select all keys on this page"
        />
        Select all on this page
      </label>
      <span className="text-muted-foreground tabular-nums">{selected.size} selected</span>
      {selected.size > 0 && (
        <div className="ml-auto flex items-center gap-2">
          <Button variant="ghost" size="sm" onClick={() => setSelected(new Set())}>Clear</Button>
          <ConfirmDialog
            trigger={
              <Button variant="destructive" size="sm" className="gap-1.5" disabled={pending}>
                <Ban className="h-3.5 w-3.5" /> {pending ? "Revoking…" : `Revoke ${selected.size}`}
              </Button>
            }
            title={`Revoke ${selected.size} API ${selected.size === 1 ? "key" : "keys"}?`}
            description="The selected keys stop working immediately. This cannot be undone."
            onConfirm={() => onRevoke([...selected])}
          />
        </div>
      )}
    </div>
  );
}

/** The same bar for someone who may only view the team's keys. */
export function ApiKeyViewOnlyBar() {
  return (
    <div className="flex items-center gap-2 rounded-lg border px-3 py-2 text-sm text-muted-foreground">
      <Eye className="h-4 w-4 shrink-0" aria-hidden="true" />
      <span className="truncate">View only: team leads and org admins manage keys</span>
    </div>
  );
}
