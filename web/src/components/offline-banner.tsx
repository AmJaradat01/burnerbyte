"use client";

import { LoaderCircle } from "lucide-react";
import { useOnline } from "@/hooks/use-online";
import { useAuthStore } from "@/stores/auth-store";

export function OfflineBanner() {
  const online = useOnline();
  const reconnecting = useAuthStore((s) => s.reconnecting);

  if (!online) {
    return (
      <div
        className="fixed top-0 inset-x-0 z-[100] bg-destructive text-destructive-foreground text-center text-sm py-2"
        role="alert"
      >
        You are offline. Some features may be unavailable.
      </div>
    );
  }

  // The session could not be confirmed because the server did not answer
  // (rate limited, restarting, unreachable). The user stays signed in while
  // the app retries in the background.
  if (reconnecting) {
    return (
      <div
        className="fixed top-0 inset-x-0 z-[100] flex items-center justify-center gap-2 border-b border-warning/30 bg-warning-tint text-warning-foreground text-sm py-2"
        role="status"
      >
        <LoaderCircle className="h-4 w-4 text-warning motion-safe:animate-spin" aria-hidden="true" />
        Reconnecting to the server… You are still signed in.
      </div>
    );
  }

  return null;
}
