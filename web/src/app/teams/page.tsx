"use client";

import { NoAccessState } from "@/components/no-access-state";
import { useState, useEffect, useRef, useCallback } from "react";
import { api } from "@/lib/api";
import { timeAgo } from "@/lib/time";
import { cn } from "@/lib/utils";
import { listAll } from "@/lib/pagination";
import { usePermissions } from "@/hooks/use-permissions";
import { useDebounce } from "@/hooks/use-debounce";
import { Pagination } from "@/components/pagination";
import { TeamMembersTab } from "./_components/team-members-tab";
import { TeamDomainsTab } from "./_components/team-domains-tab";
import { TeamInboxesTab } from "./_components/team-inboxes-tab";
import { TeamSettingsTab } from "./_components/team-settings-tab";
import { NoOrgState } from "@/components/no-org-state";
import { useOrgStore } from "@/stores/org-store";
import { useAuthStore } from "@/stores/auth-store";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Badge } from "@/components/ui/badge";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Skeleton } from "@/components/ui/skeleton";
import { PlaceholderRoom, TeamGridSkeleton, TeamsPageSkeleton } from "@/components/skeletons/page-skeletons";
import { toast } from "sonner";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { useRoles } from "@/hooks/use-roles";
import { Archive, ArrowLeft, ArrowRight, Globe, Inbox, LoaderCircle, LogOut, Plus, Search, Settings, Users, CircleX } from "lucide-react";
import type { Team, Domain, PaginatedResponse } from "@/types";

const PER_PAGE = 20;

type TabKey = "members" | "domains" | "inboxes" | "settings";

