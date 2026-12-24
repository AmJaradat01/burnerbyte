"use client";

import Link from "next/link";
import { useGuardedRouter } from "@/hooks/use-guarded-router";
import { useSyncExternalStore, type ReactNode } from "react";
import { ArrowLeft, Command, SearchX, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { openCommandPalette } from "@/components/command-palette";
import { useAuthStore } from "@/stores/auth-store";
import { useManageNav } from "@/hooks/use-manage-nav";
import { cn } from "@/lib/utils";

const noop = () => () => {};

/** Whether this tab has a page to go back to (read after hydration). */
function useCanGoBack(): boolean {
  return useSyncExternalStore(noop, () => window.history.length > 1, () => false);
}

/** Whether the platform's shortcut modifier is Command. */
function useIsMac(): boolean {
  return useSyncExternalStore(noop, () => /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent), () => false);
}

/** Where "home" is for the visitor: the dashboard for those who can use
 *  it, the inbox list for other members, the start page when signed out. */
export function useHomeTarget(): { href: string; label: string } {
  const signedIn = useAuthStore((s) => !!s.user);
  const manage = useManageNav();
  if (!signedIn) return { href: "/", label: "Go to the home page" };
  if (manage.includes("/dashboard")) return { href: "/dashboard", label: "Go to the dashboard" };
  return { href: "/", label: "Go to your inboxes" };
}

export interface NotFoundStateProps {
  title: string;
  description: ReactNode;
  icon?: LucideIcon;
  /** Short code above the title, such as "404". */
  code?: string;
  /** The main way on: defaults to the visitor's home. */
  primary?: { href: string; label: string };
  /** A further link, such as the list the missing item belonged to. */
  secondary?: { href: string; label: string };
  /** Heading level: h1 for a page of its own, h2 inside a page. */
  headingLevel?: 1 | 2;
  className?: string;
}

/**
 * "This does not exist" with ways on: home (or a given link), back to the
 * previous page and, when signed in, the command palette.
 */
export function NotFoundState({ title, description, icon: Icon = SearchX, code, primary, secondary, headingLevel = 2, className }: NotFoundStateProps) {
  const router = useGuardedRouter();
  const home = useHomeTarget();
  const signedIn = useAuthStore((s) => !!s.user);
  const canGoBack = useCanGoBack();
  const isMac = useIsMac();
  const target = primary ?? home;
  const Heading = headingLevel === 1 ? "h1" : "h2";

  return (
    <div className={cn("flex flex-col items-center justify-center px-4 py-16 text-center sm:py-24", className)}>
      <div className="mb-5 flex h-12 w-12 items-center justify-center rounded-xl bg-muted/60">
        <Icon className="h-6 w-6 text-muted-foreground" aria-hidden="true" />
      </div>
      {code && <p className="mb-1 font-mono text-xs font-medium tracking-widest text-muted-foreground">{code}</p>}
      <Heading className="text-xl font-semibold tracking-tight">{title}</Heading>
      <div className="mt-2 max-w-md text-sm text-muted-foreground">{description}</div>
      <div className="mt-6 flex w-full max-w-xs flex-col gap-2 sm:w-auto sm:max-w-none sm:flex-row sm:flex-wrap sm:justify-center">
        <Button asChild>
          <Link href={target.href}>{target.label}</Link>
        </Button>
        {secondary && (
          <Button asChild variant="outline">
            <Link href={secondary.href}>{secondary.label}</Link>
          </Button>
        )}
        {canGoBack && (
          <Button variant="outline" onClick={() => router.back()}>
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
            Go back
          </Button>
        )}
        {signedIn && (
          <Button variant="ghost" onClick={openCommandPalette} aria-keyshortcuts={isMac ? "Meta+K" : "Control+K"}>
            <Command className="h-4 w-4" aria-hidden="true" />
            Search pages
            <kbd className="ml-1 hidden rounded border bg-muted px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground sm:inline" aria-hidden="true">
              {isMac ? "⌘K" : "Ctrl K"}
            </kbd>
          </Button>
        )}
      </div>
    </div>
  );
}
