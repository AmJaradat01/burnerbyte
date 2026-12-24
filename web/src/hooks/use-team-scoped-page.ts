"use client";

import { useState } from "react";
import { useOrgStore } from "@/stores/org-store";
import { usePermissions } from "@/hooks/use-permissions";
import { pickTeam, teamsWith } from "@/lib/permissions";
import { clampPage } from "@/lib/pagination";

/**
 * Shared state of a team-scoped list page (API keys, webhooks): the teams the
 * viewer may view the resource in, the team shown (the current team when
 * allowed, else the first allowed), whether they may manage it there, and a
 * page number that restarts at 1 when the team changes.
 *
 * Team leads reach these pages through their team role, org admins through
 * the org-level fallback.
 */
export function useTeamScopedPage({ view, manage }: { view: string; manage: string }) {
  const { currentOrg, currentTeam, teams } = useOrgStore();
  const perms = usePermissions();
  const [pageState, setPageState] = useState<{ teamId: string | null; page: number }>({ teamId: null, page: 1 });

  const allowedTeams = teamsWith(perms.ctx, teams, view);
  const team = pickTeam(allowedTeams, currentTeam);
  const canManage = perms.canTeam(team?.id, manage);
  const page = pageState.teamId === (team?.id ?? null) ? pageState.page : 1;
  const setPage = (p: number) => setPageState({ teamId: team?.id ?? null, page: p });

  /**
   * Call during render with the list's total_pages: when a delete empties
   * the last page, steps back to the new last page.
   */
  const clampToLastPage = (totalPages: number | undefined) => {
    if (totalPages !== undefined && page > 1 && clampPage(page, totalPages) !== page) {
      setPage(clampPage(page, totalPages));
    }
  };

  return { currentOrg, teams, permsLoaded: perms.loaded, allowedTeams, team, canManage, page, setPage, clampToLastPage };
}
