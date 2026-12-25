"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { TriangleExclamationPoint, Archive, ArchiveArrowUp, ArrowRightLeft, Trash } from "lucide-react";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { isValidTTL } from "@/lib/assignments";
import { teamSettingsPatch, type TeamSettingsForm } from "@/lib/team-settings";
import { useOrgStore } from "@/stores/org-store";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { OrgTargetSelect } from "@/components/admin/org-target-select";
import type { Team } from "@/types";

interface TeamImpact {
  member_count: number;
  inbox_count?: number;
  active_inbox_count: number;
  email_count: number;
  domain_assignment_count: number;
  webhook_count?: number;
  apikey_count?: number;
}

interface TransferResult {
  team: Team;
  removed_members: { user_id: string; email: string; display_name: string }[];
  expired_inboxes: number;
}

function formFor(team: Team): TeamSettingsForm {
  return {
    name: team.name,
    description: team.description ?? "",
    attachments: team.settings?.attachments_enabled ?? "inherit",
    maxTTL: team.settings?.max_inbox_ttl ?? "",
  };
}

export function TeamSettingsTab({
  orgId,
  team,
  canEdit,
  canEditAttachments,
  canArchive,
  canDelete,
  canTransfer,
  onChanged,
  onGone,
}: {
  orgId: string;
  team: Team;
  /** team.settings.manage */
  canEdit: boolean;
  /** org.domains.manage: the team's attachment policy is set by the organization. */
  canEditAttachments: boolean;
  /** org.teams.manage */
  canArchive: boolean;
  /** org.teams.delete */
  canDelete: boolean;
  /** system admin */
  canTransfer: boolean;
  onChanged: (team: Team) => void;
  onGone: () => void;
}) {
  const qc = useQueryClient();
  const archived = !!team.is_archived;
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["teams"] });
    useOrgStore.getState().fetchTeams(orgId).catch(() => {});
  };

  const archive = useMutation({
    mutationFn: () => api.post<Team>(`/orgs/${orgId}/teams/${team.id}/archive`),
    onSuccess: (t) => { refresh(); onChanged({ ...team, ...t }); toast.success("Team archived"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to archive team"),
  });
  const restore = useMutation({
    mutationFn: () => api.post<Team>(`/orgs/${orgId}/teams/${team.id}/restore`),
    onSuccess: (t) => { refresh(); onChanged({ ...team, ...t }); toast.success("Team restored"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to restore team"),
  });

  return (
    <div className="grid gap-6 md:grid-cols-2">
      {canEdit && !archived && <GeneralCard key={team.id + team.name} orgId={orgId} team={team} canEditAttachments={canEditAttachments} onSaved={(t) => { refresh(); onChanged({ ...team, ...t }); }} />}
      {archived && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Archived</CardTitle>
            <CardDescription>
              This team was archived{team.archived_at ? ` on ${new Date(team.archived_at).toLocaleDateString()}` : ""}. Its settings and members cannot change until it is restored.
            </CardDescription>
          </CardHeader>
          {canArchive && (
            <CardContent>
              <Button onClick={() => restore.mutate()} disabled={restore.isPending} className="gap-1.5">
                <ArchiveArrowUp className="h-4 w-4" /> {restore.isPending ? "Restoring…" : "Restore Team"}
              </Button>
            </CardContent>
          )}
        </Card>
      )}

      {(canArchive || canDelete || canTransfer) && (
        <Card className="border-destructive/50">
          <CardHeader>
            <CardTitle className="text-base text-destructive">Danger Zone</CardTitle>
            <CardDescription>Lifecycle actions for this team.</CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {canArchive && !archived && (
              <div className="flex items-start justify-between gap-4">
                <div className="text-sm">
                  <p className="font-medium">Archive team</p>
                  <p className="text-muted-foreground text-xs">Hides the team and revokes its pending invites. Members keep their data; restore it any time.</p>
                </div>
                <ConfirmDialog
                  trigger={<Button variant="outline" size="sm" className="gap-1.5 shrink-0" disabled={archive.isPending}><Archive className="h-3.5 w-3.5" /> Archive</Button>}
                  title={`Archive "${team.name}"?`}
                  description="The team leaves the active list, its pending invites are revoked, and it cannot be changed until restored."
                  onConfirm={() => archive.mutate()}
                  variant="default"
                />
              </div>
            )}
            {canTransfer && !archived && (
              <div className="flex items-start justify-between gap-4">
                <div className="text-sm">
                  <p className="font-medium">Transfer to another organization</p>
                  <p className="text-muted-foreground text-xs">System admins only. Domain assignments stay behind and members outside the target org are removed.</p>
                </div>
                <TransferTeamDialog orgId={orgId} team={team} onDone={() => { refresh(); onGone(); }} />
              </div>
            )}
            {canDelete && (
              <div className="flex items-start justify-between gap-4">
                <div className="text-sm">
                  <p className="font-medium">Delete team</p>
                  <p className="text-muted-foreground text-xs">Permanently delete the team and all its data.</p>
                </div>
                <DeleteTeamDialog orgId={orgId} team={team} canPreview={canArchive} onDone={() => { refresh(); onGone(); }} />
              </div>
            )}
          </CardContent>
        </Card>
      )}
    </div>
  );
}

function GeneralCard({ orgId, team, canEditAttachments, onSaved }: { orgId: string; team: Team; canEditAttachments: boolean; onSaved: (t: Team) => void }) {
  const before = formFor(team);
  const [form, setForm] = useState<TeamSettingsForm>(before);
  const ttlOk = !form.maxTTL.trim() || isValidTTL(form.maxTTL);
  const patch = teamSettingsPatch(before, form);

  const save = useMutation({
    mutationFn: () => api.patch<Team>(`/orgs/${orgId}/teams/${team.id}`, patch),
    onSuccess: (t) => { onSaved(t); toast.success("Team updated"); },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to update team"),
  });

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">General</CardTitle>
        <CardDescription>Update team name and settings.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="space-y-2">
          <Label htmlFor="team-name">Team Name</Label>
          <Input id="team-name" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
          {!form.name.trim() && <p className="text-xs text-destructive">Name is required</p>}
        </div>
        <div className="space-y-2">
          <Label htmlFor="team-desc">Description</Label>
          <Input id="team-desc" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder="What does this team do?" />
        </div>
        <div className="space-y-2">
          <Label>Slug</Label>
          <Input value={team.slug} disabled className="bg-muted font-mono" />
        </div>
        <div className="space-y-2">
          <Label>Attachments</Label>
          <Select value={form.attachments} onValueChange={(v) => setForm({ ...form, attachments: v })} disabled={!canEditAttachments}>
            <SelectTrigger aria-label="Attachments"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="inherit">Inherit from domain</SelectItem>
              <SelectItem value="enabled">Enabled</SelectItem>
              <SelectItem value="disabled">Disabled</SelectItem>
            </SelectContent>
          </Select>
          <p className="text-xs text-muted-foreground">
            Applies to the team&apos;s inboxes on every domain. A domain assignment&apos;s own setting takes precedence.
            {!canEditAttachments && " Set by org admins."}
          </p>
        </div>
        <div className="space-y-2">
          <Label htmlFor="team-ttl">Max Inbox TTL</Label>
          <Input id="team-ttl" value={form.maxTTL} onChange={(e) => setForm({ ...form, maxTTL: e.target.value })} placeholder="e.g. 24h, 72h (empty = inherit)" className="font-mono" />
          {!ttlOk && <p className="text-xs text-destructive">Use a duration like 30m, 24h or 1h30m.</p>}
        </div>
        <Button onClick={() => save.mutate()} disabled={save.isPending || !patch || !form.name.trim() || !ttlOk}>
          {save.isPending ? "Saving…" : "Save Changes"}
        </Button>
      </CardContent>
    </Card>
  );
}

function plural(n: number, one: string, many = `${one}s`) {
  return `${n} ${n === 1 ? one : many}`;
}

function DeleteTeamDialog({ orgId, team, canPreview, onDone }: { orgId: string; team: Team; canPreview: boolean; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [confirmText, setConfirmText] = useState("");
  const { data: impact, isLoading } = useQuery({
    queryKey: ["team-impact", team.id],
    queryFn: () => api.get<TeamImpact>(`/orgs/${orgId}/teams/${team.id}/impact`),
    enabled: open && canPreview,
  });
  const del = useMutation({
    mutationFn: () => api.del(`/orgs/${orgId}/teams/${team.id}`),
    onSuccess: () => { setOpen(false); onDone(); toast.success("Team deleted"); },
    onError: (err) => toast.error(errorMessage(err, "Failed to delete team")),
  });

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) setConfirmText(""); }}>
      <DialogTrigger asChild>
        <Button variant="destructive" size="sm" className="gap-1.5 shrink-0"><Trash className="h-3.5 w-3.5" /> Delete</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2"><TriangleExclamationPoint className="h-5 w-5 text-destructive" /> Delete &quot;{team.name}&quot;?</DialogTitle>
          <DialogDescription>
            {canPreview && isLoading
              ? "Loading impact…"
              : impact
                ? `This removes ${plural(impact.member_count, "member")}, ${plural(impact.domain_assignment_count, "domain assignment")}, ${plural(impact.active_inbox_count, "active inbox", "active inboxes")} and ${plural(impact.email_count, "email")}. This cannot be undone.`
                : "All team members, domain assignments and inboxes will be permanently removed. This cannot be undone."}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-2">
          <Label className="text-sm">Type <span className="font-mono font-semibold">{team.name}</span> to confirm</Label>
          <Input value={confirmText} onChange={(e) => setConfirmText(e.target.value)} placeholder={team.name} />
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <Button variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
          <Button variant="destructive" onClick={() => del.mutate()} disabled={confirmText !== team.name || del.isPending} className="gap-1.5">
            <Trash className="h-3.5 w-3.5" /> {del.isPending ? "Deleting…" : "Delete Team"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function TransferTeamDialog({ orgId, team, onDone }: { orgId: string; team: Team; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [confirmText, setConfirmText] = useState("");
  const { data: impact } = useQuery({
    queryKey: ["team-impact", team.id],
    queryFn: () => api.get<TeamImpact>(`/orgs/${orgId}/teams/${team.id}/impact`),
    enabled: open,
  });
  const transfer = useMutation({
    mutationFn: () => api.post<TransferResult>(`/orgs/${orgId}/teams/${team.id}/transfer`, { target_org_id: target }),
    onSuccess: (res) => {
      setOpen(false);
      const removed = res?.removed_members?.length ?? 0;
      toast.success("Team transferred", {
        description: `${plural(removed, "member")} not in the target organization removed; ${plural(res?.expired_inboxes ?? 0, "inbox", "inboxes")} expired.`,
      });
      onDone();
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to transfer team")),
  });

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setTarget(""); setConfirmText(""); } }}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" className="gap-1.5 shrink-0"><ArrowRightLeft className="h-3.5 w-3.5" /> Transfer</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Transfer &quot;{team.name}&quot;</DialogTitle>
          <DialogDescription>
            The team moves to another organization. Its domain assignments stay here and its inboxes expire
            {impact ? ` (${plural(impact.active_inbox_count, "active inbox", "active inboxes")}, ${plural(impact.domain_assignment_count, "assignment")})` : ""}.
            Members who do not belong to the target organization are removed from the team.
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label>Target organization</Label>
            <OrgTargetSelect excludeId={orgId} value={target} onChange={setTarget} enabled={open} />
          </div>
          <div className="space-y-2">
            <Label className="text-sm">Type <span className="font-mono font-semibold">{team.name}</span> to confirm</Label>
            <Input value={confirmText} onChange={(e) => setConfirmText(e.target.value)} placeholder={team.name} />
          </div>
          <Button className="w-full gap-1.5" variant="destructive" onClick={() => transfer.mutate()} disabled={!target || confirmText !== team.name || transfer.isPending}>
            <ArrowRightLeft className="h-4 w-4" /> {transfer.isPending ? "Transferring…" : "Transfer Team"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
