"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Clock, RefreshCw, XCircle } from "lucide-react";
import { useResendInvite, useRevokeInvite } from "@/hooks/use-org-users";
import type { Invite } from "@/types";
import { ROLE_COLORS } from "./user-model";
import { failureText } from "./user-toasts";

/** Invites not yet accepted; hidden when there are none. */
export function PendingInvites({ invites, orgId }: { invites: Invite[]; orgId: string }) {
  if (invites.length === 0) return null;
  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-base flex items-center gap-2">
          <Clock className="h-4 w-4" /> Pending Invites
          <Badge variant="secondary" className="ml-1 text-xs">{invites.length}</Badge>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-2 pt-0">
        {invites.map((inv) => <PendingInviteRow key={inv.id} invite={inv} orgId={orgId} />)}
      </CardContent>
    </Card>
  );
}

/** Whole days until an invite expires, never below zero. */
export function inviteDaysLeft(expiresAt: string, now: number): number {
  return Math.max(0, Math.ceil((new Date(expiresAt).getTime() - now) / 86400000));
}

function PendingInviteRow({ invite: inv, orgId }: { invite: Invite; orgId: string }) {
  const revoke = useRevokeInvite(orgId);
  const resend = useResendInvite(orgId);

  const onRevoke = () => void revoke.mutateAsync(inv.id).then(
    () => toast.success("Invite revoked"),
    (err) => toast.error(failureText(err, "Failed")),
  );
  const onResend = () => void resend.mutateAsync(inv.id).then(
    () => toast.success(`Invite resent to ${inv.email}`),
    (err) => toast.error(failureText(err, "Failed")),
  );

  // Captured once per row mount; render itself must stay pure.
  const [now] = useState(() => Date.now());
  const daysLeft = inviteDaysLeft(inv.expires_at, now);

  return (
    <div className="flex items-center justify-between rounded-lg border p-3">
      <div className="flex items-center gap-3">
        <div className="flex h-8 w-8 items-center justify-center rounded-full bg-muted text-xs font-medium text-muted-foreground">
          {inv.email.charAt(0).toUpperCase()}
        </div>
        <div>
          <p className="text-sm font-medium">{inv.email}</p>
          <p className="text-xs text-muted-foreground">
            {daysLeft > 0 ? `Expires in ${daysLeft}d` : "Expiring today"} · Sent {new Date(inv.created_at).toLocaleDateString(undefined, { month: "short", day: "numeric" })}
          </p>
        </div>
      </div>
      <div className="flex items-center gap-2">
        <Badge variant="outline" className={`capitalize text-xs ${ROLE_COLORS[inv.org_role] ?? ""}`}>{inv.org_role}</Badge>
        {inv.team_assignments && inv.team_assignments.length > 0 ? (
          inv.team_assignments.map((ta: { team_id: string; team_name: string; team_role: string }) => (
            <Badge key={ta.team_id} variant="outline" className="text-xs text-primary border-primary/20">
              {ta.team_name} · {ta.team_role}
            </Badge>
          ))
        ) : inv.team_name ? (
          <Badge variant="outline" className="text-xs text-primary border-primary/20">
            {inv.team_name}{inv.team_role ? ` · ${inv.team_role}` : ""}
          </Badge>
        ) : null}
        <Button variant="ghost" size="sm" className="h-7 text-xs gap-1" onClick={onResend} disabled={resend.isPending}>
          <RefreshCw className={`h-3 w-3 ${resend.isPending ? "animate-spin" : ""}`} /> Resend
        </Button>
        <ConfirmDialog
          trigger={<Button variant="ghost" size="sm" aria-label="Revoke invite" className="h-7 w-7 p-0 text-destructive hover:text-destructive"><XCircle className="h-3.5 w-3.5" /></Button>}
          title="Revoke invite?"
          description={`The invite to ${inv.email} will be cancelled.`}
          onConfirm={onRevoke}
        />
      </div>
    </div>
  );
}
