"use client";

import { timeAgo } from "@/lib/time";
import { rotationOverlapActive } from "@/lib/webhook-health";
import { Button } from "@/components/ui/button";
import { KeyRound } from "lucide-react";
import type { Webhook } from "@/types";
import { RotateSecretDialog } from "./rotate-secret-dialog";
import { SecretUnavailableNotice } from "./secret-unavailable-notice";

/** Secret problems and an open rotation overlap. */
export function SecretNotice({ webhook: w, orgId, teamId, canManage }: { webhook: Webhook; orgId: string; teamId: string; canManage: boolean }) {
  if (w.secret_unavailable) {
    return (
      <SecretUnavailableNotice
        webhook={w}
        rotateAction={canManage ? (
          <RotateSecretDialog
            orgId={orgId}
            teamId={teamId}
            webhook={w}
            trigger={
              <Button variant="outline" size="sm" className="h-8 gap-1">
                <KeyRound className="h-3.5 w-3.5" /> Rotate secret
              </Button>
            }
          />
        ) : undefined}
      />
    );
  }
  if (rotationOverlapActive(w)) {
    return (
      <div className="rounded-lg border p-3 text-xs text-muted-foreground flex items-start gap-2" role="status">
        <KeyRound className="h-4 w-4 shrink-0" aria-hidden="true" />
        <span>
          Secret rotated{w.secret_rotated_at ? ` ${timeAgo(w.secret_rotated_at)}` : ""}. Deliveries are signed with both the new and the previous secret until{" "}
          {new Date(w.previous_secret_expires_at!).toLocaleString()}.
        </span>
      </div>
    );
  }
  return null;
}
