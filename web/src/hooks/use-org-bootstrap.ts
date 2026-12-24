"use client";

import { useEffect, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";

/**
 * Paths where the onboarding redirect should NOT fire.
 * These are flows the user may be in the middle of that should not be interrupted.
 */
const ONBOARDING_SKIP_PATHS = ["/onboarding", "/invite", "/setup", "/profile", "/verify-email"];

export function useOrgBootstrap() {
  const user = useAuthStore((s) => s.user);
  const pathname = usePathname();
  const router = useRouter();
  const { orgs, currentOrg, fetchOrgs, setCurrentOrg, fetchTeams, fetchRole } = useOrgStore();
  const [orgsLoaded, setOrgsLoaded] = useState(false);
  // Bumped to retry a failed org fetch; see below.
  const [orgRetry, setOrgRetry] = useState(0);
  const orgFailures = useRef(0);
  const fetchingOrgs = useRef(false);
  const prevPathname = useRef(pathname);

  // Fetch orgs once when user is available, and re-fetch when leaving /invite
  useEffect(() => {
    if (!user || fetchingOrgs.current) return;

    const leftInvite = prevPathname.current.startsWith("/invite") && !pathname.startsWith("/invite");
    prevPathname.current = pathname;

    if (orgsLoaded && !leftInvite) return;

    fetchingOrgs.current = true;
    setOrgsLoaded(false);
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    fetchOrgs()
      .then(() => {
        orgFailures.current = 0;
        setOrgsLoaded(true);
      })
      .catch(() => {
        // A failed fetch (rate limited, server briefly down) must neither
        // surface as an unhandled rejection nor count as "no organizations",
        // which sent members to onboarding. Leave the list unloaded and try
        // again with backoff.
        const delay = Math.min(30_000, 2_000 * 2 ** orgFailures.current++);
        retryTimer = setTimeout(() => setOrgRetry((n) => n + 1), delay);
      })
      .finally(() => { fetchingOrgs.current = false; });
    return () => { if (retryTimer) clearTimeout(retryTimer); };
  }, [user, fetchOrgs, pathname, orgsLoaded, orgRetry]);

  // Force onboarding when the user has no organization. This is server-
  // authoritative (based on the fetched org list, not a dismissable client
  // flag) so a zero-org user can never land on an unusable org-scoped page.
  // Account, invite, setup, docs, and onboarding itself are exempt.
  //
  // System admins are exempt: they operate the platform (SSO, roles, system
  // audit, platform settings) which is not org-scoped, so they are guided by
  // empty-state CTAs rather than trapped in the org-creation wizard.
  useEffect(() => {
    if (!orgsLoaded || !user || user.is_system_admin) return;

    const shouldSkip = ONBOARDING_SKIP_PATHS.some((p) => pathname.startsWith(p));
    if (shouldSkip) return;

    if (orgs.length === 0) {
      router.replace("/onboarding");
    }
  }, [orgs, orgsLoaded, user, pathname, router]);

  // Auto-select first org
  useEffect(() => {
    if (orgs.length > 0 && !currentOrg) setCurrentOrg(orgs[0]);
  }, [orgs, currentOrg, setCurrentOrg]);

  // Fetch teams when org is selected. Keyed on the id: fetchOrgs refreshes
  // the currentOrg object without the selection changing.
  const currentOrgId = currentOrg?.id;
  useEffect(() => {
    // Teams are refetched by the pages that need them; a failure here only
    // leaves the team switcher empty and must not be an unhandled rejection.
    if (currentOrgId) fetchTeams(currentOrgId).catch(() => {});
  }, [currentOrgId, fetchTeams]);

  // Fetch role when org and user are available. Keyed on the user's id, not
  // the user object: a profile update replaces the object and must not
  // re-resolve (and briefly invalidate) the role.
  const userId = user?.id;
  useEffect(() => {
    if (currentOrgId && userId) fetchRole(currentOrgId);
  }, [currentOrgId, userId, fetchRole]);
}
