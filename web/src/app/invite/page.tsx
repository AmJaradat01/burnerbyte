"use client";

import { useState, useEffect, useRef, useCallback } from "react";
import { useSearchParams, useRouter } from "next/navigation";
import Link from "next/link";
import { api, API_BASE } from "@/lib/api";
import { isEmailUnverified } from "@/lib/login-binding";
import { ResendVerification } from "@/components/resend-verification";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { toast } from "sonner";
import { TriangleExclamationPoint, CircleCheck, LoaderCircle, Users, CircleX } from "lucide-react";
import { Logo } from "@/components/logo";
import { ProviderIcon } from "@/components/provider-icon";
import { ssoStartUrl } from "@/lib/sso";

interface InviteTeamAssignment {
  team_id: string;
  team_role: string;
  team_name: string;
}

interface InvitePreview {
  email: string;
  org_name: string;
  org_role: string;
  allowed_auth: string[];
  team_assignments: InviteTeamAssignment[];
}

interface SSOStatusProvider { name: string; provider_type: string; label: string; enabled: boolean; }
interface SSOStatus { enabled: boolean; allow_registration: boolean; enforce_sso?: boolean; providers?: SSOStatusProvider[]; }

const REDIRECT_DELAY_MS = 3000;

function describePreviewError(err: unknown): string {
  const msg = (err instanceof Error ? err.message : "").toLowerCase();
  if (msg.includes("expired")) return "This invite has expired. Please ask the admin to send a new one.";
  if (msg.includes("accepted")) return "This invite has already been accepted.";
  return "This invite link is invalid or has expired.";
}

/** Check if a given auth method is allowed by the invite's allowed_auth list */
function isAuthAllowed(allowedAuth: string[] | undefined, method: string): boolean {
  if (!allowedAuth || allowedAuth.length === 0) return true;
  if (allowedAuth.includes("any")) return true;
  return allowedAuth.includes(method);
}

