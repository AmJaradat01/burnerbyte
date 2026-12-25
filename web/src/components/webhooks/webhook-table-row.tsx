"use client";

import { cn } from "@/lib/utils";
import { timeAgo } from "@/lib/time";
import { useWebhookStats } from "@/hooks/use-webhooks";
import { Button } from "@/components/ui/button";
import { TableCell, TableRow } from "@/components/ui/table";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ChevronDown, ChevronRight, LinkHorizontal, Trash } from "lucide-react";
import type { Webhook } from "@/types";
import { DeliveryLogPanel } from "./delivery-log-panel";
import { EditWebhookDialog } from "./edit-webhook-dialog";
import { RotateSecretDialog } from "./rotate-secret-dialog";
import { SecretNotice } from "./secret-notice";
import { ActiveToggle, AutoDisabledNotice, FailureStreakNotice, rowTint, WebhookStatusBadge } from "./webhook-status";

/** A webhook in the desktop table; expanded, it shows stats and the delivery log. */
export function WebhookTableRow({ webhook: w, expanded, onToggleExpand, onToggleActive, onDelete, orgId, teamId, canManage }: {
  webhook: Webhook; expanded: boolean; onToggleExpand: () => void; onToggleActive: (v: boolean) => void; onDelete: () => void; orgId: string; teamId: string; canManage: boolean;
}) {
  const { data: stats } = useWebhookStats(orgId, teamId, w.id, expanded);

  return (
    <>
      <TableRow className={cn("group", !w.active && "opacity-60")}>
        {/* Endpoint */}
        <TableCell>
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
        </TableCell>

        {/* Status */}
        <TableCell>
          <WebhookStatusBadge webhook={w} />
        </TableCell>

        {/* Events */}
        <TableCell>
          <div className="flex flex-wrap gap-1">
            {w.events?.map((e) => (
              <span key={e} className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                {e.split(".")[1]}
              </span>
            ))}
          </div>
        </TableCell>

        {/* Last delivery */}
        <TableCell>
          {w.last_attempt_at ? (
            <div className="text-xs text-muted-foreground space-y-0.5">
              <span>{timeAgo(w.last_attempt_at)}</span>
              {w.last_status && (
                <span className={cn(
                  "ml-1.5 font-mono tabular-nums",
                  w.last_status >= 200 && w.last_status < 300 ? "text-success" : "text-destructive",
                )}>{w.last_status}</span>
              )}
            </div>
          ) : (
            <span className="text-xs text-muted-foreground">Never</span>
          )}
        </TableCell>

        {/* Actions */}
        <TableCell>
          <div className="flex items-center justify-end gap-1.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity duration-150">
            {canManage && <ActiveToggle webhook={w} onToggleActive={onToggleActive} />}
            <button
              onClick={onToggleExpand}
              className="h-7 w-7 flex items-center justify-center rounded-md hover:bg-muted transition-colors duration-150"
              aria-expanded={expanded}
              aria-label="Toggle delivery logs"
            >
              {expanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
            </button>
            {canManage && <RotateSecretDialog orgId={orgId} teamId={teamId} webhook={w} />}
            {canManage && <EditWebhookDialog orgId={orgId} teamId={teamId} webhook={w} />}
            {canManage && (
              <ConfirmDialog
                trigger={<Button variant="ghost" size="sm" className="h-7 w-7 p-0 text-destructive hover:text-destructive" aria-label="Delete"><Trash className="h-3.5 w-3.5" /></Button>}
                title="Delete webhook?"
                description={`${w.url} will stop receiving events.`}
                onConfirm={onDelete}
              />
            )}
          </div>
        </TableCell>
      </TableRow>
      {/* An unreadable secret is shown with its fix without expanding. */}
      {w.secret_unavailable && !expanded && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={5} className="pt-0 border-t-0">
            <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />
          </TableCell>
        </TableRow>
      )}
      {/* Expanded: stats + delivery logs */}
      {expanded && (
        <TableRow>
          <TableCell colSpan={5} className="p-0 border-t-0">
            <div className="px-4 py-3 bg-muted/20 animate-in fade-in slide-in-from-top-1 duration-150 space-y-3">
              <AutoDisabledNotice webhook={w} canManage={canManage} onReEnable={() => onToggleActive(true)} />
              <FailureStreakNotice webhook={w} />
              <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />
              {/* Stats summary */}
              {stats && stats.total_deliveries > 0 && (
                <div className="flex items-center gap-4 text-xs text-muted-foreground pb-2 border-b">
                  <span className="tabular-nums"><strong className="text-foreground">{stats.total_deliveries}</strong> deliveries</span>
                  <span className={cn("tabular-nums", stats.success_rate >= 95 ? "text-success" : stats.success_rate >= 80 ? "text-warning" : "text-destructive")}>
                    {stats.success_rate.toFixed(1)}% success
                  </span>
                  <span className="tabular-nums">{Math.round(stats.avg_response_time_ms)}ms avg</span>
                  {stats.failure_count > 0 && (
                    <span className="text-destructive tabular-nums">{stats.failure_count} failed</span>
                  )}
                </div>
              )}
              <DeliveryLogPanel orgId={orgId} teamId={teamId} webhookId={w.id} />
            </div>
          </TableCell>
        </TableRow>
      )}
    </>
  );
}
