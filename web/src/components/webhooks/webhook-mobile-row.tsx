"use client";

import { cn } from "@/lib/utils";
import { timeAgo } from "@/lib/time";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ChevronDown, ChevronRight, LinkHorizontal, Trash } from "lucide-react";
import type { Webhook } from "@/types";
import { DeliveryLogPanel } from "./delivery-log-panel";
import { EditWebhookDialog } from "./edit-webhook-dialog";
import { RotateSecretDialog } from "./rotate-secret-dialog";
import { SecretNotice } from "./secret-notice";
import { ActiveToggle, AutoDisabledNotice, FailureStreakNotice, rowTint, WebhookStatusBadge } from "./webhook-status";

/** A webhook as a stacked row on small screens. */
export function WebhookMobileRow({ webhook: w, expanded, onToggleExpand, onToggleActive, onDelete, orgId, teamId, canManage }: {
  webhook: Webhook; expanded: boolean; onToggleExpand: () => void; onToggleActive: (v: boolean) => void; onDelete: () => void; orgId: string; teamId: string; canManage: boolean;
}) {
  return (
    <div className={cn("px-4 py-3 space-y-2", !w.active && "opacity-60")}>
      {/* Top: URL + status */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className={cn(
            "h-7 w-7 rounded-md flex items-center justify-center shrink-0",
            rowTint(w).bg,
          )}>
            <LinkHorizontal className={cn(
              "h-3.5 w-3.5",
              rowTint(w).fg,
            )} />
          </span>
          <span className="font-mono text-sm truncate">{w.url}</span>
        </div>
        <WebhookStatusBadge webhook={w} />
      </div>

      {/* Meta row */}
      <div className="flex items-center gap-3 text-xs text-muted-foreground pl-9">
        <div className="flex flex-wrap gap-1">
          {w.events?.map((e) => (
            <span key={e} className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium">
              {e.split(".")[1]}
            </span>
          ))}
        </div>
        {w.last_attempt_at && (
          <span className="ml-auto shrink-0">{timeAgo(w.last_attempt_at)}</span>
        )}
      </div>

      {/* Actions */}
      <AutoDisabledNotice webhook={w} canManage={canManage} onReEnable={() => onToggleActive(true)} />
      <FailureStreakNotice webhook={w} />
      <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />

      <div className="flex items-center gap-1.5 pt-1 border-t">
        {canManage && <ActiveToggle webhook={w} onToggleActive={onToggleActive} />}
        <button
          onClick={onToggleExpand}
          className="h-7 px-2 flex items-center gap-1 rounded-md text-xs text-muted-foreground hover:text-foreground hover:bg-muted transition-colors duration-150"
          aria-expanded={expanded}
        >
          {expanded ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
          Logs
        </button>
        {canManage && (
          <div className="ml-auto flex items-center gap-1">
            <RotateSecretDialog orgId={orgId} teamId={teamId} webhook={w} />
            <EditWebhookDialog orgId={orgId} teamId={teamId} webhook={w} />
            <ConfirmDialog
              trigger={<Button variant="ghost" size="sm" className="h-7 w-7 p-0 text-destructive hover:text-destructive" aria-label="Delete"><Trash className="h-3.5 w-3.5" /></Button>}
              title="Delete webhook?"
              description={`${w.url} will stop receiving events.`}
              onConfirm={onDelete}
            />
          </div>
        )}
      </div>

      {/* Expanded delivery logs */}
      {expanded && (
        <div className="border-t pt-2 animate-in fade-in slide-in-from-top-1 duration-150">
          <DeliveryLogPanel orgId={orgId} teamId={teamId} webhookId={w.id} />
        </div>
      )}
    </div>
  );
}