export default function TeamsPage() {
  const { currentOrg, currentRole, myTeams } = useOrgStore();
  const { user } = useAuthStore();
  const perms = usePermissions();
  const qc = useQueryClient();
  const [selectedTeam, setSelectedTeam] = useState<Team | null>(null);
  const [tab, setTab] = useState<TabKey>("members");
  const [view, setView] = useState<"active" | "archived">("active");
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const q = useDebounce(search.trim(), 300);
  const orgId = currentOrg?.id;

  // Deep link: /teams?team=<id> opens that team (used from the domain page).
  useEffect(() => {
    if (!orgId) return;
    const id = new URLSearchParams(window.location.search).get("team");
    if (!id) return;
    let cancelled = false;
    api.get<Team>(`/orgs/${orgId}/teams/${id}`)
      .then((t) => { if (!cancelled) setSelectedTeam(t); })
      .catch(() => { if (!cancelled) toast.error("That team does not exist or you cannot view it"); });
    return () => { cancelled = true; };
  }, [orgId]);

  const closeTeam = useCallback(() => {
    setSelectedTeam(null);
    if (window.location.search.includes("team=")) window.history.replaceState(null, "", "/teams");
  }, []);

  const { data: teamsData, isLoading, isError, refetch } = useQuery({
    queryKey: ["teams", currentOrg?.id, view, page, q],
    queryFn: () =>
      api.get<PaginatedResponse<Team>>(`/orgs/${currentOrg!.id}/teams`, {
        page: String(page),
        per_page: String(PER_PAGE),
        is_archived: String(view === "archived"),
        ...(q ? { search: q } : {}),
      }),
    enabled: !!currentOrg,
  });

  const leave = useMutation({
    mutationFn: (teamId: string) => api.post(`/orgs/${currentOrg!.id}/teams/${teamId}/leave`),
    onSuccess: () => {
      toast.success("You left the team");
      closeTeam();
      qc.invalidateQueries({ queryKey: ["teams"] });
      const { fetchTeams, fetchRole } = useOrgStore.getState();
      fetchTeams(currentOrg!.id).catch(() => {});
      fetchRole(currentOrg!.id).catch(() => {});
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed to leave team"),
  });

  if (!currentOrg) return <NoOrgState />;

  const isOrgMember = !!currentRole || perms.isSystemAdmin;
  const canCreate = perms.can("org.teams.create");
  if (!isOrgMember) return perms.loaded ? <NoAccessState what="this organization's teams" fallback="/" /> : <TeamsPageSkeleton />;

  // Team detail view
  if (selectedTeam) {
    const t = selectedTeam;
    const archived = !!t.is_archived;
    const membership = myTeams.find((m) => m.team_id === t.id);
    const can = (key: string) => perms.canTeam(t.id, key);
    const canSettings = can("team.settings.manage") || perms.can("org.teams.manage") || perms.can("org.teams.delete") || perms.isSystemAdmin;
    const tabs: { key: TabKey; label: string; icon: typeof Users; show: boolean }[] = [
      { key: "members", label: "Members", icon: Users, show: can("team.members.view") },
      { key: "domains", label: "Domains", icon: Globe, show: can("team.domains.view") },
      { key: "inboxes", label: "Inboxes", icon: Inbox, show: can("team.inboxes.view") },
      { key: "settings", label: "Settings", icon: Settings, show: canSettings },
    ];
    const visible = tabs.filter((x) => x.show);
    const activeTab = visible.some((x) => x.key === tab) ? tab : visible[0]?.key;

    return (
      <div className="space-y-6">
        <header className="flex flex-wrap items-center gap-3">
          <Button variant="ghost" size="sm" onClick={closeTeam} className="gap-1.5" aria-label="Back to teams">
            <ArrowLeft className="h-4 w-4" aria-hidden="true" /> Teams
          </Button>
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted text-sm font-bold text-muted-foreground" aria-hidden="true">
            {t.name.charAt(0).toUpperCase()}
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h1 className="text-headline truncate">{t.name}</h1>
              {archived && <Badge variant="secondary" className="gap-1"><Archive className="h-3 w-3" /> Archived</Badge>}
              {membership && <Badge variant="outline" className="text-[10px] capitalize">Your role: {membership.role}</Badge>}
            </div>
            <p className="text-xs text-muted-foreground font-mono">{t.slug}</p>
          </div>
          <div className="flex items-center gap-3 ml-auto">
            <div className="flex items-center gap-2 text-xs text-muted-foreground tabular-nums">
              <span className="flex items-center gap-1"><Users className="h-3 w-3" aria-hidden="true" /> {t.member_count}</span>
              <span aria-hidden="true">·</span>
              <span className="flex items-center gap-1"><Globe className="h-3 w-3" aria-hidden="true" /> {t.domain_count}</span>
              <span aria-hidden="true">·</span>
              <span className="flex items-center gap-1"><Inbox className="h-3 w-3" aria-hidden="true" /> {t.active_inboxes}</span>
            </div>
            {membership && (
              <ConfirmDialog
                trigger={<Button variant="outline" size="sm" className="gap-1.5" disabled={leave.isPending}><LogOut className="h-3.5 w-3.5" /> Leave team</Button>}
                title={`Leave "${t.name}"?`}
                description="You lose access to this team's domains, and your inboxes on them expire. The last lead of a team cannot leave."
                onConfirm={() => leave.mutate(t.id)}
              />
            )}
          </div>
        </header>
        {t.description && <p className="text-sm text-muted-foreground -mt-3">{t.description}</p>}
        {visible.length === 0 ? (
          <p className="text-sm text-muted-foreground">You don&apos;t have permission to view this team&apos;s details.</p>
        ) : (
          <Tabs value={activeTab} onValueChange={(v) => setTab(v as TabKey)}>
            <TabsList>
              {visible.map((x) => (
                <TabsTrigger key={x.key} value={x.key} className="gap-1.5"><x.icon className="h-3.5 w-3.5" aria-hidden="true" /> {x.label}</TabsTrigger>
              ))}
            </TabsList>
            {can("team.members.view") && (
              <TabsContent value="members">
                <TeamMembersTab
                  orgId={currentOrg.id}
                  team={t}
                  currentUserId={user?.id}
                  canManage={can("team.members.manage")}
                  canChangeRole={can("team.members.role")}
                  readOnly={archived}
                />
              </TabsContent>
            )}
            {can("team.domains.view") && (
              <TabsContent value="domains">
                <TeamDomainsTab orgId={currentOrg.id} team={t} canAssign={perms.can("org.domains.manage")} canEditTTL={can("team.domains.manage")} readOnly={archived} />
              </TabsContent>
            )}
            {can("team.inboxes.view") && (
              <TabsContent value="inboxes"><TeamInboxesTab orgId={currentOrg.id} team={t} /></TabsContent>
            )}
            {canSettings && (
              <TabsContent value="settings">
                <TeamSettingsTab
                  orgId={currentOrg.id}
                  team={t}
                  canEdit={can("team.settings.manage")}
                  canEditAttachments={perms.can("org.domains.manage")}
                  canArchive={perms.can("org.teams.manage")}
                  canDelete={perms.can("org.teams.delete")}
                  canTransfer={perms.isSystemAdmin}
                  onChanged={setSelectedTeam}
                  onGone={closeTeam}
                />
              </TabsContent>
            )}
          </Tabs>
        )}
      </div>
    );
  }

  // Team list view
  const teamList = teamsData?.data ?? [];
  const totalTeams = teamsData?.total ?? 0;
  const filtering = !!q;

  return (
    <div className="space-y-6">
      <header className="flex items-start justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Users className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">Teams</h1>
            {/* One short line, as in the placeholder: the count once it is known. */}
            {isLoading ? (
              <div className="flex h-5 items-center"><Skeleton className="h-3.5 w-24" /></div>
            ) : (
              <p className="text-sm text-muted-foreground tabular-nums">
                {totalTeams > 0
                  ? `${totalTeams} ${view === "archived" ? "archived " : ""}${totalTeams === 1 ? "team" : "teams"}${filtering ? ` matching "${q}"` : ""}`
                  : filtering ? "No matching teams" : view === "archived" ? "No archived teams" : "No teams yet"}
              </p>
            )}
          </div>
        </div>
        {canCreate && <CreateTeamDialog orgId={currentOrg.id} canAssignDomains={perms.can("org.domains.manage")} />}
      </header>

      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-1" role="tablist" aria-label="Team status">
          {(["active", "archived"] as const).map((v) => (
            <button
              key={v}
              type="button"
              role="tab"
              aria-selected={view === v}
              onClick={() => { setView(v); setPage(1); }}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors duration-150",
                view === v ? "bg-primary/10 text-primary" : "text-muted-foreground hover:bg-muted/80",
              )}
            >
              {v === "active" ? <Users className="h-3 w-3" /> : <Archive className="h-3 w-3" />}
              {v === "active" ? "Active" : "Archived"}
            </button>
          ))}
        </div>
        <div className="relative max-w-sm w-full">
          <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-4 w-4 text-muted-foreground" aria-hidden="true" />
          <Input
            placeholder="Search teams…"
            value={search}
            onChange={(e) => { setSearch(e.target.value); setPage(1); }}
            className="pl-9"
            aria-label="Search teams by name"
          />
        </div>
      </div>

      {isLoading ? <TeamGridSkeleton /> : isError ? (
        <ErrorState message="Failed to load teams" onRetry={() => refetch()} />
      ) : teamList.length === 0 ? (
        <PlaceholderRoom placeholder={<TeamGridSkeleton />}>
          {filtering ? (
            <p className="py-8 text-center text-sm text-muted-foreground">No teams match &quot;{q}&quot;.</p>
          ) : view === "archived" ? (
            <EmptyState icon={Archive} title="No archived teams" description="Archived teams appear here and can be restored." />
          ) : (
            <EmptyState icon={Users} title="No teams yet" description={canCreate ? "Create a team to organize your domains and inboxes." : "You are not in any team yet. Ask an admin to add you."}>
              {canCreate && (
                <div className="mt-5">
                  <CreateTeamDialog orgId={currentOrg.id} canAssignDomains={perms.can("org.domains.manage")} />
                </div>
              )}
            </EmptyState>
          )}
        </PlaceholderRoom>
      ) : (
        <>
          <div className="hidden sm:block rounded-xl border overflow-hidden">
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="text-xs font-medium">Team</TableHead>
                  <TableHead className="text-xs font-medium text-right">Members</TableHead>
                  <TableHead className="text-xs font-medium text-right">Domains</TableHead>
                  <TableHead className="text-xs font-medium text-right">Inboxes</TableHead>
                  <TableHead className="text-xs font-medium">Created</TableHead>
                  <TableHead className="text-xs font-medium w-[60px]"><span className="sr-only">Open</span></TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {teamList.map((t) => (
                  <TeamTableRow key={t.id} team={t} onSelect={() => { setSelectedTeam(t); setTab("members"); }} />
                ))}
              </TableBody>
            </Table>
          </div>
          <div className="sm:hidden rounded-xl border divide-y">
            {teamList.map((t) => (
              <TeamMobileRow key={t.id} team={t} onSelect={() => { setSelectedTeam(t); setTab("members"); }} />
            ))}
          </div>
          <Pagination page={page} totalPages={teamsData?.total_pages ?? 1} onPageChange={setPage} />
        </>
      )}
    </div>
  );
}

