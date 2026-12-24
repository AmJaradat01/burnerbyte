"use client";

import { useGuardedRouter } from "@/hooks/use-guarded-router";
import { ShieldOff } from "lucide-react";
import { EmptyState } from "@/components/empty-state";
import { usePermissions } from "@/hooks/use-permissions";
import { orgFallbackHref } from "@/lib/permissions";

/**
 * Shown on an org page the caller's role does not allow, instead of letting
 * the page's requests fail with 403 and offer a retry that can never work.
 * Offers the caller's teams when their role lacks org.view, the inbox home
 * otherwise.
 */
export function NoAccessState({ what = "this page", fallback }: { what?: string; fallback?: "/teams" | "/" }) {
  const router = useGuardedRouter();
  const { ctx } = usePermissions();
  const target = fallback ?? orgFallbackHref(ctx);
  return (
    <EmptyState
      icon={ShieldOff}
      title="No access"
      description={`Your role in this organization does not include access to ${what}. Ask an organization admin if you need it.`}
      action={{ label: target === "/teams" ? "Go to your teams" : "Go to your inboxes", onClick: () => router.replace(target) }}
    />
  );
}
