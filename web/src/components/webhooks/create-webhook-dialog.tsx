"use client";

import { useState } from "react";
import { useCreateWebhook } from "@/hooks/use-webhooks";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Plus } from "lucide-react";
import { isValidWebhookUrl, toggleEvent } from "./event-info";
import { EventSelector, UrlInput } from "./webhook-form-fields";
import { WebhookSecretReveal } from "./webhook-secret-reveal";

/** "Add Webhook": endpoint and events, then the signing secret once. */
export function CreateWebhookDialog({ orgId, teamId }: { orgId: string; teamId: string }) {
  const [url, setUrl] = useState("");
  const [events, setEvents] = useState<string[]>(["email.received"]);
  const [open, setOpen] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const createWebhook = useCreateWebhook(orgId, teamId);
  const creating = createWebhook.isPending;

  const urlValid = isValidWebhookUrl(url);
  const canSubmit = urlValid && events.length > 0 && !creating;

  const create = () => {
    if (!canSubmit) return;
    createWebhook.mutate({ url, events }, { onSuccess: (res) => setSecret(res.secret ?? null) });
  };

  const close = () => { setOpen(false); setSecret(null); setUrl(""); setEvents(["email.received"]); };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) close(); else setOpen(true); }}>
      <DialogTrigger asChild>
        <Button className="gap-2"><Plus className="h-4 w-4" /> Add Webhook</Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{secret ? "Webhook Created" : "Create a webhook"}</DialogTitle>
          {!secret && <DialogDescription>We&apos;ll send an HTTP POST to your URL when selected events occur.</DialogDescription>}
        </DialogHeader>
        {secret ? (
          <WebhookSecretReveal secret={secret} onDone={close}>
            <p className="text-xs text-muted-foreground">Use this secret to verify the <span className="font-mono">X-BurnerByte-Signature-V1</span> header: HMAC-SHA256 of <span className="font-mono">X-BurnerByte-Timestamp + &quot;.&quot; + body</span>. Reject stale timestamps to block replays.</p>
          </WebhookSecretReveal>
        ) : (
          <div className="space-y-5">
            <UrlInput url={url} onChange={setUrl} />
            <EventSelector events={events} onToggle={(e) => setEvents((prev) => toggleEvent(prev, e))} />
            <Button onClick={create} className="w-full" disabled={!canSubmit}>
              {creating ? "Creating…" : "Create Webhook"}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
