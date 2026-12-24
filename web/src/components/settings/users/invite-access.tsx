"use client";

import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ProviderIcon } from "@/components/provider-icon";
import { CheckCircle2, KeyRound, Minus, Plus, Shield, Users } from "lucide-react";
import { useEnabledSSOProviders, type InvitePayload, type SSOStatusProvider, type TeamAssignmentRow } from "@/hooks/use-org-users";
import { useOrgStore } from "@/stores/org-store";
import type { Team } from "@/types";

/** The sign-in methods an invite allows: "any", or the methods picked. */
export function allowedAuth(any: boolean, password: boolean, sso: Record<string, boolean>, providers: SSOStatusProvider[]): string[] {
  if (any) return ["any"];
  const methods: string[] = [];
  if (password) methods.push("password");
  for (const p of providers) {
    if (sso[p.name]) methods.push(`sso:${p.name}`);
  }
  return methods.length > 0 ? methods : ["any"];
}

/** The first team not yet assigned, as a new member assignment. */
export function nextTeamAssignment(teams: Pick<Team, "id">[], assignments: TeamAssignmentRow[]): TeamAssignmentRow | null {
  const used = new Set(assignments.map((ta) => ta.team_id));
  const available = teams.find((t) => !used.has(t.id));
  return available ? { team_id: available.id, team_role: "member" } : null;
}

/**
 * The organization role, sign-in methods and team assignments an invite
 * carries; shared by the single and the bulk invite forms.
 */
export function useInviteAccess() {
  const teams = useOrgStore((s) => s.teams);
  const ssoProviders = useEnabledSSOProviders();
  const [role, setRole] = useState("member");
  const [authAny, setAuthAny] = useState(true);
  const [authPassword, setAuthPassword] = useState(false);
  const [authSSO, setAuthSSO] = useState<Record<string, boolean>>({});
  const [teamAssignments, setTeamAssignments] = useState<TeamAssignmentRow[]>([]);

  return {
    teams,
    ssoProviders,
    role,
    setRole,
    auth: { any: authAny, password: authPassword, sso: authSSO },
    setAuthAny: (v: boolean) => {
      setAuthAny(v);
      if (v) { setAuthPassword(false); setAuthSSO({}); }
    },
    setAuthPassword,
    setAuthSSO: (name: string, v: boolean) => setAuthSSO({ ...authSSO, [name]: v }),
    teamAssignments,
    addTeamAssignment: () => {
      const next = nextTeamAssignment(teams, teamAssignments);
      if (next) setTeamAssignments([...teamAssignments, next]);
    },
    removeTeamAssignment: (index: number) => setTeamAssignments(teamAssignments.filter((_, i) => i !== index)),
    updateTeamAssignment: (index: number, field: keyof TeamAssignmentRow, value: string) => {
      const updated = [...teamAssignments];
      updated[index] = { ...updated[index], [field]: value };
      setTeamAssignments(updated);
    },
    /** Whether anything differs from a fresh form. */
    changed: role !== "member" || !authAny || authPassword || Object.values(authSSO).some(Boolean) || teamAssignments.length > 0,
    payload: (): InvitePayload => {
      const p: InvitePayload = { org_role: role, allowed_auth: allowedAuth(authAny, authPassword, authSSO, ssoProviders) };
      if (teamAssignments.length > 0) {
        p.team_assignments = teamAssignments.map((ta) => ({ team_id: ta.team_id, team_role: ta.team_role }));
      }
      return p;
    },
    reset: () => {
      setRole("member");
      setAuthAny(true);
      setAuthPassword(false);
      setAuthSSO({});
      setTeamAssignments([]);
    },
  };
}

export type InviteAccess = ReturnType<typeof useInviteAccess>;

