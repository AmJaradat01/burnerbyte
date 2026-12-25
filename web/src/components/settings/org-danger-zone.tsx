"use client";

import { useEffect, useState } from "react";
import { useGuardedRouter } from "@/hooks/use-guarded-router";
import { TriangleExclamationPoint, ShieldCheck, Trash } from "lucide-react";
import { toast } from "sonner";
import { api, isSessionRevokedReauth } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { useAuthStore } from "@/stores/auth-store";
import { consumeReauthResult, isReauthRequired, userHasPassword } from "@/lib/reauth";
import { SSOReauthButtons } from "@/components/sso-reauth";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import type { Organization } from "@/types";

/**
 * Deleting the organization. The caller confirms by typing its name and
 * proving it is them, as for deleting their account: accounts with a
 * password enter it; accounts without one need a recent sign-in on this
 * session, and are offered a re-authentication with their identity provider
 * when the server asks for one (403 reauth_required). The provider brings
 * the browser back to /settings, which reopens this dialog.
 */
export function OrgDangerZone({ org, onDeleted }: { org: Organization; onDeleted: () => void | Promise<void> }) {
  const router = useGuardedRouter();
  const [open, setOpen] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [password, setPassword] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const [needsReauth, setNeedsReauth] = useState(false);
  const [reauthenticated, setReauthenticated] = useState(false);
  const user = useAuthStore((s) => s.user);
  const hasPassword = userHasPassword(user);

  // Back from the identity provider: /settings?section=general&reauth=ok or &reauth_error=…
  useEffect(() => {
    const result = consumeReauthResult();
    if (!result) return;
    setOpen(true); // eslint-disable-line react-hooks/set-state-in-effect -- one-time read of the return URL
    if (result.ok) {
      setReauthenticated(true);
      toast.success("Identity confirmed", { description: "Type the organization name to delete it." });
    } else {
      setNeedsReauth(true);
      setError(result.error);
    }
  }, []);

  const reset = () => { setConfirm(""); setPassword(""); setError(""); setNeedsReauth(false); };

  const handleDelete = async () => {
    if (confirm !== org.name) { setError("Organization name does not match."); return; }
    if (hasPassword && !password) { setError("Password is required."); return; }
    setError("");
    setDeleting(true);
    try {
      await api.del(`/orgs/${org.id}`, { password: hasPassword ? password : "" });
      toast.success("Organization deleted");
      setOpen(false);
      // Refreshing the org list drops the deleted org from the store; the
      // bootstrap then selects another org (or onboarding when none is left).
      try {
        await onDeleted();
      } catch (refreshErr) {
        // The org is gone either way; a failed list refresh only means the
        // switcher catches up on the next load.
        console.warn("org list refresh after delete failed", refreshErr);
      }
      // Nothing on the settings page can be saved any more.
      router.push("/", { discard: true });
    } catch (err) {
      if (isSessionRevokedReauth(err)) {
        // Signed out for repeated wrong passwords: the sign-in page explains.
        setOpen(false);
      } else if (isReauthRequired(err)) {
        setNeedsReauth(true);
        setReauthenticated(false);
        setError("For your security, sign in with your identity provider again, then delete the organization.");
      } else {
        setError(errorMessage(err, "Failed to delete organization"));
      }
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Card className="border-destructive/40">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base text-destructive">
          <div className="h-7 w-7 rounded-md bg-destructive/10 flex items-center justify-center">
            <TriangleExclamationPoint className="h-4 w-4 text-destructive" />
          </div>
          Danger Zone
        </CardTitle>
        <CardDescription>Permanently delete this organization and all its data.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3">
          <p className="text-sm text-muted-foreground">This removes all teams, domains, inboxes, emails, and members. This action cannot be undone.</p>
        </div>
        <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) reset(); }}>
          <DialogTrigger asChild>
            <Button variant="destructive" className="gap-1.5">
              <Trash className="h-4 w-4" /> Delete Organization
            </Button>
          </DialogTrigger>
          <DialogContent className="sm:max-w-md">
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2 text-destructive">
                <TriangleExclamationPoint className="h-5 w-5" /> Delete &quot;{org.name}&quot;
              </DialogTitle>
            </DialogHeader>
            <div className="space-y-4 pt-2">
              <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3">
                <p className="text-sm text-muted-foreground">
                  This will <strong>permanently delete</strong> the organization <strong>{org.name}</strong> and all associated data including teams, domains, inboxes, emails, webhooks, API keys, and audit logs. This action cannot be undone.
                </p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="dz-confirm" className="text-sm">Type <span className="font-mono font-semibold">{org.name}</span> to confirm</Label>
                <Input id="dz-confirm" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={org.name} autoComplete="off" />
              </div>
              {hasPassword ? (
                <div className="space-y-2">
                  <Label htmlFor="dz-password" className="text-sm">Enter your password</Label>
                  <Input id="dz-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Your account password" autoComplete="current-password" />
                </div>
              ) : reauthenticated ? (
                <p className="text-xs text-success bg-muted rounded-md p-2" role="status">
                  Identity confirmed. You can delete the organization now.
                </p>
              ) : (
                <p className="text-xs text-muted-foreground bg-muted rounded-md p-2">
                  Your account has no password. If you haven&apos;t signed in recently you&apos;ll be asked to sign in with your identity provider again.
                </p>
              )}
              {!hasPassword && needsReauth && (
                <div className="space-y-2 rounded-md border p-3">
                  <p className="text-sm font-medium flex items-center gap-2"><ShieldCheck className="h-4 w-4" /> Confirm it&apos;s you</p>
                  <SSOReauthButtons
                    returnTo="/settings?section=general"
                    noProviderHint="No identity provider is linked to your account. Sign out and sign in again, then delete the organization right away."
                  />
                </div>
              )}
              {error && (
                <div className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2">
                  <p className="text-sm text-destructive">{error}</p>
                </div>
              )}
              <div className="flex justify-end gap-2 pt-2">
                <Button variant="outline" onClick={() => { setOpen(false); reset(); }} disabled={deleting}>Cancel</Button>
                <Button variant="destructive" onClick={handleDelete} disabled={confirm !== org.name || (hasPassword && !password) || deleting} className="gap-1.5">
                  <Trash className="h-4 w-4" /> {deleting ? "Deleting…" : "Delete Organization"}
                </Button>
              </div>
            </div>
          </DialogContent>
        </Dialog>
      </CardContent>
    </Card>
  );
}
