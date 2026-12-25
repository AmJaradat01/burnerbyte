"use client";

import { useState } from "react";
import { cn } from "@/lib/utils";
import { failureStreakLabel, webhookHealth } from "@/lib/webhook-health";
import { useUpdateWebhook } from "@/hooks/use-webhooks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { TriangleExclamationPoint, CircleCheck, KeyRound, LinkHorizontal, Pencil, CircleX } from "lucide-react";
import type { Webhook } from "@/types";
import { isValidWebhookUrl, toggleEvent } from "./event-info";
import { EventSelector, UrlInput } from "./webhook-form-fields";

/** Edit a webhook's endpoint and events; the form restarts from the saved values each time it opens. */
export function EditWebhookDialog({ orgId, teamId, webhook }: { orgId: string; teamId: string; webhook: Webhook }) {
  const [url, setUrl] = useState(webhook.url);
  const [events, setEvents] = useState<string[]>(webhook.events ?? []);
  const [open, setOpen] = useState(false);
  const update = useUpdateWebhook(orgId, teamId, webhook);
  const saving = update.isPending;

  const urlValid = isValidWebhookUrl(url);
  const canSubmit = urlValid && events.length > 0 && !saving;

  const save = () => {
    if (!canSubmit) return;
    update.mutate({ url, events }, { onSuccess: () => setOpen(false) });
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (v) { setUrl(webhook.url); setEvents(webhook.events ?? []); } }}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="sm" className="h-7 w-7 p-0" aria-label="Edit webhook"><Pencil className="h-3.5 w-3.5" /></Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Edit webhook</DialogTitle>
          <DialogDescription>Update the endpoint URL or subscribed events.</DialogDescription>
        </DialogHeader>
        <div className="space-y-5">
          {/* Status banner */}
          <EditStatusBanner webhook={webhook} />

          <UrlInput url={url} onChange={setUrl} />
          <EventSelector events={events} onToggle={(e) => setEvents((prev) => toggleEvent(prev, e))} />

          <Button onClick={save} className="w-full" disabled={!canSubmit}>
            {saving ? "Saving…" : "Save Changes"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

/** The webhook's health, at the top of the edit dialog. */
function EditStatusBanner({ webhook }: { webhook: Webhook }) {
  const h = webhookHealth(webhook);
  const tone =
    h.state === "disabled" ? "bg-muted text-muted-foreground" :
    h.state === "healthy" ? "bg-success/10 text-success" :
    h.state === "idle" ? "bg-muted text-muted-foreground" :
    "bg-destructive/10 text-destructive";
  const Icon =
    h.state === "disabled" || h.state === "auto-disabled" ? CircleX :
    h.state === "healthy" ? CircleCheck :
    h.state === "idle" ? LinkHorizontal :
    h.state === "secret-unavailable" ? KeyRound : TriangleExclamationPoint;
  const label =
    h.state === "auto-disabled" ? `Auto-disabled: ${webhook.disabled_reason}` :
    h.state === "disabled" ? "Disabled" :
    h.state === "secret-unavailable" ? "Signing secret cannot be read on this server; deliveries are skipped until it is rotated" :
    h.state === "failing" ? `Failing: ${failureStreakLabel(h)}` :
    h.state === "healthy" ? "Healthy" : "No deliveries yet";
  return (
    <div className={cn("flex items-center gap-2 rounded-lg px-3 py-2 text-sm", tone)}>
      <Icon className="h-4 w-4 shrink-0" />
      <span className="font-medium">{label}</span>
    </div>
  );
}
