"use client";

import { useState, useEffect } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { useAuthStore } from "@/stores/auth-store";
import { api, API_BASE, setAccessToken, setSessionHint, tryGetStatus } from "@/lib/api";
import { ssoStartUrl } from "@/lib/sso";
import { isEmailUnverified, isLoginBindingMismatch, LOGIN_HANDOFF_FAILED } from "@/lib/login-binding";
import { ResendVerification } from "@/components/resend-verification";
import { safeRedirect } from "@/lib/safe-redirect";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Separator } from "@/components/ui/separator";
import { toast } from "sonner";
import { Eye, EyeOff, LoaderCircle } from "lucide-react";
import { AuthShell } from "@/components/layout/auth-shell";
import { ProviderIcon } from "@/components/provider-icon";
import { SessionConflictDialog } from "@/components/session-conflict-dialog";
import type { Session } from "@/types";

interface SSOStatusProvider {
  name: string;
  provider_type: string;
  label: string;
  enabled: boolean;
}

interface SSOStatus {
  enabled: boolean;
  allow_registration: boolean;
  providers?: SSOStatusProvider[];
}

export default function LoginPage() {
  const [email, setEmail] = useState("");
  const [emailError, setEmailError] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [loading, setLoading] = useState(false);
  const [ssoLoading, setSsoLoading] = useState<string | null>(null);
  // Set when the server refused the sign-in because the address is not
  // verified yet: offers to send the link again.
  const [unverifiedEmail, setUnverifiedEmail] = useState<string | null>(null);
  const login = useAuthStore((s) => s.login);
  const fetchMe = useAuthStore((s) => s.fetchMe);
  const sessionConflict = useAuthStore((s) => s.sessionConflict);
  const clearSessionConflict = useAuthStore((s) => s.clearSessionConflict);
  const signedOutNotice = useAuthStore((s) => s.signedOutNotice);
  const router = useRouter();
  const searchParams = useSearchParams();

  const { data: sso } = useQuery({
    queryKey: ["sso-status"],
    queryFn: () => api.get<SSOStatus>("/auth/sso-status"),
    staleTime: 60000,
  });
  // The public demo inbox (/try), offered here only while demo mode is on.
  const { data: demoEnabled } = useQuery({
    queryKey: ["demo-status"],
    queryFn: tryGetStatus,
    staleTime: 60_000,
  });

  useEffect(() => {
    // Handle SSO code exchange (new secure flow)
    const ssoCode = searchParams.get("sso_code");
    if (ssoCode) {
      window.history.replaceState(null, "", window.location.pathname);
      api.post<{ access_token: string; user_id: string }>("/auth/sso/exchange", { code: ssoCode, use_cookie: true })
        .then((res) => {
          setAccessToken(res.access_token);
          setSessionHint(true);
          const pendingInvite = sessionStorage.getItem("pending_invite_token");
          if (pendingInvite) {
            sessionStorage.removeItem("pending_invite_token");
            fetchMe().then(() => router.replace(`/invite?token=${encodeURIComponent(pendingInvite)}`));
            return;
          }
          const redirect = safeRedirect(searchParams.get("redirect"));
          fetchMe().then(() => router.replace(redirect));
        })
        .catch(() => {
          // The code is single-use, short-lived and only redeemable by the
          // browser that went through the identity provider.
          toast.error("SSO sign-in failed", { description: LOGIN_HANDOFF_FAILED, duration: 10000 });
        });
      return;
    }

    const hash = window.location.hash;
    if (!hash) return;
    const params = new URLSearchParams(hash.substring(1));
    const error = params.get("error");
    if (error) {
      // Backend redirects SSO failures here as #error=<message>. Some messages
      // are actionable (e.g. "link from your profile"), so give them room and time.
      toast.error("Sign-in failed", { description: error, duration: 8000 });
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
      return;
    }
    // Handle SSO session conflict redirect
    const sessionConflict = params.get("session_conflict");
    const ssoConflictToken = params.get("pending_token");
    if (sessionConflict === "true" && ssoConflictToken) {
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
      // Fetch sessions for this pending token
      api.get<{ sessions: Session[]; limit: number }>("/auth/login/pending-sessions", { token: ssoConflictToken })
        .then((res) => {
          useAuthStore.setState({
            sessionConflict: {
              pendingToken: ssoConflictToken,
              sessions: res.sessions,
              limit: res.limit,
            },
          });
        })
        .catch((err) => {
          if (isLoginBindingMismatch(err)) {
            toast.error(LOGIN_HANDOFF_FAILED, { duration: 10000 });
            return;
          }
          toast.error("Session conflict expired. Please try again.");
        });
      return;
    }
  }, [searchParams, fetchMe, router]);

  const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

  const validateEmail = () => {
    if (email && !emailRegex.test(email)) {
      setEmailError("Please enter a valid email address");
    } else {
      setEmailError("");
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setUnverifiedEmail(null);
    try {
      await login(email, password);
      // If sessionConflict was set (409), the dialog will handle it — don't navigate
      const conflict = useAuthStore.getState().sessionConflict;
      if (conflict) {
        return;
      }
      const redirect = safeRedirect(searchParams.get("redirect"));
      router.push(redirect);
    } catch (err) {
      if (isEmailUnverified(err)) setUnverifiedEmail(email.trim());
      toast.error(err instanceof Error ? err.message : "Login failed");
    } finally {
      setLoading(false);
    }
  };

  const handleConflictResolved = async () => {
    clearSessionConflict();
    await fetchMe();
    const redirect = safeRedirect(searchParams.get("redirect"));
    router.push(redirect);
  };

  const handleConflictClose = () => {
    clearSessionConflict();
    // Email and password fields are preserved since we don't clear them
  };

  const ssoEnabled = sso?.enabled ?? false;
  // enforce_sso is not consulted here: it describes the signed-in caller's
  // organizations, and a visitor on this page has none yet. When an org
  // enforces SSO the server refuses the password sign-in with a message
  // saying so.
  const ssoProviders = (sso?.providers ?? []).filter((p) => p.enabled);

  return (
    <AuthShell>
      <Card className="w-full">
          <CardHeader className="text-center pb-2">
            <CardTitle className="text-xl font-bold tracking-tight">Sign in</CardTitle>
            <CardDescription className="text-sm">
              Enter your credentials to continue
            </CardDescription>
          </CardHeader>

          {signedOutNotice && (
            <CardContent className="pb-0">
              <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/5 p-3 text-sm">
                {signedOutNotice}
              </div>
            </CardContent>
          )}

          {ssoEnabled && ssoProviders.length > 0 && (
            <CardContent className="pb-0">
              <div className="space-y-2">
                {ssoProviders.map((p) => (
                  <a key={p.name} href={ssoStartUrl(API_BASE, p.name)} onClick={() => setSsoLoading(p.name)}>
                    <Button variant="outline" className="w-full gap-2 mb-1" type="button" disabled={ssoLoading === p.name}>
                      {ssoLoading === p.name ? <LoaderCircle className="h-4 w-4 animate-spin" /> : <ProviderIcon providerType={p.provider_type} />}
                      {ssoLoading === p.name ? `Redirecting to ${p.label}…` : `Sign in with ${p.label}`}
                    </Button>
                  </a>
                ))}
              </div>
            </CardContent>
          )}

          <>
              {ssoEnabled && (
                <div className="relative px-6 py-3">
                  <Separator />
                  <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 bg-card px-3 text-xs uppercase text-muted-foreground">
                    or
                  </span>
                </div>
              )}
              <form onSubmit={handleSubmit}>
                <CardContent className="space-y-4">
                  <div className="space-y-1.5">
                    <Label htmlFor="email">Email</Label>
                    <Input
                      id="email"
                      type="email"
                      required
                      value={email}
                      onChange={(e) => { setEmail(e.target.value); if (emailError) setEmailError(""); }}
                      onBlur={validateEmail}
                      autoComplete="email"
                      placeholder="you@example.com"
                      className={emailError ? "border-destructive focus-visible:ring-destructive" : ""}
                    />
                    {emailError && <p className="text-xs text-destructive">{emailError}</p>}
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="password">Password</Label>
                    <div className="relative">
                      <Input
                        id="password"
                        type={showPassword ? "text" : "password"}
                        required
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                        autoComplete="current-password"
                        placeholder="••••••••"
                        className="pr-10"
                      />
                      <button
                        type="button"
                        onClick={() => setShowPassword(!showPassword)}
                        className="absolute right-1.5 top-1/2 -translate-y-1/2 flex h-7 w-7 items-center justify-center rounded text-muted-foreground hover:text-foreground transition-colors duration-150"
                        aria-label={showPassword ? "Hide password" : "Show password"}
                      >
                        {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                      </button>
                    </div>
                  </div>
                  <Button type="submit" className="w-full h-11 font-semibold" disabled={loading}>
                    {loading ? "Signing in…" : "Sign in"}
                  </Button>
                  {unverifiedEmail && (
                    <div className="rounded-md border p-3 text-sm space-y-2">
                      <p>Your email address hasn&apos;t been verified yet. Open the link we emailed you, or get a new one.</p>
                      <ResendVerification email={unverifiedEmail} />
                    </div>
                  )}
                </CardContent>
                <CardFooter className="flex justify-between text-sm">
                  <Link href="/forgot-password" className="inline-block py-1 text-muted-foreground hover:text-foreground transition-colors duration-150 text-xs">Forgot password?</Link>
                  {(sso?.allow_registration ?? true) && (
                    <Link href="/register" className="inline-block py-1 text-muted-foreground hover:text-foreground transition-colors duration-150 text-xs">Create account</Link>
                  )}
                </CardFooter>
              </form>
          </>

        </Card>

      {demoEnabled && (
        <p className="mt-6 text-center text-sm text-muted-foreground">
          Just looking?{" "}
          <Link href="/try" className="font-medium text-foreground underline-offset-4 hover:underline">
            Try the live demo inbox
          </Link>
        </p>
      )}

      {sessionConflict && (
        <SessionConflictDialog
          open={!!sessionConflict}
          onClose={handleConflictClose}
          pendingToken={sessionConflict.pendingToken}
          sessions={sessionConflict.sessions}
          limit={sessionConflict.limit}
          onResolved={handleConflictResolved}
        />
      )}
    </AuthShell>
  );
}
