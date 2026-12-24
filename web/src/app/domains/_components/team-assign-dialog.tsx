"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Users } from "lucide-react";
import { api } from "@/lib/api";
import { listAll } from "@/lib/pagination";
import { ACCESS_LEVELS } from "@/lib/assignments";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import type { BulkRun } from "@/components/bulk/use-bulk-runner";
import type { BulkResult, Team } from "@/types";

/** POST /orgs/{org}/domains/bulk-assign and bulk-unassign take at most this many domains. */
export const BULK_ASSIGN_LIMIT = 50;

interface TeamAssignDialogProps {
  mode: "assign" | "unassign" | null;
  onClose: () => void;
  orgId: string;
  ids: string[];
  labelFor: (id: string) => string | undefined;
  run: (opts: BulkRun) => Promise<BulkResult | null>;
  onDone: () => void;
}

/**
 * Assign the selected domains to a team, or take them away from one. Each
 * domain goes through the single assign or unassign rules, so a domain that
 * is not verified, already assigned, or still has active inboxes (without
 * "expire inboxes") is reported on its own while the others go through.
 */
export function TeamAssignDialog({ mode, onClose, orgId, ids, labelFor, run, onDone }: TeamAssignDialogProps) {
  const [teamId, setTeamId] = useState("");
  const [access, setAccess] = useState("full");
  const [force, setForce] = useState(false);
  const open = mode !== null;
  const n = ids.length;
  const domains = `${n} ${n === 1 ? "domain" : "domains"}`;

  const { data: teams, isLoading } = useQuery({
    queryKey: ["teams-all", orgId],
    queryFn: () => listAll<Team>(`/orgs/${orgId}/teams`),
    enabled: open,
    staleTime: 60_000,
  });
  const activeTeams = (teams ?? []).filter((t) => !t.is_archived);
  const team = activeTeams.find((t) => t.id === teamId);

  const reset = () => { setTeamId(""); setAccess("full"); setForce(false); };
  const close = () => { reset(); onClose(); };

  const submit = async () => {
    if (!mode || !team) return;
    const assign = mode === "assign";
    const opts = { team, access, force };
    close();
    await run({
      action: mode,
      ids,
      chunkSize: BULK_ASSIGN_LIMIT,
      send: (part) => api.post<BulkResult>(`/orgs/${orgId}/domains/${assign ? "bulk-assign" : "bulk-unassign"}`,
        assign
          ? { team_id: opts.team.id, domain_ids: part, access_level: opts.access }
          : { team_id: opts.team.id, domain_ids: part, force: opts.force }),
      progressLabel: assign ? "Assigning" : "Unassigning",
      noun: ["domain", "domains"],
      verb: assign ? `assigned to ${opts.team.name}` : `unassigned from ${opts.team.name}`,
      labelFor,
    });
    onDone();
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) close(); }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Users className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
            {mode === "assign" ? `Assign ${domains} to a team` : `Unassign ${domains} from a team`}
          </DialogTitle>
          <DialogDescription>
            {mode === "assign"
              ? "Members of the team can create inboxes on these domains. Unverified domains and domains the team already has are reported and skipped."
              : "The team loses these domains. Domains the team does not have are reported and skipped."}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="bulk-team">Team</Label>
            {isLoading ? (
              <Skeleton className="h-9 w-full" />
            ) : activeTeams.length === 0 ? (
              <p className="text-sm text-muted-foreground">This organization has no active teams.</p>
            ) : (
              <Select value={teamId} onValueChange={setTeamId}>
                <SelectTrigger id="bulk-team" aria-label="Team"><SelectValue placeholder="Select a team" /></SelectTrigger>
                <SelectContent>
                  {activeTeams.map((t) => <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>)}
                </SelectContent>
              </Select>
            )}
          </div>
          {mode === "assign" ? (
            <div className="space-y-2">
              <Label htmlFor="bulk-access">Access level</Label>
              <Select value={access} onValueChange={setAccess}>
                <SelectTrigger id="bulk-access" aria-label="Access level"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {ACCESS_LEVELS.map((l) => <SelectItem key={l.value} value={l.value}>{l.label}: {l.description}</SelectItem>)}
                </SelectContent>
              </Select>
            </div>
          ) : (
            <div className="flex items-start justify-between gap-4 rounded-lg border p-3">
              <div className="text-sm">
                <Label htmlFor="bulk-unassign-force" className="font-medium">Expire active inboxes</Label>
                <p className="text-xs text-muted-foreground">
                  Without this, a domain where the team still has active inboxes is skipped. With it, those inboxes expire at once.
                </p>
              </div>
              <Switch id="bulk-unassign-force" checked={force} onCheckedChange={setForce} />
            </div>
          )}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={close}>Cancel</Button>
          <Button
            onClick={submit}
            disabled={!team}
            variant={mode === "unassign" && force ? "destructive" : "default"}
          >
            {mode === "assign" ? `Assign ${domains}` : `Unassign ${domains}`}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
