"use client";

import { useOrgStore } from "@/stores/org-store";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { Team } from "@/types";

/**
 * Picks the current team among `teams` (normally the teams the user may use
 * on this page). It writes the store's currentTeam, so the choice carries
 * over between team-scoped pages.
 */
export function TeamSwitcher({ teams, value, label = "Team" }: { teams: Team[]; value: Team | null; label?: string }) {
  const setCurrentTeam = useOrgStore((s) => s.setCurrentTeam);
  if (teams.length <= 1) return null;
  return (
    <Select
      value={value?.id ?? ""}
      onValueChange={(id) => {
        const t = teams.find((x) => x.id === id);
        if (t) setCurrentTeam(t);
      }}
    >
      <SelectTrigger className="w-[200px] h-9" aria-label={label}>
        <SelectValue placeholder="Select a team" />
      </SelectTrigger>
      <SelectContent>
        {teams.map((t) => (
          <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