/* ── Desktop table row ── */

function TeamTableRow({ team, onSelect }: { team: Team; onSelect: () => void }) {
  return (
    <TableRow
      className="group cursor-pointer"
      onClick={onSelect}
      role="button"
      tabIndex={0}
      onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); onSelect(); } }}
    >
      <TableCell>
        <div className="flex items-center gap-2.5">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-primary/10 text-xs font-bold text-primary" aria-hidden="true">
            {team.name.charAt(0).toUpperCase()}
          </div>
          <div className="min-w-0">
            <p className="text-sm font-medium truncate group-hover:text-primary transition-colors duration-150">{team.name}</p>
            <p className="text-[11px] text-muted-foreground font-mono truncate">{team.slug}</p>
          </div>
        </div>
      </TableCell>
      <TableCell className="text-right">
        <span className="text-sm tabular-nums">{team.member_count ?? 0}</span>
      </TableCell>
      <TableCell className="text-right">
        <span className="text-sm tabular-nums">{team.domain_count ?? 0}</span>
      </TableCell>
      <TableCell className="text-right">
        <span className="text-sm tabular-nums">{team.active_inboxes ?? 0}</span>
      </TableCell>
      <TableCell>
        <span className="text-xs text-muted-foreground">{timeAgo(team.created_at)}</span>
      </TableCell>
      <TableCell>
        <ArrowRight className="h-4 w-4 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150" aria-hidden="true" />
      </TableCell>
    </TableRow>
  );
}

