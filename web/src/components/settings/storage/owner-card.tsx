"use client";

import { useState } from "react";
import { toast } from "sonner";
import { ArrowRightLeft, Crown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SectionHeading } from "@/components/settings/system/section-heading";
import { useOwnerCandidates, useTransferOwner, type OwnerState } from "@/hooks/use-storage-providers";
import { useAuthStore } from "@/stores/auth-store";
import { ConfirmIdentityDialog } from "./confirm-identity-dialog";

const ASSIGNED_VIA: Record<string, string> = {
  setup: "completed the setup wizard",
  oldest_admin: "was the longest-standing system admin when 1.30 was installed",
  transfer: "received the role from the previous owner",
};

/**
 * Who the platform owner is. The owner can hand the role to another system
 * admin: pick them, type their email address, confirm with the password.
 * Afterwards the storage settings refetch and turn read-only at once.
 */
export function OwnerCard({ state, loading, transferOpen, onTransferOpenChange }: {
  state: OwnerState | undefined;
  loading: boolean;
  transferOpen: boolean;
  onTransferOpenChange: (open: boolean) => void;
}) {
  const owner = state?.owner;
  return (
    <Card>
      <SectionHeading icon={Crown} title="Platform owner" description="The one account that can change storage and hand this role on." />
      <CardContent className="space-y-3">
        {loading ? (
          <Skeleton className="h-12 w-full" />
        ) : owner ? (
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div className="min-w-0">
              <p className="flex flex-wrap items-center gap-2 text-sm font-medium">
                {owner.display_name || owner.email}
                {state?.you_are_owner && <span className="rounded-full border border-info/20 bg-info/5 px-2 py-0.5 text-[10px] text-info">You</span>}
              </p>
              <p className="font-mono text-xs text-muted-foreground break-all">{owner.email}</p>
              <p className="mt-1 text-xs text-muted-foreground">
                Owner since {new Date(owner.since).toLocaleDateString()}; {ASSIGNED_VIA[owner.assigned_via] ?? owner.assigned_via}.
              </p>
            </div>
            {state?.you_are_owner && (
              <Button variant="outline" size="sm" className="gap-1.5 self-start sm:self-center" onClick={() => onTransferOpenChange(true)}>
                <ArrowRightLeft className="h-3.5 w-3.5" aria-hidden="true" /> Transfer ownership
              </Button>
            )}
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">No platform owner yet. The account that completes the setup wizard becomes the owner.</p>
        )}
      </CardContent>
      {state?.you_are_owner && <TransferOwnerDialog open={transferOpen} onOpenChange={onTransferOpenChange} />}
    </Card>
  );
}

function TransferOwnerDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const candidates = useOwnerCandidates(open);
  const transfer = useTransferOwner();
  const fetchMe = useAuthStore((s) => s.fetchMe);
  const [userId, setUserId] = useState("");
  const chosen = candidates.data?.find((c) => c.user_id === userId);
  const none = candidates.data && candidates.data.length === 0;

  const change = (v: boolean) => {
    onOpenChange(v);
    if (!v) setUserId("");
  };

  return (
    <ConfirmIdentityDialog
      open={open}
      onOpenChange={change}
      title="Transfer the owner role"
      description={
        <>
          <p>The new owner must be a system admin. From then on only they can change storage; you keep your system admin role and read access.</p>
          <p>You both get an email, and the change is recorded in the audit log.</p>
        </>
      }
      blocked={none ? "There is no other system admin. Make someone a system admin in Settings → Users first." : undefined}
      phrase={chosen ? { what: "their email address", value: chosen.email, fold: true } : null}
      actionLabel="Transfer ownership"
      pendingLabel="Transferring…"
      pendingAction={{ action: "transfer" }}
      onConfirm={async (c) => {
        if (!chosen) return;
        await transfer.mutateAsync({ user_id: chosen.user_id, ...c });
        toast.success(`${chosen.display_name || chosen.email} is now the platform owner`);
        change(false);
        void fetchMe();
      }}
    >
      <div className="space-y-1.5">
        <Label htmlFor="owner-transfer-to">New owner</Label>
        {candidates.isLoading ? (
          <Skeleton className="h-9 w-full" />
        ) : candidates.isError ? (
          <p role="alert" className="text-sm text-destructive">The system admins could not be loaded. Close this and try again.</p>
        ) : (
          <Select value={userId} onValueChange={setUserId} disabled={!!none}>
            <SelectTrigger id="owner-transfer-to" className="w-full min-w-0">
              <SelectValue placeholder="Choose a system admin" />
            </SelectTrigger>
            <SelectContent>
              {candidates.data?.map((c) => (
                <SelectItem key={c.user_id} value={c.user_id}>
                  {c.display_name ? `${c.display_name} (${c.email})` : c.email}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
    </ConfirmIdentityDialog>
  );
}
