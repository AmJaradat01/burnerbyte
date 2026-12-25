"use client";

import { cn } from "@/lib/utils";
import { timeAgo } from "@/lib/time";
import { webhookHealth, failureStreakLabel, disableWarning, canEnableWebhook } from "@/lib/webhook-health";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { TriangleExclamationPoint, CircleCheck, KeyRound, Power } from "lucide-react";
import type { Webhook } from "@/types";

/** Icon tint for a webhook row: red while failing, muted when off. */
export function rowTint(w: Webhook): { bg: string; fg: string } {
  if (!w.active) return { bg: "bg-muted", fg: "text-muted-foreground" };
  const state = webhookHealth(w).state;
  return state === "failing" || state === "secret-unavailable"
    ? { bg: "bg-destructive/10", fg: "text-destructive" }
    : { bg: "bg-primary/10", fg: "text-primary" };
}

/** Health of a webhook: auto-disabled, disabled, secret unreadable, failing, healthy or idle. */
export function WebhookStatusBadge({ webhook: w }: { webhook: Webhook }) {
  const h = webhookHealth(w);
  switch (h.state) {
    case "auto-disabled":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px]" title={w.disabled_reason}>
          <Power className="h-2.5 w-2.5" /> Auto-disabled
        </Badge>
      );
    case "disabled":
      return <Badge variant="secondary" className="text-[10px]">Disabled</Badge>;
    case "secret-unavailable":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px]" title="The signing secret cannot be read on this server; deliveries are skipped. Rotate the secret, or configure the ENCRYPTION_KEY it was encrypted with.">
          <KeyRound className="h-2.5 w-2.5" /> Secret unreadable
        </Badge>
      );
    case "failing":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px] tabular-nums" title={disableWarning(h) ?? undefined}>
          <TriangleExclamationPoint className="h-2.5 w-2.5" /> Failing · {h.threshold > 0 ? `${h.streak}/${h.threshold}` : h.streak}
        </Badge>
      );
    case "healthy":
      return (
        <Badge variant="success" className="gap-1 text-[10px]">
          <CircleCheck className="h-2.5 w-2.5" /> Healthy
        </Badge>
      );
    default:
      return <Badge variant="outline" className="text-[10px]">No deliveries</Badge>;
  }
}

/** Failure streak toward auto-disable, with a warning near the limit. */
export function FailureStreakNotice({ webhook: w }: { webhook: Webhook }) {
  const h = webhookHealth(w);
  if (h.state !== "failing") return null;
  const warning = disableWarning(h);
  return (
    <div
      className={cn(
        "rounded-lg border p-3 text-sm flex items-start gap-2",
        warning ? "border-destructive/20 bg-destructive/5" : "border-warning/20 bg-warning/5",
      )}
      role="status"
    >
      <TriangleExclamationPoint className={cn("h-4 w-4 mt-0.5 shrink-0", warning ? "text-destructive" : "text-warning")} aria-hidden="true" />
      <div className="space-y-0.5">
        <p className="font-medium tabular-nums">{failureStreakLabel(h)}</p>
        <p className="text-xs text-muted-foreground">
          {warning ?? (h.threshold > 0
            ? `The webhook is disabled automatically after ${h.threshold} consecutive failed deliveries. A successful delivery resets the count.`
            : "A successful delivery resets the count.")}
        </p>
      </div>
    </div>
  );
}

/**
 * Turning a webhook on is confirmed when the dispatcher switched it off: the
 * endpoint was failing, and re-enabling resets its failure budget.
 */
export function ActiveToggle({ webhook: w, onToggleActive }: { webhook: Webhook; onToggleActive: (v: boolean) => void }) {
  if (!canEnableWebhook(w)) {
    // The server refuses to turn it on (409) until the secret is rotated.
    return (
      <span title="Rotate the signing secret before turning this webhook on">
        <Switch checked={false} disabled aria-label="Enable (rotate the signing secret first)" size="sm" />
      </span>
    );
  }
  if (!w.active && w.disabled_reason) {
    return (
      <ReEnableButton webhook={w} onConfirm={() => onToggleActive(true)} compact />
    );
  }
  return <Switch checked={w.active} onCheckedChange={onToggleActive} aria-label={w.active ? "Disable" : "Enable"} size="sm" />;
}

/** Re-enabling an auto-disabled webhook, behind a confirmation. */
export function ReEnableButton({ webhook: w, onConfirm, compact = false }: { webhook: Webhook; onConfirm: () => void; compact?: boolean }) {
  return (
    <ConfirmDialog
      trigger={
        <Button variant="outline" size="sm" className={cn("gap-1", compact ? "h-7 px-2 text-xs" : "h-8")}>
          <Power className="h-3.5 w-3.5" /> Re-enable
        </Button>
      }
      title="Re-enable webhook?"
      description={`${w.url} was disabled automatically after repeated failed deliveries. Re-enabling resets its consecutive-failure count and starts delivering events again; make sure the endpoint is fixed first.`}
      onConfirm={onConfirm}
      variant="default"
    />
  );
}

/** Why the dispatcher disabled this webhook, with a way to turn it back on. */
export function AutoDisabledNotice({ webhook: w, canManage, onReEnable }: { webhook: Webhook; canManage: boolean; onReEnable: () => void }) {
  // An unreadable secret is explained (with its fix) by SecretNotice;
  // re-enabling would be refused until the secret is rotated.
  if (w.active || !w.disabled_reason || w.secret_unavailable) return null;
  return (
    <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3 text-sm flex items-start gap-2" role="status">
      <Power className="h-4 w-4 mt-0.5 shrink-0 text-destructive" aria-hidden="true" />
      <div className="flex-1 min-w-0 space-y-0.5">
        <p className="font-medium text-destructive">
          Disabled automatically{w.disabled_at ? ` ${timeAgo(w.disabled_at)}` : ""}
        </p>
        <p className="text-xs text-muted-foreground break-words">{w.disabled_reason}</p>
        {w.consecutive_failures > 0 && (
          <p className="text-xs text-muted-foreground tabular-nums">{failureStreakLabel(webhookHealth(w))}</p>
        )}
      </div>
      {canManage && <ReEnableButton webhook={w} onConfirm={onReEnable} />}
    </div>
  );
}
