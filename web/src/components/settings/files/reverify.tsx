"use client";

import { useCallback, useState } from "react";
import { ShieldCheck } from "lucide-react";
import { isSessionRevokedReauth } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { isReauthRequired, userHasPassword } from "@/lib/reauth";
import { useAuthStore } from "@/stores/auth-store";
import { SSOReauthButtons } from "@/components/sso-reauth";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

/**
 * Re-verification for a move action, as for the other storage changes:
 * accounts with a password type it; accounts without one need a recent
 * sign-in and are offered a fresh one with their identity provider when the
 * server asks (403 reauth_required). The provider sends the browser back to
 * this section, which says so.
 */
export function useReverify(reauthenticated: boolean) {
  const user = useAuthStore((s) => s.user);
  const hasPassword = userHasPassword(user);
  const [password, setPassword] = useState("");
  const [needsReauth, setNeedsReauth] = useState(false);

  const reset = useCallback(() => {
    setPassword("");
    setNeedsReauth(false);
  }, []);

  /** The message to show for a failed request, or null when the dialog should just close. */
  const failure = useCallback((err: unknown, fallback: string): string | null => {
    if (isSessionRevokedReauth(err)) return null;
    if (isReauthRequired(err)) {
      setNeedsReauth(true);
      return "For your security, sign in with your identity provider again, then repeat this.";
    }
    return errorMessage(err, fallback);
  }, []);

  return {
    hasPassword,
    password: hasPassword ? password : "",
    setPassword,
    ready: !hasPassword || password.length > 0,
    reset,
    failure,
    fields: (idPrefix: string) => (
      <ReverifyFields
        idPrefix={idPrefix}
        hasPassword={hasPassword}
        password={password}
        onPassword={setPassword}
        needsReauth={needsReauth}
        reauthenticated={reauthenticated}
      />
    ),
  };
}

function ReverifyFields({ idPrefix, hasPassword, password, onPassword, needsReauth, reauthenticated }: {
  idPrefix: string;
  hasPassword: boolean;
  password: string;
  onPassword: (v: string) => void;
  needsReauth: boolean;
  reauthenticated: boolean;
}) {
  if (hasPassword) {
    return (
      <div className="space-y-2">
        <Label htmlFor={`${idPrefix}-password`}>Your password</Label>
        <Input
          id={`${idPrefix}-password`}
          type="password"
          value={password}
          onChange={(e) => onPassword(e.target.value)}
          autoComplete="current-password"
          placeholder="Confirm it's you"
        />
      </div>
    );
  }
  return (
    <div className="space-y-2">
      {reauthenticated && !needsReauth ? (
        <p className="rounded-md bg-muted p-2 text-xs text-success" role="status">Identity confirmed. You can go ahead.</p>
      ) : (
        <p className="rounded-md bg-muted p-2 text-xs text-muted-foreground">
          Your account has no password. If you haven&apos;t signed in recently you&apos;ll be asked to sign in with your identity provider again.
        </p>
      )}
      {needsReauth && (
        <div className="space-y-2 rounded-md border p-3">
          <p className="flex items-center gap-2 text-sm font-medium"><ShieldCheck className="h-4 w-4" aria-hidden="true" /> Confirm it&apos;s you</p>
          <SSOReauthButtons
            returnTo="/settings?section=files"
            noProviderHint="No identity provider is linked to your account. Sign out and sign in again, then repeat this right away."
          />
        </div>
      )}
    </div>
  );
}
