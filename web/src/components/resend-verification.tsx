"use client";

import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ApiError } from "@/lib/api";
import { resendVerification } from "@/stores/auth-store";

/** Seconds the button stays disabled after a send. The server keeps its own
 *  per-address cooldown and rate limit; this just stops double clicks. */
const CLIENT_COOLDOWN_S = 60;

/**
 * "Send the verification link again". The server answers the same way
 * whether or not the address has an account, so the confirmation shown here
 * never reveals that either. With `email` the address is fixed (the user just
 * typed it); without, the user enters it.
 */
export function ResendVerification({ email, className }: { email?: string; className?: string }) {
  const [address, setAddress] = useState(email ?? "");
  const [sending, setSending] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [cooldown, setCooldown] = useState(0);

  useEffect(() => {
    if (cooldown <= 0) return;
    const t = setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => clearTimeout(t);
  }, [cooldown]);

  const target = (email ?? address).trim();

  const send = async () => {
    if (!target) return;
    setSending(true);
    setError(null);
    try {
      setMessage(await resendVerification(target));
      setCooldown(CLIENT_COOLDOWN_S);
    } catch (err) {
      setError(
        err instanceof ApiError && err.status === 429
          ? "Too many requests. Please wait a few minutes and try again."
          : "Couldn't send the link right now. Please try again shortly.",
      );
    } finally {
      setSending(false);
    }
  };

  return (
    <div className={className}>
      {email === undefined && (
        <div className="space-y-1.5 mb-2">
          <Label htmlFor="resend-email">Email</Label>
          <Input
            id="resend-email"
            type="email"
            autoComplete="email"
            value={address}
            onChange={(e) => setAddress(e.target.value)}
            placeholder="you@example.com"
          />
        </div>
      )}
      <Button type="button" variant="outline" className="w-full" onClick={send} disabled={sending || cooldown > 0 || !target}>
        {sending ? "Sending…" : cooldown > 0 ? `Send again in ${cooldown}s` : "Resend verification email"}
      </Button>
      {message && <p role="status" className="mt-2 text-xs text-muted-foreground">{message}</p>}
      {error && <p role="alert" className="mt-2 text-xs text-destructive">{error}</p>}
    </div>
  );
}
