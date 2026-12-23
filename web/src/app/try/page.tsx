"use client";

import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { tryGetStatus } from "@/lib/api";
import { TryInbox } from "@/components/landing/try-inbox";
import { Logo } from "@/components/logo";

export default function TryPage() {
  const { data: enabled, isLoading } = useQuery({
    queryKey: ["demo-status"],
    queryFn: tryGetStatus,
    staleTime: 60_000,
  });

  return (
    <div className="flex min-h-svh flex-col bg-background">
      <header className="border-b">
        <div className="mx-auto flex h-14 max-w-3xl items-center justify-between px-4">
          <Link href="/" className="flex items-center gap-2">
            <Logo size="sm" />
            <span className="font-semibold">BurnerByte</span>
          </Link>
          <Link
            href="/"
            className="inline-flex items-center gap-1.5 text-sm text-muted-foreground transition-colors duration-150 hover:text-foreground"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            Back
          </Link>
        </div>
      </header>

      <main className="mx-auto flex w-full max-w-lg flex-1 flex-col items-center justify-center px-4 py-12">
        {isLoading ? null : enabled ? (
          <>
            <h1 className="anim-rise mb-2 text-center text-headline">
              Try it now
            </h1>
            <p className="anim-rise mb-8 text-center text-sm text-muted-foreground" style={{ animationDelay: "70ms" }}>
              Send an email to this address and it appears here, instantly.
            </p>
            <div className="anim-rise w-full" style={{ animationDelay: "140ms" }}>
              <TryInbox
                labels={{
                  inboxLabel: "Inbox",
                  expiresIn: "expires in",
                  expired: "Inbox expired",
                  caption: "A real inbox, start to finish: create, receive, expire.",
                  liveCaption: "Real inbox: send an email to the address above to watch it arrive.",
                  emptyHint: "Send an email to this address and it appears here, instantly.",
                  copy: "Copy address",
                  copied: "Copied",
                  newInbox: "New inbox",
                }}
              />
            </div>
          </>
        ) : (
          <div className="text-center">
            <h1 className="mb-2 text-headline">Demo unavailable</h1>
            <p className="text-sm text-muted-foreground">The live demo is currently disabled.</p>
          </div>
        )}
      </main>
    </div>
  );
}
