"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Mail, RefreshCw, Upload, UserPlus } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { useRoles } from "@/hooks/use-roles";
import { useSendBulkInvites, useSendInvite, type BulkInviteResult } from "@/hooks/use-org-users";
import { bulkInviteReasonLabel } from "@/lib/invite-results";
import { AllowedAuthField, InviteRoleField, TeamAssignmentsField, useInviteAccess } from "./invite-access";
import { failureText } from "./user-toasts";

const EMAIL_RE = /^[^\s@]+@[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*\.[a-zA-Z]{2,}$/;

/** Addresses in the bulk box: one per line, or separated by commas or semicolons. */
export function parseEmailList(text: string): string[] {
  return text
    .split(/[\n,;]+/)
    .map((e) => e.trim())
    .filter((e) => e.length > 0);
}

export const BULK_INVITE_LIMIT = 100;

export function InviteDialog({ orgId }: { orgId: string }) {
  const { orgRoles, teamRoles } = useRoles();
  const access = useInviteAccess();
  const send = useSendInvite(orgId);
  const [email, setEmail] = useState("");
  const [open, setOpen] = useState(false);
  const sending = send.isPending;
  const emailValid = EMAIL_RE.test(email);

  useUnsavedChanges(open && (email !== "" || access.changed));

  const resetForm = () => {
    setEmail("");
    access.reset();
  };

  const invite = async () => {
    if (!email || !emailValid) return;
    try {
      await send.mutateAsync({ email, ...access.payload() });
      toast.success(`Invite sent to ${email}`);
      setOpen(false);
      resetForm();
    } catch (err) {
      toast.error(failureText(err, "Invite failed"));
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) resetForm(); }}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5"><UserPlus className="h-3.5 w-3.5" /> Invite User</Button>
      </DialogTrigger>
      <DialogContent className="max-w-xl max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><UserPlus className="h-5 w-5 text-primary" /> Invite a user</DialogTitle>
          <DialogDescription>They&apos;ll receive an email with a link to join your organization.</DialogDescription>
        </DialogHeader>
        <div className="space-y-5">
          <div className="space-y-4">
            <div className="space-y-2">
              <Label className="text-sm font-medium">Email</Label>
              <div className="relative">
                <Input type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="colleague@example.com" onKeyDown={(e) => e.key === "Enter" && invite()} className="pl-9" />
                <Mail className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" />
              </div>
              {email && !emailValid && (
                <p className="text-xs text-destructive">Please enter a valid email address</p>
              )}
            </div>
            <InviteRoleField access={access} orgRoles={orgRoles} labelClassName="text-sm font-medium" />
          </div>

          <AllowedAuthField access={access} hint="Choose which methods this user can use to accept." />
          <TeamAssignmentsField access={access} teamRoles={teamRoles} hint="Assign to teams when they accept." />

          <Button onClick={invite} className="w-full h-11 text-sm font-medium gap-2" disabled={!email || !emailValid || sending}>
            {sending ? <><RefreshCw className="h-4 w-4 animate-spin" /> Sending…</> : <><Mail className="h-4 w-4" /> Send Invite</>}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function BulkInviteDialog({ orgId }: { orgId: string }) {
  const { orgRoles, teamRoles } = useRoles();
  const access = useInviteAccess();
  const send = useSendBulkInvites(orgId);
  const [open, setOpen] = useState(false);
  const [emailsText, setEmailsText] = useState("");
  const [result, setResult] = useState<BulkInviteResult | null>(null);
  const sending = send.isPending;

  useUnsavedChanges(open && !result && (emailsText.trim() !== "" || access.changed));

  const resetForm = () => {
    setEmailsText("");
    access.reset();
    setResult(null);
  };

  const sendBulk = async () => {
    const emails = parseEmailList(emailsText);
    if (emails.length === 0) return;
    setResult(null);
    try {
      const res = await send.mutateAsync({ emails, ...access.payload() });
      setResult(res);
      if (res.created > 0) {
        toast.success(`${res.created} invite${res.created !== 1 ? "s" : ""} sent`);
      }
    } catch (err) {
      toast.error(failureText(err, "Bulk invite failed"));
    }
  };

  const emailCount = parseEmailList(emailsText).length;

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) resetForm(); }}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="gap-1.5"><Upload className="h-3.5 w-3.5" /> Bulk Invite</Button>
      </DialogTrigger>
      <DialogContent className="max-w-xl max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><Upload className="h-5 w-5 text-primary" /> Bulk Invite</DialogTitle>
          <DialogDescription>Invite multiple users at once. All invites share the same role, auth methods, and team assignments.</DialogDescription>
        </DialogHeader>
        <div className="space-y-5">
          <div className="space-y-2">
            <Label className="text-sm font-medium">Email Addresses</Label>
            <Textarea
              value={emailsText}
              onChange={(e) => setEmailsText(e.target.value)}
              placeholder={"user1@example.com\nuser2@example.com\nuser3@example.com"}
              rows={5}
              className="font-mono text-sm"
            />
            <p className="text-xs text-muted-foreground">
              Enter one email per line, or separate with commas. {emailCount > 0 && <span className="font-medium">{emailCount} email{emailCount !== 1 ? "s" : ""}</span>}
              {emailCount > BULK_INVITE_LIMIT && <span className="text-destructive ml-1">(max {BULK_INVITE_LIMIT})</span>}
            </p>
          </div>

          <InviteRoleField access={access} orgRoles={orgRoles} />
          <AllowedAuthField access={access} hint="Applied to all invites in this batch." />
          <TeamAssignmentsField access={access} teamRoles={teamRoles} hint="Applied to all invites in this batch." />

          <Button onClick={sendBulk} className="w-full h-11 text-sm font-medium gap-2" disabled={emailCount === 0 || emailCount > BULK_INVITE_LIMIT || sending}>
            {sending ? <><RefreshCw className="h-4 w-4 animate-spin" /> Sending…</> : <><Upload className="h-4 w-4" /> Send {emailCount} Invite{emailCount !== 1 ? "s" : ""}</>}
          </Button>

          {result && <BulkInviteResults result={result} />}
        </div>
      </DialogContent>
    </Dialog>
  );
}

