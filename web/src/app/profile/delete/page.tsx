"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { api, isSessionRevokedReauth } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { consumeReauthResult, isReauthRequired, userHasPassword } from "@/lib/reauth";
import { SSOReauthButtons } from "@/components/sso-reauth";
import { deletionBlockers, describeDeletionBlockers, formatRetryAfter, lockedRetryAfter } from "@/lib/account-deletion";
import { useAuthStore } from "@/stores/auth-store";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "sonner";
import { TriangleExclamationPoint, ArrowLeft, ShieldCheck, Trash } from "lucide-react";

export default function DeleteAccountPage() {
  const user = useAuthStore((s) => s.user);
  const logout = useAuthStore((s) => s.logout);
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [needsReauth, setNeedsReauth] = useState(false);
  const [reauthenticated, setReauthenticated] = useState(false);
  // What must be handed over first, when the server refused the deletion.
  const [blockers, setBlockers] = useState<string[] | null>(null);

  // Accounts without a password (created through SSO) confirm by typing their
  // email and, unless they signed in moments ago, re-authenticating with their
  // identity provider.
  const hasPassword = userHasPassword(user);

  // Back from the identity provider: /profile/delete?reauth=ok or ?reauth_error=…
  useEffect(() => {
    const result = consumeReauthResult();
    if (!result) return;
    if (result.ok) {
      setReauthenticated(true); // eslint-disable-line react-hooks/set-state-in-effect -- one-time read of the return URL
      toast.success("Identity confirmed", { description: "Type your email address below to delete your account." });
    } else {
      setNeedsReauth(true);
      toast.error("Couldn't confirm your identity", { description: result.error, duration: 8000 });
    }
  }, []);

  if (!user) return (
    <div className="max-w-md space-y-6">
      <Skeleton className="h-8 w-32" />
      <Skeleton className="h-48 rounded-xl" />
    </div>
  );

  const emailMatches = confirm.trim().toLowerCase() === user.email.toLowerCase();
  const canSubmit = hasPassword ? confirm === "DELETE" && password.length > 0 : emailMatches;

  const handleDelete = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!canSubmit) return;
    setDeleting(true);
    setBlockers(null);
    try {
      await api.del("/auth/me", hasPassword ? { password } : { password: "", confirm_email: confirm.trim() });
      toast.success("Account deleted");
      logout();
    } catch (err: unknown) {
      if (isSessionRevokedReauth(err)) {
        // Signed out for repeated wrong passwords: the sign-in page explains.
        return;
      }
      if (isReauthRequired(err)) {
        setNeedsReauth(true);
        setReauthenticated(false);
        toast.error("Confirm it's you first", { description: "For your security, sign in with your identity provider again, then delete your account." });
      } else if (deletionBlockers(err)) {
        setBlockers(describeDeletionBlockers(deletionBlockers(err)!, true));
      } else if (lockedRetryAfter(err) !== null) {
        toast.error("Too many failed password attempts", {
          description: `Try again in ${formatRetryAfter(lockedRetryAfter(err)!)}.`,
          duration: 8000,
        });
      } else {
        toast.error(errorMessage(err, "Deletion failed"));
      }
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="max-w-md space-y-6">
      <div className="flex items-center gap-2">
        <Link href="/profile">
          <Button variant="ghost" size="sm" className="gap-1.5"><ArrowLeft className="h-4 w-4" /> Back to Profile</Button>
        </Link>
      </div>
      <header className="flex items-center gap-3">
        <div className="h-9 w-9 rounded-lg bg-destructive/10 flex items-center justify-center shrink-0" aria-hidden="true">
          <Trash className="h-4 w-4 text-destructive" />
        </div>
        <div className="min-w-0">
          <h1 className="text-headline">Delete Account</h1>
          <p className="text-sm text-muted-foreground">Permanently delete your account and all associated data.</p>
        </div>
      </header>

      <div className="rounded-lg border border-destructive/30 bg-destructive/5 p-4 flex items-start gap-3" role="alert">
        <TriangleExclamationPoint className="h-5 w-5 text-destructive shrink-0 mt-0.5" />
        <div className="space-y-1">
          <p className="text-sm font-semibold text-destructive">Permanent action — cannot be undone</p>
          <p className="text-sm text-muted-foreground">Your account, all inboxes, received emails, API keys, and team memberships will be immediately and permanently deleted.</p>
        </div>
      </div>

      {blockers && blockers.length > 0 && (
        <div className="rounded-lg border border-warning/40 bg-warning/10 p-4 flex items-start gap-3" role="alert" aria-labelledby="blocked-title">
          <TriangleExclamationPoint className="h-5 w-5 text-warning shrink-0 mt-0.5" />
          <div className="space-y-2">
            <p id="blocked-title" className="text-sm font-semibold">Hand these over before deleting your account</p>
            <ul className="list-disc pl-4 space-y-1 text-sm text-muted-foreground">
              {blockers.map((line) => <li key={line}>{line}</li>)}
            </ul>
            <p className="text-sm text-muted-foreground">
              Manage owners and leads under <Link href="/settings" className="underline underline-offset-2">Settings</Link>, then try again.
            </p>
          </div>
        </div>
      )}

      {!hasPassword && needsReauth && (
        <Card>
          <CardHeader>
            <CardTitle className="text-sm flex items-center gap-2"><ShieldCheck className="h-4 w-4" />Confirm it&apos;s you</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            <p className="text-sm text-muted-foreground">
              Your account has no password, so deleting it requires a recent sign-in. Sign in again with your identity
              provider; you&apos;ll come back here to finish.
            </p>
            <SSOReauthButtons
              returnTo="/profile/delete"
              noProviderHint="No identity provider is linked to your account. Sign out and sign in again, then delete your account right away."
            />
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Confirm account deletion</CardTitle>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleDelete} className="space-y-4">
            {hasPassword ? (
              <>
                <div className="space-y-2">
                  <Label htmlFor="password">Password</Label>
                  <Input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Enter your password to confirm" aria-describedby="pw-help" autoComplete="current-password" />
                  <p id="pw-help" className="text-xs text-muted-foreground">Required to verify your identity.</p>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="confirm">Type <span className="font-mono font-semibold">DELETE</span> to confirm</Label>
                  <Input id="confirm" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder="DELETE" autoComplete="off" aria-describedby="confirm-help" />
                  <p id="confirm-help" className="sr-only">Type the word DELETE in uppercase to enable the delete button.</p>
                </div>
              </>
            ) : (
              <div className="space-y-2">
                {reauthenticated && (
                  <p className="text-sm text-success" role="status">Identity confirmed. You can delete your account now.</p>
                )}
                <Label htmlFor="confirm">Type your email address, <span className="font-mono font-semibold">{user.email}</span>, to confirm</Label>
                <Input id="confirm" type="email" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={user.email} autoComplete="off" aria-describedby="confirm-help" />
                <p id="confirm-help" className="text-xs text-muted-foreground">
                  You signed in with {user.sso_provider || "single sign-on"}, so there is no password to enter. If you haven&apos;t
                  signed in recently you&apos;ll be asked to sign in with your identity provider again.
                </p>
              </div>
            )}
            <Button
              type="submit"
              variant="destructive"
              disabled={deleting || !canSubmit}
              className="w-full"
              aria-busy={deleting}
            >
              {deleting ? "Deleting…" : "Delete My Account"}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
