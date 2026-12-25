"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { TriangleExclamationPoint, Trash, UserMinus, UserPlus, Users, X } from "lucide-react";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { useRoles } from "@/hooks/use-roles";
import { useDebounce } from "@/hooks/use-debounce";
import { useOrgStore } from "@/stores/org-store";
import { chunk, setMany } from "@/lib/selection";
import { BULK_MEMBER_LIMIT, parseEmailList, summarizeBulkResult, type BulkMemberResult } from "@/lib/team-members";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Pagination } from "@/components/pagination";
import { MemberSearchInput } from "./member-search-input";
import type { Membership, PaginatedResponse, Team } from "@/types";

const PER_PAGE = 20;

export function TeamMembersTab({
  orgId,
  team,
  currentUserId,
  canManage,
  canChangeRole,
  readOnly,
}: {
  orgId: string;
  team: Team;
  currentUserId?: string;
  /** team.members.manage: add, remove, bulk add/remove. */
  canManage: boolean;
  /** team.members.role: change another member's role. */
  canChangeRole: boolean;
  /** Archived teams take no membership changes. */
  readOnly: boolean;
}) {
  const qc = useQueryClient();
  const { teamRoles } = useRoles();
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const q = useDebounce(search.trim(), 300);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const manage = canManage && !readOnly;
  const changeRoles = canChangeRole && !readOnly;

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["team-members", team.id, page, q],
    queryFn: () =>
      api.get<PaginatedResponse<Membership>>(`/orgs/${orgId}/teams/${team.id}/members`, {
        page: String(page),
        per_page: String(PER_PAGE),
        ...(q ? { search: q } : {}),
      }),
  });

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["team-members", team.id] });
    qc.invalidateQueries({ queryKey: ["teams"] });
    useOrgStore.getState().fetchTeams(orgId).catch(() => {});
  };

  const changeRole = useMutation({
    mutationFn: ({ uid, role }: { uid: string; role: string }) =>
      api.patch(`/orgs/${orgId}/teams/${team.id}/members/${uid}`, { role }),
    onSuccess: () => { invalidate(); toast.success("Role updated"); },
    onError: (err) => toast.error(errorMessage(err, "Failed to update role")),
  });

  const removeMember = useMutation({
    mutationFn: (uid: string) => api.del(`/orgs/${orgId}/teams/${team.id}/members/${uid}`),
    onSuccess: (_r, uid) => {
      setSelected((s) => setMany(s, [uid], false));
      invalidate();
      toast.success("Member removed");
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to remove member")),
  });

  const bulkRemove = useMutation({
    mutationFn: async (ids: string[]) => {
      // The API takes at most BULK_MEMBER_LIMIT ids per call.
      const merged: BulkMemberResult = { removed_count: 0, skipped: [], failed: [] };
      for (const part of chunk(ids, BULK_MEMBER_LIMIT)) {
        const r = await api.post<BulkMemberResult>(`/orgs/${orgId}/teams/${team.id}/members/bulk-remove`, { user_ids: part });
        merged.removed_count = (merged.removed_count ?? 0) + (r?.removed_count ?? 0);
        merged.skipped!.push(...(r?.skipped ?? []));
        merged.failed!.push(...(r?.failed ?? []));
      }
      return merged;
    },
    onSuccess: (res) => {
      setSelected(new Set());
      invalidate();
      const failed = res?.failed ?? [];
      if (failed.length > 0) {
        toast.warning(summarizeBulkResult(res, "removed"), { description: failed.map((f) => f.reason).filter(Boolean).slice(0, 3).join("; ") });
      } else {
        toast.success(summarizeBulkResult(res, "removed"));
      }
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to remove members")),
  });

  const members = data?.data ?? [];
  const total = data?.total ?? 0;
  // You leave a team with "Leave team"; you never select yourself here.
  const selectable = members.filter((m) => m.user_id !== currentUserId).map((m) => m.user_id);
  const allOnPage = selectable.length > 0 && selectable.every((id) => selected.has(id));

  return (
    <div className="space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <p className="text-sm text-muted-foreground tabular-nums">
          {total} {total === 1 ? "member" : "members"}{q ? ` matching "${q}"` : ""}
        </p>
        <div className="flex items-center gap-2 flex-wrap">
          <Input
            placeholder="Search members…"
            value={search}
            onChange={(e) => { setSearch(e.target.value); setPage(1); }}
            className="max-w-xs h-9"
            aria-label="Search team members"
          />
          {manage && <BulkAddMembersDialog orgId={orgId} teamId={team.id} onDone={invalidate} />}
          {manage && <AddMemberDialog orgId={orgId} teamId={team.id} onDone={invalidate} />}
        </div>
      </div>

      {manage && selected.size > 0 && (
        <div className="flex items-center gap-3 rounded-lg border px-3 py-2 text-sm">
          <span className="tabular-nums">{selected.size} selected</span>
          <Button variant="ghost" size="sm" onClick={() => setSelected(new Set())} className="gap-1"><X className="h-3.5 w-3.5" /> Clear</Button>
          <ConfirmDialog
            trigger={
              <Button variant="destructive" size="sm" className="ml-auto gap-1.5" disabled={bulkRemove.isPending}>
                <UserMinus className="h-3.5 w-3.5" /> {bulkRemove.isPending ? "Removing…" : `Remove ${selected.size}`}
              </Button>
            }
            title={`Remove ${selected.size} ${selected.size === 1 ? "member" : "members"}?`}
            description="They lose access to this team and its inboxes expire. Members you do not outrank are left in place and reported."
            onConfirm={() => bulkRemove.mutate([...selected])}
          />
        </div>
      )}

      <div className="rounded-lg border overflow-hidden">
        {isLoading ? (
          <div className="p-4 space-y-3">{Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
        ) : isError ? (
          <ErrorState message="Failed to load members" onRetry={() => refetch()} />
        ) : members.length === 0 ? (
          q ? (
            <p className="py-10 text-center text-sm text-muted-foreground">No members match &quot;{q}&quot;.</p>
          ) : (
            <EmptyState icon={Users} title="No members yet" description="Add members so the team can start receiving and managing inboxes." />
          )
        ) : (
          <Table className="table-striped">
            <TableHeader>
              <TableRow className="bg-muted/50">
                {manage && (
                  <TableHead className="w-10">
                    <input
                      type="checkbox"
                      className="h-4 w-4 accent-primary"
                      checked={allOnPage}
                      disabled={selectable.length === 0}
                      onChange={(e) => setSelected((s) => setMany(s, selectable, e.target.checked))}
                      aria-label="Select all members on this page"
                    />
                  </TableHead>
                )}
                <TableHead className="font-medium">Member</TableHead>
                <TableHead className="font-medium">Role</TableHead>
                <TableHead className="font-medium hidden sm:table-cell">Joined</TableHead>
                {manage && <TableHead className="text-right font-medium">Actions</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              {members.map((m) => {
                const isYou = m.user_id === currentUserId;
                return (
                  <TableRow key={m.id} className="hover:bg-muted/30">
                    {manage && (
                      <TableCell>
                        {!isYou && (
                          <input
                            type="checkbox"
                            className="h-4 w-4 accent-primary"
                            checked={selected.has(m.user_id)}
                            onChange={(e) => setSelected((s) => setMany(s, [m.user_id], e.target.checked))}
                            aria-label={`Select ${m.display_name || m.email}`}
                          />
                        )}
                      </TableCell>
                    )}
                    <TableCell>
                      <div className="flex items-center gap-3">
                        <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-muted text-xs font-semibold text-muted-foreground">
                          {(m.display_name || m.email || "?").charAt(0).toUpperCase()}
                        </div>
                        <div className="min-w-0">
                          <p className="font-medium text-sm truncate">
                            {m.display_name || "—"} {isYou && <span className="text-xs text-muted-foreground font-normal">(you)</span>}
                          </p>
                          <p className="text-xs text-muted-foreground font-mono truncate">{m.email || "—"}</p>
                        </div>
                      </div>
                    </TableCell>
                    <TableCell>
                      {changeRoles && !isYou ? (
                        <Select value={m.role} onValueChange={(r) => changeRole.mutate({ uid: m.user_id, role: r })}>
                          <SelectTrigger className="w-28 h-8 text-xs" aria-label={`Role of ${m.display_name || m.email}`}><SelectValue /></SelectTrigger>
                          <SelectContent>
                            {teamRoles.map((r) => <SelectItem key={r.value} value={r.value}>{r.label}</SelectItem>)}
                          </SelectContent>
                        </Select>
                      ) : (
                        <Badge variant="secondary" className="text-xs">{teamRoles.find((r) => r.value === m.role)?.label ?? m.role}</Badge>
                      )}
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground hidden sm:table-cell">
                      {m.created_at ? new Date(m.created_at).toLocaleDateString() : "—"}
                    </TableCell>
                    {manage && (
                      <TableCell className="text-right">
                        {!isYou && (
                          <ConfirmDialog
                            trigger={<Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" aria-label={`Remove ${m.display_name || m.email}`}><Trash className="h-3.5 w-3.5" /></Button>}
                            title="Remove member?"
                            description={`${m.display_name || m.email} will lose access to this team, and their inboxes in it expire.`}
                            onConfirm={() => removeMember.mutate(m.user_id)}
                          />
                        )}
                      </TableCell>
                    )}
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </div>
      <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
    </div>
  );
}

function RoleSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { teamRoles } = useRoles();
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger aria-label="Team role"><SelectValue /></SelectTrigger>
      <SelectContent>
        {teamRoles.map((r) => <SelectItem key={r.value} value={r.value}>{r.label}{r.description ? ` — ${r.description}` : ""}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

function AddMemberDialog({ orgId, teamId, onDone }: { orgId: string; teamId: string; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState("member");

  const add = useMutation({
    mutationFn: () => api.post(`/orgs/${orgId}/teams/${teamId}/members`, { email: email.trim(), role }),
    onSuccess: () => {
      onDone();
      toast.success("Member added");
      setOpen(false);
      setEmail("");
      setRole("member");
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to add member"),
  });

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setEmail(""); setRole("member"); } }}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5"><UserPlus className="h-3.5 w-3.5" /> Add Member</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Add team member</DialogTitle>
          <DialogDescription>Add an existing org member to this team.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label>Email address</Label>
            <MemberSearchInput
              orgId={orgId}
              teamId={teamId}
              value={email}
              onChange={setEmail}
              onPick={(s) => setEmail(s.email)}
              onEnter={() => { if (email.trim() && !add.isPending) add.mutate(); }}
            />
          </div>
          <div className="space-y-2">
            <Label>Role</Label>
            <RoleSelect value={role} onChange={setRole} />
          </div>
          <Button onClick={() => add.mutate()} className="w-full" disabled={!email.trim() || add.isPending}>
            {add.isPending ? "Adding…" : "Add Member"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function BulkAddMembersDialog({ orgId, teamId, onDone }: { orgId: string; teamId: string; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const [picker, setPicker] = useState("");
  const [role, setRole] = useState("member");
  const [result, setResult] = useState<BulkMemberResult | null>(null);
  const { emails, invalid } = parseEmailList(text);
  const tooMany = emails.length > BULK_MEMBER_LIMIT;

  const reset = () => { setText(""); setPicker(""); setRole("member"); setResult(null); };

  const add = useMutation({
    mutationFn: () =>
      api.post<BulkMemberResult>(`/orgs/${orgId}/teams/${teamId}/members/bulk-add`, {
        members: emails.map((email) => ({ email, role })),
      }),
    onSuccess: (res) => {
      onDone();
      setResult(res ?? { added_count: 0 });
      toast.success(summarizeBulkResult(res, "added"));
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to add members"),
  });

  const problems = [...(result?.skipped ?? []), ...(result?.failed ?? [])];

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) reset(); }}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="gap-1.5"><Users className="h-3.5 w-3.5" /> Bulk Add</Button>
      </DialogTrigger>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>Add several members</DialogTitle>
          <DialogDescription>Paste addresses of existing org members, or pick them below. Everyone is added with the same role (up to {BULK_MEMBER_LIMIT} at a time).</DialogDescription>
        </DialogHeader>
        {result ? (
          <div className="space-y-4">
            <p className="text-sm">{summarizeBulkResult(result, "added")}.</p>
            {problems.length > 0 && (
              <div className="rounded-lg border text-xs divide-y max-h-48 overflow-auto">
                {problems.map((p, i) => (
                  <div key={`${p.identifier}-${i}`} className="flex gap-2 px-3 py-1.5">
                    <span className="font-mono truncate flex-1">{p.identifier}</span>
                    <span className="text-muted-foreground">{p.reason}</span>
                  </div>
                ))}
              </div>
            )}
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={reset}>Add more</Button>
              <Button onClick={() => { setOpen(false); reset(); }}>Done</Button>
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="space-y-2">
              <Label>Find a member</Label>
              <MemberSearchInput
                orgId={orgId}
                teamId={teamId}
                value={picker}
                onChange={setPicker}
                exclude={emails}
                onPick={(s) => { setText((t) => (t.trim() ? `${t.trim()}\n${s.email}` : s.email)); setPicker(""); }}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="bulk-emails">Email addresses</Label>
              <Textarea
                id="bulk-emails"
                value={text}
                onChange={(e) => setText(e.target.value)}
                placeholder={"alice@example.com\nbob@example.com"}
                rows={5}
                className="font-mono text-xs"
              />
              <p className="text-xs text-muted-foreground tabular-nums">{emails.length} {emails.length === 1 ? "address" : "addresses"}</p>
              {invalid.length > 0 && (
                <p className="text-xs text-destructive flex items-center gap-1"><TriangleExclamationPoint className="h-3 w-3" /> Not an email address: {invalid.slice(0, 3).join(", ")}{invalid.length > 3 ? "…" : ""}</p>
              )}
              {tooMany && <p className="text-xs text-destructive">At most {BULK_MEMBER_LIMIT} members per request.</p>}
            </div>
            <div className="space-y-2">
              <Label>Role</Label>
              <RoleSelect value={role} onChange={setRole} />
            </div>
            <Button
              className="w-full"
              onClick={() => add.mutate()}
              disabled={emails.length === 0 || invalid.length > 0 || tooMany || add.isPending}
            >
              {add.isPending ? "Adding…" : `Add ${emails.length || ""} ${emails.length === 1 ? "member" : "members"}`.replace("  ", " ")}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
