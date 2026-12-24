"use client";

import { useState, type ReactNode } from "react";
import { ROTATION_OVERLAP_HOURS } from "@/lib/webhook-health";
import { useRotateWebhookSecret } from "@/hooks/use-webhooks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { KeyRound } from "lucide-react";
import type { Webhook } from "@/types";
import { WebhookSecretReveal } from "./webhook-secret-reveal";

/** "No overlap", "12 hours", "7 days" and so on. */
export function overlapLabel(hours: number): string {
  if (hours === 0) return "No overlap";
  if (hours < 24) return `${hours} hour${hours === 1 ? "" : "s"}`;
  const days = hours / 24;
  return `${days} day${days === 1 ? "" : "s"}`;
}

/**
 * Replaces the signing secret, optionally keeping the old one signing for an
 * overlap window, then shows the new secret once.
 */
export function RotateSecretDialog({ orgId, teamId, webhook, trigger }: { orgId: string; teamId: string; webhook: Webhook; trigger?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [overlapHours, setOverlapHours] = useState<number>(24);
  const [confirming, setConfirming] = useState(false);
  const [result, setResult] = useState<Webhook | null>(null);
  const rotateSecret = useRotateWebhookSecret(orgId, teamId, webhook.id);
  const rotating = rotateSecret.isPending;
  // An unreadable secret cannot sign the overlap, and the server refuses one.
  const allowOverlap = !webhook.secret_unavailable;
  const hours = allowOverlap ? overlapHours : 0;

  const close = () => { setOpen(false); setConfirming(false); setResult(null); setOverlapHours(24); };

  const rotate = () => {
    rotateSecret.mutate(hours, {
      onSuccess: (res) => setResult(res),
      onSettled: () => setConfirming(false),
    });
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) close(); else setOpen(true); }}>
      <DialogTrigger asChild>
        {trigger ?? (
          <Button variant="ghost" size="sm" className="h-7 w-7 p-0" aria-label="Rotate signing secret" title="Rotate signing secret">
            <KeyRound className="h-3.5 w-3.5" />
          </Button>
        )}
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{result ? "New signing secret" : "Rotate signing secret"}</DialogTitle>
          {!result && (
            <DialogDescription>
              Generates a new secret for <span className="font-mono break-all">{webhook.url}</span>. The new secret is shown once.
            </DialogDescription>
          )}
        </DialogHeader>
        {result?.secret ? (
          <WebhookSecretReveal secret={result.secret} onDone={close}>
            <p className="text-xs text-muted-foreground">
              {result.previous_secret_expires_at
                ? `Until ${new Date(result.previous_secret_expires_at).toLocaleString()}, deliveries carry a v1= signature for each secret. Update your receiver before then.`
                : "The previous secret no longer signs deliveries. Update your receiver now."}
              {!webhook.active && " The webhook is still off: turn it on once your receiver has the new secret."}
            </p>
          </WebhookSecretReveal>
        ) : (
          <div className="space-y-4">
            <fieldset className="space-y-2" disabled={!allowOverlap}>
              <legend className="text-sm font-medium">Keep the old secret signing for</legend>
              <div className="flex flex-wrap gap-2">
                {ROTATION_OVERLAP_HOURS.map((h) => (
                  <Button
                    key={h}
                    type="button"
                    size="sm"
                    variant={hours === h ? "default" : "outline"}
                    aria-pressed={hours === h}
                    onClick={() => setOverlapHours(h)}
                  >
                    {overlapLabel(h)}
                  </Button>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">
                {!allowOverlap
                  ? "The current secret cannot be read, so it cannot sign during an overlap."
                  : hours > 0
                    ? "During the overlap every delivery carries two v1= signatures, one per secret. Your receiver must accept a request when any entry matches."
                    : "The old secret stops signing immediately; deliveries fail verification until your receiver has the new one."}
              </p>
            </fieldset>
            {confirming ? (
              <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3 space-y-3">
                <p className="text-sm">
                  Rotate the secret{hours > 0 ? ` with a ${overlapLabel(hours).toLowerCase()} overlap` : " with no overlap"}? This cannot be undone.
                </p>
                <div className="flex gap-2">
                  <Button variant="outline" className="flex-1" onClick={() => setConfirming(false)} disabled={rotating}>Cancel</Button>
                  <Button variant="destructive" className="flex-1" onClick={rotate} disabled={rotating}>
                    {rotating ? "Rotating…" : "Rotate secret"}
                  </Button>
                </div>
              </div>
            ) : (
              <Button className="w-full" onClick={() => setConfirming(true)}>Continue</Button>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
