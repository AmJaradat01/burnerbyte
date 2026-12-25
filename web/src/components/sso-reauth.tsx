"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { LoaderCircle } from "lucide-react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { Button } from "@/components/ui/button";
import { startSSOReauth, type ReauthReturnPath } from "@/lib/reauth";

interface SSOIdentity { provider: string; email: string }
interface SSOStatusProvider { name: string; label: string; enabled: boolean }

/**
 * One "Sign in again with …" button per identity provider linked to the
 * signed-in account. Accounts without a password use it to prove a recent
 * sign-in before an irreversible action; the provider sends the browser back
 * to returnTo.
 */
export function SSOReauthButtons({ returnTo, noProviderHint }: { returnTo: ReauthReturnPath; noProviderHint: string }) {
  const user = useAuthStore((s) => s.user);
  const [redirecting, setRedirecting] = useState<string | null>(null);

  const { data: identities, isLoading } = useQuery({
    queryKey: ["sso-identities"],
    queryFn: () => api.get<SSOIdentity[]>("/auth/me/sso"),
    enabled: !!user,
  });
  const { data: ssoStatus } = useQuery({
    queryKey: ["sso-status", user?.id],
    queryFn: () => api.get<{ providers?: SSOStatusProvider[] }>("/auth/sso-status"),
    enabled: !!user,
    staleTime: 60000,
  });

  const labelFor = (provider: string) =>
    ssoStatus?.providers?.find((p) => p.name === provider)?.label ?? provider;
  const linkedProviders = Array.from(new Set((identities ?? []).map((i) => i.provider)));

  const start = async (provider: string) => {
    setRedirecting(provider);
    try {
      await startSSOReauth(provider, returnTo);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Couldn't start re-authentication");
      setRedirecting(null);
    }
  };

  if (isLoading) return <LoaderCircle className="h-4 w-4 animate-spin text-muted-foreground" aria-label="Loading identity providers" />;
  if (linkedProviders.length === 0) return <p className="text-sm text-muted-foreground">{noProviderHint}</p>;
  return (
    <>
      {linkedProviders.map((p) => (
        <Button key={p} type="button" variant="outline" className="w-full gap-2" onClick={() => start(p)} disabled={redirecting !== null}>
          {redirecting === p && <LoaderCircle className="h-4 w-4 animate-spin" />}
          Sign in again with {labelFor(p)}
        </Button>
      ))}
    </>
  );
}
