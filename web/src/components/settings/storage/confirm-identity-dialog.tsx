"use client";

import { useState, type ReactNode } from "react";
import { LoaderCircle, ShieldCheck } from "lucide-react";
import { isSessionRevokedReauth } from "@/lib/api";
import { isReauthRequired, userHasPassword } from "@/lib/reauth";
import { storageErrorMessage } from "@/lib/storage-providers";
import { useAuthStore } from "@/stores/auth-store";
import { SSOReauthButtons } from "@/components/sso-reauth";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import type { Confirmation } from "@/hooks/use-storage-providers";
import { rememberPendingStorageAction, type PendingStorageAction } from "./pending-action";

export interface ConfirmPhrase {
  /** What to type, as shown in the label ("the provider's name"). */
  what: string;
  value: string;
  /** Compare ignoring case (email addresses). */
  fold?: boolean;
}

export function phraseMatches(typed: string, p: ConfirmPhrase): boolean {
  const a = typed.trim();
  const b = p.value.trim();
  if (!b) return false;
  return p.fold ? a.toLowerCase() === b.toLowerCase() : a === b;
}

/**
 * Confirms a storage change: the name (or email) typed back where the change
 * is destructive or switches something, then the caller's password, as the
 * server requires. Accounts without a password confirm with a recent sign-in
 * and are offered their identity provider when the server asks for a fresh
 * one; it brings them back to the storage settings with the action noted.
 *
 * `onConfirm` sends the request; what it throws is shown here (announced),
 * and `renderError` may add detail such as the failed test's steps. The
 * dialog traps focus while open and returns it on close (Radix).
 */
export function ConfirmIdentityDialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  phrase,
  actionLabel,
  pendingLabel,
  destructive,
  blocked,
  pendingAction,
  onConfirm,
  renderError,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: ReactNode;
  children?: ReactNode;
  phrase?: ConfirmPhrase | null;
  actionLabel: string;
  pendingLabel: string;
  destructive?: boolean;
  /** Why the action cannot run at all; replaces the confirmation. */
  blocked?: ReactNode;
  pendingAction: PendingStorageAction;
  onConfirm: (c: Confirmation) => Promise<void>;
  renderError?: (err: unknown) => ReactNode;
}) {
  const user = useAuthStore((s) => s.user);
  const hasPassword = userHasPassword(user);
  const [typed, setTyped] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [detail, setDetail] = useState<ReactNode>(null);
  const [needsReauth, setNeedsReauth] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const reset = () => {
    setTyped("");
    setPassword("");
    setError(null);
    setDetail(null);
    setNeedsReauth(false);
  };

  const typedOK = !phrase || phraseMatches(typed, phrase);
  const phraseNeeded = phrase !== undefined;
  const ready = !blocked && (phraseNeeded ? !!phrase && typedOK : true) && (!hasPassword || password !== "") && !submitting;

  const submit = async () => {
    if (!ready) return;
    setSubmitting(true);
    setError(null);
    setDetail(null);
    try {
      await onConfirm({ password: hasPassword ? password : "", ...(phrase ? { confirm: typed.trim() } : {}) });
      reset();
    } catch (err) {
      if (isSessionRevokedReauth(err)) {
        // Signed out for repeated wrong passwords; the sign-in page explains.
        onOpenChange(false);
        return;
      }
      if (isReauthRequired(err)) {
        setNeedsReauth(true);
        rememberPendingStorageAction(pendingAction);
      }
      setPassword("");
      setError(storageErrorMessage(err));
      setDetail(renderError?.(err) ?? null);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (submitting) return; onOpenChange(v); if (!v) reset(); }}>
      <DialogContent className="sm:max-w-lg max-h-[92vh] overflow-y-auto [&>*]:min-w-0">
        <DialogHeader>
          <DialogTitle className={destructive ? "pr-6 text-destructive" : "pr-6"}>{title}</DialogTitle>
          <DialogDescription asChild>
            <div className="space-y-2 text-sm text-muted-foreground">{description}</div>
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          {children}
          {blocked ? (
            <div className="rounded-lg border border-warning/30 bg-warning/5 p-3 text-sm" role="status">{blocked}</div>
          ) : (
            <>
              {phrase && (
                <div className="space-y-1.5">
                  <Label htmlFor="storage-confirm-phrase" className="block leading-snug">
                    Type {phrase.what} <span className="font-mono font-semibold break-all">{phrase.value}</span> to confirm
                  </Label>
                  <Input
                    id="storage-confirm-phrase"
                    value={typed}
                    onChange={(e) => setTyped(e.target.value)}
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={typed !== "" && !typedOK}
                    aria-describedby={typed !== "" && !typedOK ? "storage-confirm-phrase-hint" : undefined}
                  />
                  {typed !== "" && !typedOK && (
                    <p id="storage-confirm-phrase-hint" className="text-xs text-muted-foreground">
                      {phrase.fold ? "Does not match yet." : "Does not match yet; it is case-sensitive."}
                    </p>
                  )}
                </div>
              )}
              {hasPassword ? (
                <div className="space-y-1.5">
                  <Label htmlFor="storage-confirm-password">Your password</Label>
                  <Input
                    id="storage-confirm-password"
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    autoComplete="current-password"
                    autoFocus={!phrase}
                  />
                  <p className="text-xs text-muted-foreground">Storage changes ask for your password again. Repeated wrong passwords sign this session out.</p>
                </div>
              ) : (
                <p className="rounded-md bg-muted p-2 text-xs text-muted-foreground">
                  Your account has no password. If you have not signed in recently, you will be asked to sign in with your identity provider again.
                </p>
              )}
              {!hasPassword && needsReauth && (
                <div className="space-y-2 rounded-md border p-3">
                  <p className="flex items-center gap-2 text-sm font-medium"><ShieldCheck className="h-4 w-4" aria-hidden="true" /> Confirm it&apos;s you</p>
                  <SSOReauthButtons
                    returnTo="/settings?section=storage"
                    noProviderHint="No identity provider is linked to your account. Sign out and sign in again, then repeat the change right away."
                  />
                </div>
              )}
            </>
          )}
          {error && (
            <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">
              {error}
            </div>
          )}
          {detail}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => { onOpenChange(false); reset(); }} disabled={submitting}>
              {blocked ? "Close" : "Cancel"}
            </Button>
            {!blocked && (
              <Button type="submit" variant={destructive ? "destructive" : "default"} disabled={!ready} className="gap-1.5">
                {submitting && <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" />}
                {submitting ? pendingLabel : actionLabel}
              </Button>
            )}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