export default function InvitePage() {
  const params = useSearchParams();
  const router = useRouter();
  const token = params.get("token");
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.loading);
  const login = useAuthStore((s) => s.login);
  const register = useAuthStore((s) => s.register);
  const logout = useAuthStore((s) => s.logout);
  const { fetchOrgs } = useOrgStore();

  // Outcome of accepting the invite. Everything before that (loading, the
  // sign-in form, preview errors) is derived from the queries during render
  // rather than mirrored into state by effects.
  const [outcome, setOutcome] = useState<
    { kind: "accepted" } | { kind: "mismatch" } | { kind: "error"; message: string } | null
  >(null);
  const [mode, setMode] = useState<"login" | "register">("register");
  // After "Create account & join" the server answers the same way whether or
  // not the invited address already has an account (it does not reveal which),
  // so the page guides both cases: verify the new account, or sign in with the
  // existing one. The invite is accepted automatically once signed in.
  const [registrationPending, setRegistrationPending] = useState(false);
  const [unverified, setUnverified] = useState(false);
  const acceptingRef = useRef(false);

  // Form state
  const [password, setPassword] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [submitting, setSubmitting] = useState(false);

  // Fetch invite preview (public, no auth needed)
  const { data: preview, error: previewError, isLoading: previewLoading } = useQuery({
    queryKey: ["invite-preview", token],
    queryFn: () => api.get<InvitePreview>(`/invites/${encodeURIComponent(token ?? "")}/preview`),
    enabled: !!token,
    retry: false,
  });

  const { data: sso } = useQuery({
    queryKey: ["sso-status"],
    queryFn: () => api.get<SSOStatus>("/auth/sso-status"),
    staleTime: 60000,
  });

  const acceptInvite = useCallback(async () => {
    try {
      await api.post(`/invites/${encodeURIComponent(token ?? "")}/accept`);
      // Refresh orgs so the new membership is reflected in the sidebar
      await fetchOrgs();
      setOutcome({ kind: "accepted" });
      toast.success("Welcome to the organization!");
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Failed to accept invite";
      const lower = msg.toLowerCase();
      if (lower.includes("email mismatch") || lower.includes("different email")) {
        setOutcome({ kind: "mismatch" });
      } else if (lower.includes("expired")) {
        setOutcome({ kind: "error", message: "This invite has expired." });
      } else if (lower.includes("not found")) {
        setOutcome({ kind: "error", message: "This invite is no longer valid." });
      } else {
        setOutcome({ kind: "error", message: msg });
      }
    }
  }, [token, fetchOrgs]);

  // Signed in with a valid preview: accept automatically, once.
  const readyToAccept = !authLoading && !!token && !!user && !!preview && !previewError;
  useEffect(() => {
    if (!readyToAccept || acceptingRef.current) return;
    acceptingRef.current = true;
    void acceptInvite();
  }, [readyToAccept, acceptInvite]);

  let status: "loading" | "auth" | "accepting" | "accepted" | "mismatch" | "error";
  let errorMsg = "";
  if (outcome) {
    status = outcome.kind;
    if (outcome.kind === "error") errorMsg = outcome.message;
  } else if (!token) {
    status = "error";
    errorMsg = "No invite token found.";
  } else if (previewError) {
    status = "error";
    errorMsg = describePreviewError(previewError);
  } else if (authLoading || previewLoading || !preview) {
    status = "loading";
  } else {
    status = user ? "accepting" : "auth";
  }

  // Auto-redirect to dashboard after acceptance
  useEffect(() => {
    if (status !== "accepted") return;
    const timer = setTimeout(() => router.replace("/"), REDIRECT_DELAY_MS);
    return () => clearTimeout(timer);
  }, [status, router]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!preview) return;
    setSubmitting(true);
    try {
      if (mode === "register") {
        const result = await register(preview.email, password, displayName, token ?? undefined);
        if (result.verificationRequired) {
          setRegistrationPending(true);
          setMode("login");
          setPassword("");
          setSubmitting(false);
          return;
        }
      } else {
        await login(preview.email, password);
      }
      // After auth, the useEffect will detect user and auto-accept
    } catch (err) {
      if (mode === "login" && isEmailUnverified(err)) setUnverified(true);
      toast.error(err instanceof Error ? err.message : "Failed");
      setSubmitting(false);
    }
  };

  // Determine which auth options to show based on allowed_auth
  const allowedAuth = preview?.allowed_auth;
  const showAllAuth = !allowedAuth || allowedAuth.length === 0 || allowedAuth.includes("any");
  const showPasswordForm = showAllAuth || isAuthAllowed(allowedAuth, "password");

  const allSSOProviders = (sso?.providers ?? []).filter(p => p.enabled);
  // Filter SSO providers based on allowed_auth
  const visibleSSOProviders = showAllAuth
    ? allSSOProviders
    : allSSOProviders.filter(p => isAuthAllowed(allowedAuth, `sso:${p.name}`));

  const ssoEnabled = sso?.enabled ?? false;
  const showSSO = ssoEnabled && visibleSSOProviders.length > 0;
  const enforceSSO = sso?.enforce_sso ?? false;

  const handleSSO = (providerName: string) => {
    // Store token in sessionStorage so we can accept after SSO callback
    if (token) sessionStorage.setItem("pending_invite_token", token);
    window.location.assign(ssoStartUrl(API_BASE, providerName));
  };

  // Check for pending invite after SSO callback
  useEffect(() => {
    if (user && !token) {
      const pending = sessionStorage.getItem("pending_invite_token");
      if (pending) {
        sessionStorage.removeItem("pending_invite_token");
        router.replace(`/invite?token=${encodeURIComponent(pending)}`);
      }
    }
  }, [user, token, router]);

  // Team assignments from preview
  const teamAssignments = preview?.team_assignments ?? [];

  // Loading
  if (status === "loading" || authLoading) {
    return <CenteredCard><LoaderCircle className="h-6 w-6 animate-spin text-muted-foreground mx-auto" /></CenteredCard>;
  }

  // Error
  if (status === "error") {
    return (
      <CenteredCard>
        <CardHeader className="items-center text-center">
          <div className="mb-1 flex h-12 w-12 items-center justify-center rounded-full bg-destructive/10" aria-hidden="true">
            <CircleX className="h-6 w-6 text-destructive" />
          </div>
          <CardTitle>Invite failed</CardTitle>
          <CardDescription>{errorMsg || "This invite link is invalid or has expired."}</CardDescription>
        </CardHeader>
        <CardFooter className="justify-center">
          <Link href="/" className="text-sm text-primary hover:underline">Go to dashboard</Link>
        </CardFooter>
      </CenteredCard>
    );
  }

  // Email mismatch — logged in as wrong account
  if (status === "mismatch") {
    // Sign out, then come straight back to this invite to sign in with the
    // invited address (logout ends with a full page load).
    const handleLogoutAndRetry = () =>
      logout({ redirectTo: `/invite?token=${encodeURIComponent(token ?? "")}` });
    return (
      <CenteredCard>
        <CardHeader className="text-center">
          <CardTitle>Wrong account</CardTitle>
          <CardDescription>
            This invite was sent to <strong className="font-mono">{preview?.email}</strong>, but you&apos;re signed in as <strong className="font-mono">{user?.email}</strong>.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex items-start gap-2 rounded-lg border border-warning/20 bg-warning/10 px-3 py-2.5 text-sm text-warning">
            <TriangleExclamationPoint className="h-4 w-4 mt-0.5 shrink-0" />
            <span>You must be signed in with the invited email address to accept this invite.</span>
          </div>
          <Button className="w-full" onClick={handleLogoutAndRetry}>
            Sign out &amp; try again
          </Button>
          <Link href="/" className="block text-center text-sm text-muted-foreground hover:underline">
            Go to dashboard instead
          </Link>
        </CardContent>
      </CenteredCard>
    );
  }

  // Accepting (logged in, auto-accepting)
  if (status === "accepting") {
    return (
      <CenteredCard>
        <CardHeader className="items-center text-center">
          <div className="mb-1 flex h-12 w-12 items-center justify-center rounded-full bg-muted" aria-hidden="true">
            <LoaderCircle className="h-6 w-6 animate-spin text-muted-foreground" />
          </div>
          <CardTitle>Joining organization…</CardTitle>
          <CardDescription>Adding you to {preview?.org_name ?? "the organization"}.</CardDescription>
        </CardHeader>
      </CenteredCard>
    );
  }

  // Accepted — auto-redirects after REDIRECT_DELAY_MS
  if (status === "accepted") {
    return (
      <CenteredCard>
        <CardHeader className="items-center text-center">
          <div className="mb-1 flex h-12 w-12 items-center justify-center rounded-full bg-success/10" aria-hidden="true">
            <CircleCheck className="h-6 w-6 text-success" />
          </div>
          <CardTitle>Welcome to {preview?.org_name}!</CardTitle>
          <CardDescription>You&apos;ve joined as {preview?.org_role}. Redirecting to dashboard…</CardDescription>
        </CardHeader>
        <CardFooter className="justify-center">
          <Link href="/" className="text-sm text-primary hover:underline font-medium">Go to dashboard →</Link>
        </CardFooter>
      </CenteredCard>
    );
  }

  // Auth form
  const allowReg = sso?.allow_registration ?? true;

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <Card className="w-full max-w-md">
        <CardHeader className="text-center">
          <div className="mb-2"><Logo /></div>
          <CardTitle>Join {preview?.org_name}</CardTitle>
          <CardDescription>
            You&apos;ve been invited as <strong>{preview?.org_role}</strong>
          </CardDescription>
          <p className="text-sm font-mono text-muted-foreground mt-1">{preview?.email}</p>
        </CardHeader>

        <CardContent className="space-y-4">
          {/* Team assignments info */}
          {teamAssignments.length > 0 && (
            <div className="rounded-lg border p-3 space-y-2">
              <div className="flex items-center gap-2 text-sm font-medium">
                <Users className="h-4 w-4 text-muted-foreground" />
                <span>Team assignments</span>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {teamAssignments.map((ta) => (
                  <Badge key={ta.team_id} variant="outline" className="text-xs text-primary border-primary/20">
                    {ta.team_name} · {ta.team_role}
                  </Badge>
                ))}
              </div>
            </div>
          )}

          {/* Password form — shown when allowed_auth permits password or when showing all */}
          {registrationPending && (
            <div role="status" className="rounded-lg border p-3 space-y-2 text-sm">
              <p className="font-medium">Check your inbox at {preview?.email}</p>
              <p className="text-muted-foreground">
                If this is a new account, open the verification link we sent, then sign in below to join.
                If you already have an account with this address, just sign in below with your existing
                password (or <Link href="/forgot-password" className="text-primary hover:underline">reset it</Link>);
                the invite is accepted as soon as you are signed in.
              </p>
              {preview?.email && <ResendVerification email={preview.email} />}
            </div>
          )}

          {unverified && !registrationPending && preview?.email && (
            <div className="rounded-lg border p-3 space-y-2 text-sm">
              <p>Verify your email address first, then sign in to join.</p>
              <ResendVerification email={preview.email} />
            </div>
          )}

          {showPasswordForm && !enforceSSO && (
            <form onSubmit={handleSubmit} className="space-y-3">
              <div className="space-y-1.5">
                <Label htmlFor="invite-email" className="text-xs">Email</Label>
                <Input id="invite-email" value={preview?.email ?? ""} disabled className="bg-muted font-mono text-sm" />
              </div>

              {mode === "register" && (
                <div className="space-y-1.5">
                  <Label htmlFor="invite-name" className="text-xs">Display name</Label>
                  <Input id="invite-name" value={displayName} onChange={(e) => setDisplayName(e.target.value)} required autoComplete="name" placeholder="Your full name" />
                </div>
              )}

              <div className="space-y-1.5">
                <Label htmlFor="invite-password" className="text-xs">Password</Label>
                <Input id="invite-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} required
                  autoComplete={mode === "register" ? "new-password" : "current-password"}
                  placeholder={mode === "register" ? "Create a password" : "Enter your password"} />
              </div>

              <Button type="submit" className="w-full" disabled={submitting}>
                {submitting ? <LoaderCircle className="h-4 w-4 animate-spin mr-2" /> : null}
                {mode === "register" ? "Create account & join" : "Sign in & join"}
              </Button>

              {mode === "register" ? (
                <p className="text-center text-xs text-muted-foreground">
                  Already have an account?{" "}
                  <button type="button" onClick={() => setMode("login")} className="text-primary hover:underline font-medium">Sign in instead</button>
                </p>
              ) : (
                allowReg && (
                  <p className="text-center text-xs text-muted-foreground">
                    Don&apos;t have an account?{" "}
                    <button type="button" onClick={() => setMode("register")} className="text-primary hover:underline font-medium">Create one</button>
                  </p>
                )
              )}
            </form>
          )}

          {showSSO && (
            <>
              {showPasswordForm && !enforceSSO && (
                <div className="relative">
                  <Separator />
                  <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 bg-card px-2 text-xs text-muted-foreground">or</span>
                </div>
              )}
              {visibleSSOProviders.map((provider) => (
                <Button
                  key={provider.name}
                  className="w-full gap-2"
                  variant={enforceSSO || !showPasswordForm ? "default" : "outline"}
                  onClick={() => handleSSO(provider.name)}
                >
                  {<ProviderIcon providerType={provider.provider_type} />} Continue with {provider.label ?? provider.name}
                </Button>
              ))}
            </>
          )}

          {/* If neither password nor SSO is available, show a message */}
          {!showPasswordForm && !showSSO && (
            <div className="text-center text-sm text-muted-foreground py-4">
              <p>No authentication methods are currently available for this invite.</p>
              <p className="mt-1">Please contact the administrator.</p>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

function CenteredCard({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <Card className="w-full max-w-md">{children}</Card>
    </div>
  );
}
