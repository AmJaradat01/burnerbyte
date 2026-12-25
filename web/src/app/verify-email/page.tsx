"use client";

import { useEffect, useState } from "react";
import { useSearchParams, useRouter } from "next/navigation";
import Link from "next/link";
import { api } from "@/lib/api";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { ResendVerification } from "@/components/resend-verification";
import { LoaderCircle, CircleCheck, CircleX } from "lucide-react";
import { AuthShell } from "@/components/layout/auth-shell";
import { useAuthStore } from "@/stores/auth-store";

export default function VerifyEmailPage() {
  const params = useSearchParams();
  const router = useRouter();
  const token = params.get("token");
  // Registration signs the account in, so the link is often opened signed in.
  const signedIn = useAuthStore((s) => !!s.user);
  const [status, setStatus] = useState<"loading" | "success" | "error">(() => token ? "loading" : "error");

  useEffect(() => {
    if (!token) return;
    api.get(`/auth/verify-email/${encodeURIComponent(token)}`)
      .then(() => setStatus("success"))
      .catch(() => setStatus("error"));
  }, [token]);

  useEffect(() => {
    if (status !== "success") return;
    const timer = setTimeout(() => router.replace(signedIn ? "/" : "/login"), 3000);
    return () => clearTimeout(timer);
  }, [status, router, signedIn]);

  return (
    <AuthShell>
      <Card className="w-full">
          <CardHeader className="items-center text-center">
            <div
              className={`mb-1 flex h-12 w-12 items-center justify-center rounded-full ${
                status === "success" ? "bg-success/10" : status === "error" ? "bg-destructive/10" : "bg-muted"
              }`}
              aria-hidden="true"
            >
              {status === "loading" && <LoaderCircle className="h-6 w-6 text-muted-foreground animate-spin" />}
              {status === "success" && <CircleCheck className="h-6 w-6 text-success" />}
              {status === "error" && <CircleX className="h-6 w-6 text-destructive" />}
            </div>
            <CardTitle>{status === "loading" ? "Verifying…" : status === "success" ? "Email verified" : "Verification failed"}</CardTitle>
            <CardDescription>
              {status === "loading" && "Confirming your verification link."}
              {status === "success" && (signedIn ? "Your email has been verified. Redirecting…" : "Your email has been verified. Redirecting to sign in…")}
              {status === "error" && "The verification link is invalid or expired."}
            </CardDescription>
          </CardHeader>
          {status === "error" && (
            <CardContent className="space-y-2">
              <p className="text-sm text-muted-foreground text-center">
                Verification links expire after a while. Enter your email to get a fresh one.
              </p>
              <ResendVerification />
            </CardContent>
          )}
          <CardFooter className="justify-center">
            <Link href="/login" className="text-sm text-muted-foreground hover:underline transition-colors duration-150">Go to sign in</Link>
          </CardFooter>
        </Card>
    </AuthShell>
  );
}