/** The organization role select; `label` styles its label as each form did. */
export function InviteRoleField({ access, orgRoles, labelClassName }: {
  access: InviteAccess;
  orgRoles: { value: string; label: string; description?: string }[];
  labelClassName?: string;
}) {
  return (
    <div className="space-y-2">
      <Label className={labelClassName}>Organization Role</Label>
      <Select value={access.role} onValueChange={access.setRole}>
        <SelectTrigger aria-label="Organization Role"><SelectValue /></SelectTrigger>
        <SelectContent>
          {orgRoles.map((r) => (
            <SelectItem key={r.value} value={r.value}>{r.label} — {r.description}</SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

/** "Any method", or password and each enabled SSO provider one by one. */
export function AllowedAuthField({ access, hint }: { access: InviteAccess; hint: string }) {
  const { auth } = access;
  return (
    <div className="border-t pt-5 space-y-3">
      <div className="flex items-center gap-2 mb-1">
        <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-primary/10">
          <Shield className="h-3.5 w-3.5 text-primary" />
        </div>
        <div>
          <Label className="text-sm font-medium">Allowed Auth Methods</Label>
          <p className="text-[11px] text-muted-foreground">{hint}</p>
        </div>
      </div>
      <div className="space-y-1.5">
        <div className="flex items-center justify-between rounded-lg border p-3 bg-muted/30">
          <div className="flex items-center gap-2">
            <CheckCircle2 className="h-4 w-4 text-muted-foreground" />
            <span className="text-sm font-medium">Any method</span>
          </div>
          <Switch aria-label="Any method" checked={auth.any} onCheckedChange={access.setAuthAny} />
        </div>
        <div className="flex items-center justify-between rounded-lg border p-3">
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-muted-foreground" />
            <span className="text-sm">Password</span>
          </div>
          <Switch aria-label="Password" checked={auth.any || auth.password} disabled={auth.any} onCheckedChange={access.setAuthPassword} />
        </div>
        {access.ssoProviders.map((p) => (
          <div key={p.name} className="flex items-center justify-between rounded-lg border p-3">
            <div className="flex items-center gap-2">
              <ProviderIcon providerType={p.provider_type} className="h-4 w-4" />
              <span className="text-sm capitalize">{p.label || p.name}</span>
            </div>
            <Switch aria-label={p.label || p.name} checked={auth.any || (auth.sso[p.name] ?? false)} disabled={auth.any} onCheckedChange={(v) => access.setAuthSSO(p.name, v)} />
          </div>
        ))}
      </div>
    </div>
  );
}

/** Teams to join on accepting, each with a team role; hidden when the org has no teams. */
export function TeamAssignmentsField({ access, teamRoles, hint }: {
  access: InviteAccess;
  teamRoles: { value: string; label: string }[];
  hint: string;
}) {
  const { teams, teamAssignments } = access;
  if (teams.length === 0) return null;
  const usedTeamIds = new Set(teamAssignments.map((ta) => ta.team_id));
  const canAddTeam = teamAssignments.length < teams.length;
  return (
    <div className="border-t pt-5 space-y-3">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-primary/10">
            <Users className="h-3.5 w-3.5 text-primary" />
          </div>
          <div>
            <Label className="text-sm font-medium">Team Assignments <span className="text-muted-foreground font-normal">(optional)</span></Label>
            <p className="text-[11px] text-muted-foreground">{hint}</p>
          </div>
        </div>
        {canAddTeam && (
          <Button variant="outline" size="sm" className="h-7 text-xs gap-1" onClick={access.addTeamAssignment}>
            <Plus className="h-3 w-3" /> Add Team
          </Button>
        )}
      </div>
      {teamAssignments.map((ta, i) => (
        <div key={i} className="flex items-center gap-2">
          <Select value={ta.team_id} onValueChange={(v) => access.updateTeamAssignment(i, "team_id", v)}>
            <SelectTrigger aria-label={`Team ${i + 1}`} className="flex-1 h-8 text-xs"><SelectValue placeholder="Select team" /></SelectTrigger>
            <SelectContent>
              {teams.filter((t) => t.id === ta.team_id || !usedTeamIds.has(t.id)).map((t) => (
                <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={ta.team_role} onValueChange={(v) => access.updateTeamAssignment(i, "team_role", v)}>
            <SelectTrigger aria-label={`Team ${i + 1} role`} className="w-28 h-8 text-xs"><SelectValue /></SelectTrigger>
            <SelectContent>
              {teamRoles.map((r) => (
                <SelectItem key={r.value} value={r.value}>{r.label}</SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button variant="ghost" size="sm" aria-label="Remove team assignment" className="h-8 w-8 p-0 text-muted-foreground hover:text-destructive" onClick={() => access.removeTeamAssignment(i)}>
            <Minus className="h-3.5 w-3.5" />
          </Button>
        </div>
      ))}
    </div>
  );
}