/* ── Mobile stacked row ── */

function TeamMobileRow({ team, onSelect }: { team: Team; onSelect: () => void }) {
  return (
    <div
      className="px-4 py-3 space-y-1.5 cursor-pointer group hover:bg-muted/40 transition-colors duration-150"
      onClick={onSelect}
      role="button"
      tabIndex={0}
      onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); onSelect(); } }}
      aria-label={`Open team ${team.name}`}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-primary/10 text-xs font-bold text-primary" aria-hidden="true">
            {team.name.charAt(0).toUpperCase()}
          </div>
          <div className="min-w-0">
            <p className="text-sm font-medium truncate group-hover:text-primary transition-colors duration-150">{team.name}</p>
            <p className="text-[11px] text-muted-foreground font-mono truncate">{team.slug}</p>
          </div>
        </div>
        <ArrowRight className="h-4 w-4 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150 shrink-0" aria-hidden="true" />
      </div>
      <div className="flex items-center gap-3 text-xs text-muted-foreground pl-[42px] tabular-nums">
        <span>{team.member_count ?? 0} members</span>
        <span>{team.domain_count ?? 0} domains</span>
        <span>{team.active_inboxes ?? 0} active</span>
        <span className="ml-auto">{timeAgo(team.created_at)}</span>
      </div>
    </div>
  );
}


