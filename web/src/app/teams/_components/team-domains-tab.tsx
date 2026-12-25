"use client";

import { useState } from "react";
import Link from "next/link";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { TriangleExclamationPoint, Globe, LoaderCircle, Pencil, Plus, Search, Trash } from "lucide-react";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { listAll } from "@/lib/pagination";
import { ACCESS_LEVELS, accessLabel, assignmentForm, assignmentPatch, isValidTTL, type AssignmentForm } from "@/lib/assignments";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import type { Domain, DomainAssignment, Team } from "@/types";

export function TeamDomainsTab({
  orgId,
  team,
  canAssign,
  canEditTTL,
  readOnly,
}: {
  orgId: string;
  team: Team;
  /** org.domains.manage: assign, unassign, change access level and attachments. */
  canAssign: boolean;
  /** team.domains.manage: narrow the assignment's max inbox TTL. */
  canEditTTL: boolean;
  readOnly: boolean;
}) {
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const orgLevel = canAssign && !readOnly;
  const canEdit = (canAssign || canEditTTL) && !readOnly;

  const { data: assignments = [], isLoading, isError, refetch } = useQuery({
    queryKey: ["domain-assignments", team.id],
    queryFn: () => listAll<DomainAssignment>(`/orgs/${orgId}/teams/${team.id}/domains`),
  });

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["domain-assignments", team.id] });
    qc.invalidateQueries({ queryKey: ["teams"] });
    qc.invalidateQueries({ queryKey: ["domain"] });
  };

  const unassign = useMutation({
    mutationFn: (domainId: string) => api.del(`/orgs/${orgId}/teams/${team.id}/domains/${domainId}?force=true`),
    onSuccess: () => { invalidate(); toast.success("Domain unassigned"); },
    onError: (err) => toast.error(errorMessage(err, "Failed to unassign domain")),
  });

  const filtered = search
    ? assignments.filter((a) => (a.domain_name || "").toLowerCase().includes(search.toLowerCase()))
    : assignments;

  return (
    <div className="space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <p className="text-sm text-muted-foreground tabular-nums">
          {assignments.length} {assignments.length === 1 ? "domain" : "domains"} assigned
        </p>
        <div className="flex items-center gap-2 flex-wrap">
          {assignments.length > 0 && (
            <div className="relative max-w-sm flex-1">
              <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" aria-hidden="true" />
              <Input placeholder="Filter domains…" value={search} onChange={(e) => setSearch(e.target.value)} className="pl-9 h-9" aria-label="Filter assigned domains" />
            </div>
          )}
          {orgLevel && <AssignDomainDialog orgId={orgId} teamId={team.id} assigned={assignments} onDone={invalidate} />}
        </div>
      </div>

      <div className="rounded-lg border overflow-hidden">
        {isLoading ? (
          <div className="p-4 space-y-3">{Array.from({ length: 3 }).map((_, i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
        ) : isError ? (
          <ErrorState message="Failed to load domain assignments" onRetry={() => refetch()} />
        ) : filtered.length === 0 ? (
          assignments.length === 0 ? (
            <EmptyState icon={Globe} title="No domains assigned" description="Assign verified domains so this team can create inboxes." />
          ) : (
            <div className="py-8 text-center text-sm text-muted-foreground">No domains match &quot;{search}&quot;</div>
          )
        ) : (
          <Table className="table-striped">
            <TableHeader>
              <TableRow className="bg-muted/50">
                <TableHead className="font-medium">Domain</TableHead>
                <TableHead className="font-medium">Access</TableHead>
                <TableHead className="font-medium hidden md:table-cell">Max inbox TTL</TableHead>
                <TableHead className="font-medium hidden md:table-cell">Attachments</TableHead>
                <TableHead className="font-medium hidden sm:table-cell">Assigned</TableHead>
                {canEdit && <TableHead className="text-right font-medium">Actions</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              {filtered.map((a) => (
                <TableRow key={a.id} className="hover:bg-muted/30">
                  <TableCell>
                    <Link href={`/domains/${a.domain_id}`} className="flex items-center gap-3 group">
                      <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted"><Globe className="h-4 w-4 text-muted-foreground" /></div>
                      <span className="font-medium font-mono text-sm group-hover:text-primary transition-colors duration-150">{a.domain_name || a.domain_id}</span>
                    </Link>
                  </TableCell>
                  <TableCell><Badge variant="secondary" className="text-[10px]">{accessLabel(a.access_level)}</Badge></TableCell>
                  <TableCell className="text-xs hidden md:table-cell font-mono">{a.settings?.max_inbox_ttl || <span className="text-muted-foreground font-sans">Inherit</span>}</TableCell>
                  <TableCell className="text-xs hidden md:table-cell capitalize">{a.settings?.attachments_enabled || "inherit"}</TableCell>
                  <TableCell className="text-xs text-muted-foreground hidden sm:table-cell">
                    {a.created_at ? new Date(a.created_at).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" }) : "—"}
                  </TableCell>
                  {canEdit && (
                    <TableCell className="text-right">
                      <div className="flex items-center justify-end gap-1">
                        <EditAssignmentDialog orgId={orgId} teamId={team.id} assignment={a} orgLevel={orgLevel} onDone={invalidate} />
                        {orgLevel && <UnassignDomainDialog orgId={orgId} assignment={a} onConfirm={() => unassign.mutate(a.domain_id)} />}
                      </div>
                    </TableCell>
                  )}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>
    </div>
  );
}

function AssignDomainDialog({ orgId, teamId, assigned, onDone }: { orgId: string; teamId: string; assigned: DomainAssignment[]; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [domainId, setDomainId] = useState("");
  const [access, setAccess] = useState("full");

  // The complete list: a domain beyond the first page must still be offered.
  const { data: domains = [], isLoading } = useQuery({
    queryKey: ["domains-all", orgId],
    queryFn: () => listAll<Domain>(`/orgs/${orgId}/domains`),
    enabled: open,
  });
  const assignedIds = new Set(assigned.map((a) => a.domain_id));
  const available = domains.filter((d) => !assignedIds.has(d.id) && d.mx_verified && d.txt_verified);

  const assign = useMutation({
    mutationFn: () => api.post(`/orgs/${orgId}/teams/${teamId}/domains`, { domain_id: domainId, access_level: access }),
    onSuccess: () => {
      onDone();
      toast.success("Domain assigned");
      setOpen(false);
      setDomainId("");
      setAccess("full");
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to assign domain"),
  });

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setDomainId(""); setAccess("full"); } }}>
      <DialogTrigger asChild>
        <Button size="sm" className="gap-1.5"><Plus className="h-3.5 w-3.5" /> Assign Domain</Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Assign domain to team</DialogTitle>
          <DialogDescription>Only verified domains not yet assigned to this team are shown.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label>Domain</Label>
            {isLoading ? (
              <Skeleton className="h-9 w-full" />
            ) : available.length === 0 ? (
              <p className="text-sm text-muted-foreground">No verified domains are available. Add and verify one on the Domains page.</p>
            ) : (
              <Select value={domainId} onValueChange={setDomainId}>
                <SelectTrigger aria-label="Domain"><SelectValue placeholder="Select a domain…" /></SelectTrigger>
                <SelectContent>
                  {available.map((d) => <SelectItem key={d.id} value={d.id}>{d.domain_name}</SelectItem>)}
                </SelectContent>
              </Select>
            )}
          </div>
          <div className="space-y-2">
            <Label>Access level</Label>
            <Select value={access} onValueChange={setAccess}>
              <SelectTrigger aria-label="Access level"><SelectValue /></SelectTrigger>
              <SelectContent>
                {ACCESS_LEVELS.map((l) => <SelectItem key={l.value} value={l.value}>{l.label} — {l.description}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
          <Button onClick={() => assign.mutate()} className="w-full" disabled={!domainId || assign.isPending}>
            {assign.isPending ? "Assigning…" : "Assign Domain"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function EditAssignmentDialog({ orgId, teamId, assignment, orgLevel, onDone }: {
  orgId: string; teamId: string; assignment: DomainAssignment; orgLevel: boolean; onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const before = assignmentForm(assignment);
  const [form, setForm] = useState<AssignmentForm>(before);
  const ttlOk = !form.maxTTL.trim() || isValidTTL(form.maxTTL);
  const patch = assignmentPatch(before, form, { orgLevel, teamLevel: true });
  const name = assignment.domain_name || assignment.domain_id;

  const save = useMutation({
    mutationFn: () => api.patch<DomainAssignment>(`/orgs/${orgId}/teams/${teamId}/domains/${assignment.domain_id}`, patch),
    onSuccess: (res) => {
      onDone();
      const capped = form.maxTTL.trim() && res?.settings?.max_inbox_ttl && res.settings.max_inbox_ttl !== form.maxTTL.trim();
      toast.success(capped ? `Assignment updated; max TTL capped to ${res!.settings.max_inbox_ttl} by the domain limit` : "Assignment updated");
      setOpen(false);
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to update assignment"),
  });

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (v) setForm(assignmentForm(assignment)); }}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground" aria-label={`Edit ${name} assignment`}><Pencil className="h-3.5 w-3.5" /></Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Edit <span className="font-mono">{name}</span></DialogTitle>
          <DialogDescription>
            {orgLevel ? "Change how this team may use the domain." : "Team leads can narrow the maximum inbox lifetime. Access level and attachments are set by org admins."}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label>Access level</Label>
            <Select value={form.accessLevel} onValueChange={(v) => setForm({ ...form, accessLevel: v })} disabled={!orgLevel}>
              <SelectTrigger aria-label="Access level"><SelectValue /></SelectTrigger>
              <SelectContent>
                {ACCESS_LEVELS.map((l) => <SelectItem key={l.value} value={l.value}>{l.label} — {l.description}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-2">
            <Label>Attachments</Label>
            <Select value={form.attachments} onValueChange={(v) => setForm({ ...form, attachments: v })} disabled={!orgLevel}>
              <SelectTrigger aria-label="Attachments"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="inherit">Inherit from domain</SelectItem>
                <SelectItem value="enabled">Enabled</SelectItem>
                <SelectItem value="disabled">Disabled</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-2">
            <Label htmlFor={`ttl-${assignment.id}`}>Max inbox TTL</Label>
            <Input
              id={`ttl-${assignment.id}`}
              value={form.maxTTL}
              onChange={(e) => setForm({ ...form, maxTTL: e.target.value })}
              placeholder="e.g. 24h, 72h (empty = inherit)"
              className="font-mono"
            />
            {!ttlOk && <p className="text-xs text-destructive">Use a duration like 30m, 24h or 1h30m.</p>}
            <p className="text-xs text-muted-foreground">Values above the domain&apos;s limit are capped to it.</p>
          </div>
          <Button className="w-full" onClick={() => save.mutate()} disabled={!patch || !ttlOk || save.isPending}>
            {save.isPending ? "Saving…" : "Save Changes"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

interface DomainImpact {
  active_inboxes: number;
  total_emails: number;
  inboxes: { address: string; full_address: string; created_by_email: string; email_count: number; expires_at: string }[];
}

function UnassignDomainDialog({ orgId, assignment, onConfirm }: { orgId: string; assignment: DomainAssignment; onConfirm: () => void }) {
  const [open, setOpen] = useState(false);
  const [confirmText, setConfirmText] = useState("");
  const domainName = assignment.domain_name || assignment.domain_id;

  const { data: impact, isLoading: loading, isError } = useQuery({
    queryKey: ["domain-impact", assignment.domain_id],
    queryFn: () => api.get<DomainImpact>(`/orgs/${orgId}/domains/${assignment.domain_id}/impact`),
    enabled: open,
  });
  const activeInboxes = impact?.active_inboxes ?? -1;
  const inboxList = impact?.inboxes ?? [];

  return (
    <>
      <Button variant="ghost" size="icon" className="h-8 w-8 text-muted-foreground hover:text-destructive" aria-label={`Unassign ${domainName}`} onClick={() => setOpen(true)}>
        <Trash className="h-3.5 w-3.5" />
      </Button>
      <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) setConfirmText(""); }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2"><TriangleExclamationPoint className="h-5 w-5 text-destructive" /> Unassign {domainName}</DialogTitle>
            <DialogDescription>This will remove the domain from this team.</DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            {loading ? (
              <div className="flex items-center justify-center py-6"><LoaderCircle className="h-5 w-5 animate-spin text-muted-foreground" /></div>
            ) : isError ? (
              <p className="text-sm text-muted-foreground">Could not load the impact preview. Active inboxes on this assignment will expire.</p>
            ) : activeInboxes > 0 ? (
              <>
                <div className="rounded-lg border border-warning/20 bg-warning/5 p-3 text-sm text-warning flex items-start gap-2">
                  <TriangleExclamationPoint className="h-4 w-4 mt-0.5 shrink-0" />
                  <span><strong>{activeInboxes}</strong> active inbox{activeInboxes !== 1 ? "es" : ""} will be expired.</span>
                </div>
                {inboxList.length > 0 && (
                  <div className="rounded-lg border text-xs divide-y max-h-40 overflow-auto">
                    <div className="grid grid-cols-3 gap-2 px-3 py-1.5 bg-muted/50 font-medium text-muted-foreground"><span>Address</span><span>Created By</span><span>Emails</span></div>
                    {inboxList.map((inbox) => (
                      <div key={inbox.full_address} className="grid grid-cols-3 gap-2 px-3 py-1.5">
                        <span className="font-mono truncate">{inbox.address || inbox.full_address}</span>
                        <span className="truncate">{inbox.created_by_email || "—"}</span>
                        <span>{inbox.email_count}</span>
                      </div>
                    ))}
                  </div>
                )}
              </>
            ) : activeInboxes === 0 ? (
              <div className="rounded-lg border border-success/20 bg-success/5 p-3 text-sm text-success">No active inboxes on this assignment. Safe to unassign.</div>
            ) : null}
            {!loading && (
              <>
                <div className="space-y-2">
                  <Label className="text-sm">Type <span className="font-mono font-semibold">{domainName}</span> to confirm</Label>
                  <Input value={confirmText} onChange={(e) => setConfirmText(e.target.value)} placeholder={domainName} />
                </div>
                <div className="flex justify-end gap-2 pt-2 border-t">
                  <Button variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
                  <Button variant="destructive" disabled={confirmText !== domainName} onClick={() => { onConfirm(); setOpen(false); setConfirmText(""); }} className="gap-1.5">
                    <Trash className="h-3.5 w-3.5" /> Unassign Domain
                  </Button>
                </div>
              </>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}