/** Created, skipped and failed counts, with the reason for each address left out. */
export function BulkInviteResults({ result }: { result: BulkInviteResult }) {
  return (
    <div className="border-t pt-5 space-y-4">
      <p className="text-sm font-semibold">Results</p>
      <div className="grid grid-cols-3 gap-3 text-center">
        <div className="rounded-xl border p-3 bg-success/5">
          <p className="text-2xl font-bold text-success tabular-nums">{result.created}</p>
          <p className="text-xs font-medium text-success">Created</p>
        </div>
        <div className="rounded-xl border p-3 bg-warning/5">
          <p className="text-2xl font-bold text-warning tabular-nums">{result.skipped?.length ?? 0}</p>
          <p className="text-xs font-medium text-warning">Skipped</p>
        </div>
        <div className="rounded-xl border p-3 bg-destructive/5">
          <p className="text-2xl font-bold text-destructive tabular-nums">{result.failed?.length ?? 0}</p>
          <p className="text-xs font-medium text-destructive">Failed</p>
        </div>
      </div>
      {result.skipped && result.skipped.length > 0 && (
        <div className="space-y-1">
          <p className="text-xs font-medium text-warning">Skipped</p>
          {result.skipped.map((s, i) => (
            <p key={i} className="text-xs text-muted-foreground">{s.email} — {bulkInviteReasonLabel(s.reason)}</p>
          ))}
        </div>
      )}
      {result.failed && result.failed.length > 0 && (
        <div className="space-y-1">
          <p className="text-xs font-medium text-destructive">Failed</p>
          {result.failed.map((f, i) => (
            <p key={i} className="text-xs text-muted-foreground">{f.email} — {bulkInviteReasonLabel(f.reason)}</p>
          ))}
        </div>
      )}
    </div>
  );
}
