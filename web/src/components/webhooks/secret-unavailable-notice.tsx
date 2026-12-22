import type { ReactNode } from "react";
import { KeyRound } from "lucide-react";
import { secretUnavailableMessage } from "@/lib/webhook-health";
import type { Webhook } from "@/types";

/**
 * Shown while a webhook's signing secret cannot be read (secret_unavailable):
 * what it means, and, for those who may manage the webhook, the way out.
 * `rotateAction` is the "Rotate secret" call to action (a dialog trigger).
 */
export function SecretUnavailableNotice({ webhook, rotateAction }: {
  webhook: Pick<Webhook, "active" | "secret_unavailable">;
  rotateAction?: ReactNode;
}) {
  if (!webhook.secret_unavailable) return null;
  const { title, detail } = secretUnavailableMessage(webhook);
  return (
    <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3 text-sm flex items-start gap-2" role="status">
      <KeyRound className="h-4 w-4 mt-0.5 shrink-0 text-destructive" aria-hidden="true" />
      <div className="flex-1 min-w-0 space-y-0.5">
        <p className="font-medium text-destructive">{title}</p>
        <p className="text-xs text-muted-foreground">{detail}</p>
      </div>
      {rotateAction && <div className="shrink-0">{rotateAction}</div>}
    </div>
  );
}