function CreateTeamDialog({ orgId, canAssignDomains }: { orgId: string; canAssignDomains: boolean }) {
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [open, setOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [initialMembers, setInitialMembers] = useState<{ email: string; display_name: string; role: string }[]>([]);
  const [memberSearch, setMemberSearch] = useState("");
  const [suggestions, setSuggestions] = useState<{ user_id: string; email: string; display_name: string }[]>([]);
  const [showSuggestions, setShowSuggestions] = useState(false);
  const [suggestionsLoading, setSuggestionsLoading] = useState(false);
  const suggestionsRef = useRef<HTMLDivElement>(null);
  const memberInputRef = useRef<HTMLInputElement>(null);
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const qc = useQueryClient();
  const fetchTeams = useOrgStore((s) => s.fetchTeams);
  const { teamRoles } = useRoles();

  // Domain selection state
  const [selectedDomains, setSelectedDomains] = useState<{ id: string; name: string; accessLevel: string }[]>([]);
  const [domainSearch, setDomainSearch] = useState("");

  // Fetch verified domains
  // Assigning domains needs org.domains.manage; load every page so no
  // verified domain is missing from the picker.
  const { data: domainsData } = useQuery({
    queryKey: ["domains-all", orgId],
    queryFn: () => listAll<Domain>(`/orgs/${orgId}/domains`),
    enabled: open && canAssignDomains,
  });
  // Every team name, for the duplicate check (the list page shows one page).
  const { data: allTeams } = useQuery({
    queryKey: ["teams-all-names", orgId],
    queryFn: () => listAll<Team>(`/orgs/${orgId}/teams`),
    enabled: open,
  });
  const existingTeams = (allTeams ?? []).map((t) => t.name);
  const verifiedDomains = (domainsData ?? []).filter((d) => d.mx_verified && d.txt_verified);
  const availableDomains = verifiedDomains.filter((d) => !selectedDomains.some((s) => s.id === d.id));
  const filteredAvailableDomains = domainSearch
    ? availableDomains.filter((d) => d.domain_name.toLowerCase().includes(domainSearch.toLowerCase()))
    : availableDomains;

  const slug = name.trim().toLowerCase().replace(/[^a-z0-9\s-]/g, "").replace(/\s+/g, "-").replace(/-+/g, "-");
  const nameValid = name.trim().length >= 2;
  const isDuplicate = existingTeams.some((t) => t.toLowerCase() === name.trim().toLowerCase());

  // Debounced member search
  const searchMembers = useCallback(async (query: string) => {
    if (!query || query.length < 1) { setSuggestions([]); setShowSuggestions(false); return; }
    setSuggestionsLoading(true);
    try {
      const results = await api.get<{ user_id: string; email: string; display_name: string }[]>(
        `/orgs/${orgId}/members/search`, { q: query }
      );
      const addedEmails = new Set(initialMembers.map((m) => m.email));
      setSuggestions((results ?? []).filter((r) => !addedEmails.has(r.email)));
      setShowSuggestions(true);
    } catch { setSuggestions([]); }
    finally { setSuggestionsLoading(false); }
  }, [orgId, initialMembers]);

  useEffect(() => {
    if (debounceRef.current) clearTimeout(debounceRef.current);
    debounceRef.current = setTimeout(() => searchMembers(memberSearch), 300);
    return () => { if (debounceRef.current) clearTimeout(debounceRef.current); };
  }, [memberSearch, searchMembers]);

  useEffect(() => {
    const handleClick = (e: MouseEvent) => {
      if (suggestionsRef.current && !suggestionsRef.current.contains(e.target as Node) &&
          memberInputRef.current && !memberInputRef.current.contains(e.target as Node)) {
        setShowSuggestions(false);
      }
    };
    document.addEventListener("mousedown", handleClick);
    return () => document.removeEventListener("mousedown", handleClick);
  }, []);

  const addMember = (s: { email: string; display_name: string }) => {
    setInitialMembers((prev) => [...prev, { email: s.email, display_name: s.display_name, role: "member" }]);
    setMemberSearch("");
    setSuggestions([]);
    setShowSuggestions(false);
  };

  const removeMember = (email: string) => {
    setInitialMembers((prev) => prev.filter((m) => m.email !== email));
  };

  const changeMemberRole = (email: string, role: string) => {
    setInitialMembers((prev) => prev.map((m) => m.email === email ? { ...m, role } : m));
  };

  const create = async () => {
    if (!nameValid) return;
    setCreating(true);
    try {
      const payload: Record<string, unknown> = { name: name.trim() };
      if (description.trim()) payload.description = description.trim();
      if (initialMembers.length > 0) {
        payload.members = initialMembers.map((m) => ({ email: m.email, role: m.role }));
      }
      if (selectedDomains.length > 0) {
        payload.domains = selectedDomains.map((d) => ({ domain_id: d.id, access_level: d.accessLevel }));
      }
      await api.post(`/orgs/${orgId}/teams`, payload);
      qc.invalidateQueries({ queryKey: ["teams"] });
      qc.invalidateQueries({ queryKey: ["teams-all-names", orgId] });
      fetchTeams(orgId);
      // The creator becomes the new team's lead: reload team roles.
      useOrgStore.getState().fetchRole(orgId).catch(() => {});
      toast.success("Team created");
      setOpen(false);
      setName("");
      setDescription("");
      setInitialMembers([]);
      setSelectedDomains([]);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed");
    } finally {
      setCreating(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setName(""); setDescription(""); setInitialMembers([]); setSelectedDomains([]); setMemberSearch(""); setDomainSearch(""); } }}>
      <DialogTrigger asChild>
        <Button className="gap-2"><Plus className="h-4 w-4" /> Create Team</Button>
      </DialogTrigger>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>Create a team</DialogTitle>
          <DialogDescription>Teams let you group members and assign domains so the right people have access to the right inboxes.</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="new-team-name">Team name</Label>
            <Input id="new-team-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Engineering, Marketing, Support" onKeyDown={(e) => e.key === "Enter" && !isDuplicate && nameValid && create()} />
            {name.trim() && !nameValid && (
              <p className="text-xs text-destructive">Name must be at least 2 characters</p>
            )}
            {isDuplicate && (
              <p className="text-xs text-destructive">A team with this name already exists</p>
            )}
            {slug && nameValid && !isDuplicate && (
              <p className="text-xs text-muted-foreground">Slug: <span className="font-mono">{slug}</span></p>
            )}
          </div>

          <div className="space-y-2">
            <Label htmlFor="new-team-description">Description <span className="text-muted-foreground font-normal">(optional)</span></Label>
            <Input id="new-team-description" value={description} onChange={(e) => setDescription(e.target.value)} placeholder="What does this team do?" />
          </div>

          {/* Initial Members */}
          <div className="border-t pt-4 space-y-3">
            <div className="space-y-1">
              <Label>Initial Members <span className="text-muted-foreground font-normal">(optional)</span></Label>
              <p className="text-xs text-muted-foreground">You&apos;ll be added as team lead automatically. Add other members here.</p>
            </div>

            {/* Added members list */}
            {initialMembers.length > 0 && (
              <div className="space-y-1.5">
                {initialMembers.map((m) => (
                  <div key={m.email} className="flex items-center gap-2 rounded-lg border px-3 py-2">
                    <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-muted text-xs font-semibold text-muted-foreground">
                      {(m.display_name || m.email).charAt(0).toUpperCase()}
                    </div>
                    <div className="min-w-0 flex-1">
                      <p className="text-sm font-medium truncate">{m.display_name || m.email}</p>
                      <p className="text-[11px] text-muted-foreground truncate">{m.email}</p>
                    </div>
                    <Select value={m.role} onValueChange={(r) => changeMemberRole(m.email, r)}>
                      <SelectTrigger className="w-24 h-7 text-xs"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        {teamRoles.map((r) => <SelectItem key={r.value} value={r.value}>{r.label}</SelectItem>)}
                      </SelectContent>
                    </Select>
                    <Button variant="ghost" size="icon" className="h-7 w-7 shrink-0 text-muted-foreground hover:text-destructive" aria-label="Remove member" onClick={() => removeMember(m.email)}>
                      <CircleX className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
            )}

            {/* Member search */}
            <div className="relative">
              <Input
                ref={memberInputRef}
                value={memberSearch}
                onChange={(e) => setMemberSearch(e.target.value)}
                onFocus={() => { if (suggestions.length > 0) setShowSuggestions(true); }}
                placeholder="Search org members to add..."
                aria-label="Search org members to add"
                autoComplete="off"
              />
              {showSuggestions && (
                <div ref={suggestionsRef} className="absolute z-50 mt-1 w-full rounded-md border bg-popover shadow-lg max-h-40 overflow-auto">
                  {suggestionsLoading ? (
                    <div className="flex items-center justify-center py-3"><LoaderCircle className="h-4 w-4 animate-spin text-muted-foreground" /></div>
                  ) : suggestions.length === 0 ? (
                    <div className="px-3 py-3 text-sm text-muted-foreground text-center">No matching members</div>
                  ) : (
                    suggestions.map((s) => (
                      <button key={s.user_id} type="button" className="flex items-center gap-3 w-full px-3 py-2 text-left hover:bg-accent transition-colors duration-150 cursor-pointer"
                        onMouseDown={(e) => { e.preventDefault(); addMember(s); }}>
                        <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-muted text-xs font-semibold text-muted-foreground">
                          {(s.display_name || s.email).charAt(0).toUpperCase()}
                        </div>
                        <div className="min-w-0 flex-1">
                          <p className="text-sm font-medium truncate">{s.display_name || "—"}</p>
                          <p className="text-xs text-muted-foreground truncate">{s.email}</p>
                        </div>
                      </button>
                    ))
                  )}
                </div>
              )}
            </div>
          </div>

          {/* Domains */}
          {canAssignDomains && <div className="border-t pt-4 space-y-3">
            <div className="space-y-1">
              <Label>Domains <span className="text-muted-foreground font-normal">(optional)</span></Label>
              <p className="text-xs text-muted-foreground">Assign verified domains to this team for inbox creation.</p>
            </div>

            {/* Selected domains */}
            {selectedDomains.length > 0 && (
              <div className="space-y-1.5">
                {selectedDomains.map((d) => (
                  <div key={d.id} className="flex items-center gap-2 rounded-lg border px-3 py-2">
                    <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-muted">
                      <Globe className="h-3.5 w-3.5 text-muted-foreground" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <p className="text-sm font-medium font-mono truncate">{d.name}</p>
                    </div>
                    <Select value={d.accessLevel} onValueChange={(v) => setSelectedDomains((prev) => prev.map((s) => s.id === d.id ? { ...s, accessLevel: v } : s))}>
                      <SelectTrigger className="w-[120px] h-7 text-xs"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="full">Full</SelectItem>
                        <SelectItem value="create_inbox">Create Inbox</SelectItem>
                        <SelectItem value="read_only">Read Only</SelectItem>
                      </SelectContent>
                    </Select>
                    <Button variant="ghost" size="icon" className="h-7 w-7 shrink-0 text-muted-foreground hover:text-destructive" aria-label="Remove domain" onClick={() => setSelectedDomains((prev) => prev.filter((s) => s.id !== d.id))}>
                      <CircleX className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
            )}

            {/* Domain search / add */}
            {availableDomains.length > 0 ? (
              <div className="relative">
                <Input
                  value={domainSearch}
                  onChange={(e) => setDomainSearch(e.target.value)}
                  placeholder="Search verified domains to assign..."
                  aria-label="Search verified domains to assign"
                  autoComplete="off"
                />
                {(domainSearch || filteredAvailableDomains.length <= 6) && filteredAvailableDomains.length > 0 && (
                  <div className="mt-1.5 flex flex-wrap gap-1.5">
                    {filteredAvailableDomains.slice(0, 8).map((d) => (
                      <button
                        key={d.id}
                        type="button"
                        className="inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-mono hover:bg-accent transition-colors duration-150 cursor-pointer"
                        onClick={() => { setSelectedDomains((prev) => [...prev, { id: d.id, name: d.domain_name, accessLevel: "full" }]); setDomainSearch(""); }}
                      >
                        <Globe className="h-3 w-3 text-muted-foreground" />
                        {d.domain_name}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            ) : verifiedDomains.length > 0 && selectedDomains.length === verifiedDomains.length ? (
              <p className="text-xs text-muted-foreground">All verified domains have been selected.</p>
            ) : (
              <p className="text-xs text-muted-foreground">No verified domains available to assign.</p>
            )}
          </div>}

          <Button onClick={create} className="w-full" disabled={!nameValid || isDuplicate || creating}>
            {creating ? "Creating…" : `Create Team${initialMembers.length > 0 || selectedDomains.length > 0 ? " with" : ""}${initialMembers.length > 0 ? ` ${initialMembers.length} member${initialMembers.length !== 1 ? "s" : ""}` : ""}${initialMembers.length > 0 && selectedDomains.length > 0 ? " and" : ""}${selectedDomains.length > 0 ? ` ${selectedDomains.length} domain${selectedDomains.length !== 1 ? "s" : ""}` : ""}`}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
