"use client";

import { useState, type ReactNode } from "react";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { copyToClipboard } from "@/lib/clipboard";
import { timeAgo } from "@/lib/time";
import { useOrgStore } from "@/stores/org-store";
import { usePermissions } from "@/hooks/use-permissions";
import { pickTeam, teamsWith } from "@/lib/permissions";
import { clampPage } from "@/lib/pagination";
import {
  webhookHealth, failureStreakLabel, disableWarning, rotationOverlapActive,
  rotateSecretBody, createWebhookBody, updateWebhookBody, ROTATION_OVERLAP_HOURS,
  canEnableWebhook,
} from "@/lib/webhook-health";
import { SecretUnavailableNotice } from "@/components/webhooks/secret-unavailable-notice";
import { TeamSwitcher } from "@/components/layout/team-switcher";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Badge } from "@/components/ui/badge";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "sonner";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { NoTeamState } from "@/components/no-team-state";
import { ConfirmDialog } from "@/components/confirm-dialog";
import {
  AlertCircle, AlertTriangle, CheckCircle2, ChevronDown, ChevronRight,
  Clock, Code2, Copy, Inbox, KeyRound, Link2, Mail, Pencil,
  Plus, Power, ShieldCheck, Trash2, Webhook as WebhookIcon, XCircle,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import type { Webhook, PaginatedResponse } from "@/types";

/** Icon tint for a webhook row: red while failing, muted when off. */
function rowTint(w: Webhook): { bg: string; fg: string } {
  if (!w.active) return { bg: "bg-muted", fg: "text-muted-foreground" };
  const state = webhookHealth(w).state;
  return state === "failing" || state === "secret-unavailable"
    ? { bg: "bg-destructive/10", fg: "text-destructive" }
    : { bg: "bg-primary/10", fg: "text-primary" };
}

interface DeliveryLog {
  id: string;
  event: string;
  response_status?: number;
  response_time_ms?: number;
  success: boolean;
  attempt: number;
  created_at: string;
}

const EVENT_INFO: { key: string; label: string; description: string; icon: LucideIcon; example: string }[] = [
  {
    key: "email.received",
    label: "Email Received",
    description: "Fires when a new email arrives at any inbox in this team.",
    icon: Mail,
    example: '{ "email_id": "...", "inbox_id": "...", "from": "sender@example.com", "subject": "..." }',
  },
  {
    key: "inbox.created",
    label: "Inbox Created",
    description: "Fires when a new temporary inbox is created by a team member.",
    icon: Inbox,
    example: '{ "inbox_id": "...", "address": "abc@domain.com", "domain_assignment_id": "..." }',
  },
  {
    key: "inbox.expired",
    label: "Inbox Expired",
    description: "Fires when an inbox reaches its TTL and expires.",
    icon: Clock,
    example: '{ "inbox_id": "...", "address": "abc@domain.com", "expired_at": "..." }',
  },
];

function isValidWebhookUrl(url: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "https:";
  } catch {
    return false;
  }
}

export default function WebhooksPage() {
  const { currentOrg, currentTeam, teams } = useOrgStore();
  const perms = usePermissions();
  const qc = useQueryClient();
  const [pageState, setPageState] = useState<{ teamId: string | null; page: number }>({ teamId: null, page: 1 });
  const [expandedId, setExpandedId] = useState<string | null>(null);

  // Team leads reach this page through their team role; org admins through
  // the org-level fallback. Only teams the user may view are offered.
  const allowedTeams = teamsWith(perms.ctx, teams, "team.webhooks.view");
  const team = pickTeam(allowedTeams, currentTeam);
  const canManage = perms.canTeam(team?.id, "team.webhooks.manage");
  // Paging restarts when the team changes.
  const page = pageState.teamId === (team?.id ?? null) ? pageState.page : 1;
  const setPage = (p: number) => setPageState({ teamId: team?.id ?? null, page: p });

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["webhooks", team?.id, page],
    queryFn: () => api.get<PaginatedResponse<Webhook>>(`/orgs/${currentOrg!.id}/teams/${team!.id}/webhooks`, { page: String(page), per_page: "20" }),
    enabled: !!currentOrg && !!team,
  });

  // A delete can empty the last page: step back to the new last page.
  const lastPage = data?.total_pages;
  if (data && lastPage !== undefined && page > 1 && clampPage(page, lastPage) !== page) {
    setPage(clampPage(page, lastPage));
  }

  const toggle = useMutation({
    mutationFn: ({ id, active }: { id: string; active: boolean }) =>
      api.patch(`/orgs/${currentOrg!.id}/teams/${team!.id}/webhooks/${id}`, { active }),
    onSuccess: (_res, { active }) => {
      qc.invalidateQueries({ queryKey: ["webhooks"] });
      toast.success(active ? "Webhook enabled" : "Webhook disabled");
    },
    onError: (err) => toast.error(err instanceof Error ? err.message : "Failed"),
  });

  const remove = useMutation({
    mutationFn: (id: string) => api.del(`/orgs/${currentOrg!.id}/teams/${team!.id}/webhooks/${id}`),
    onMutate: async (id) => {
      await qc.cancelQueries({ queryKey: ["webhooks"] });
      const key = ["webhooks", team?.id, page];
      const prev = qc.getQueryData(key);
      qc.setQueryData(key, (old: PaginatedResponse<Webhook> | undefined) =>
        old ? { ...old, data: old.data.filter((w) => w.id !== id) } : old
      );
      return { prev, key };
    },
    onError: (err, _id, ctx) => {
      if (ctx?.prev) qc.setQueryData(ctx.key, ctx.prev);
      toast.error(err instanceof Error ? err.message : "Failed");
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["webhooks"] }),
    onSuccess: () => toast.success("Webhook deleted"),
  });

  if (!currentOrg || teams.length === 0) return <NoTeamState resource="Webhooks" />;
  if (!perms.loaded) return <WebhookListSkeleton />;
  if (!team) return <div className="flex items-center justify-center min-h-[50vh]"><p className="text-muted-foreground">You don&apos;t have permission to access this page.</p></div>;

  const total = data?.total ?? data?.data?.length ?? 0;
  const activeCount = (data?.data ?? []).filter((w) => w.active).length;
  const failingCount = (data?.data ?? []).filter((w) => w.active && webhookHealth(w).streak > 0).length;
  const autoDisabledCount = (data?.data ?? []).filter((w) => !w.active && !!w.disabled_reason && !w.secret_unavailable).length;
  const unreadableCount = (data?.data ?? []).filter((w) => w.secret_unavailable).length;

  return (
    <div className="space-y-6">
      {/* Header */}
      <header className="flex items-start justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Link2 className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">Webhooks</h1>
            <p className="text-sm text-muted-foreground tabular-nums">
              {total > 0
                ? `${total} ${total === 1 ? "webhook" : "webhooks"} · ${activeCount} active${failingCount > 0 ? `, ${failingCount} failing` : ""}${autoDisabledCount > 0 ? `, ${autoDisabledCount} auto-disabled` : ""}${unreadableCount > 0 ? `, ${unreadableCount} with an unreadable secret` : ""} · ${team.name}`
                : `HTTP callbacks for events in ${team.name}.`}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2 flex-wrap justify-end">
          <TeamSwitcher teams={allowedTeams} value={team} />
          {canManage && <CreateWebhookDialog orgId={currentOrg.id} teamId={team.id} />}
        </div>
      </header>

      <SignatureHelp />

      {isError ? <ErrorState message="Failed to load webhooks" onRetry={() => refetch()} /> :
      isLoading ? <WebhookListSkeleton /> : (
      <>
        {(!data?.data || data.data.length === 0) ? (
          <EmptyState icon={WebhookIcon} title="No webhooks" description={canManage ? "Add a webhook to receive event notifications via HTTP POST when emails arrive or inboxes change." : "This team has no webhooks yet. A team lead or org admin can add one."} />
        ) : (
          <div className="space-y-3">
            {/* Desktop: table */}
            <div className="hidden sm:block rounded-xl border overflow-hidden">
              <Table>
                <TableHeader>
                  <TableRow className="hover:bg-transparent">
                    <TableHead className="text-xs font-medium">Endpoint</TableHead>
                    <TableHead className="text-xs font-medium">Status</TableHead>
                    <TableHead className="text-xs font-medium">Events</TableHead>
                    <TableHead className="text-xs font-medium">Last Delivery</TableHead>
                    <TableHead className="text-xs font-medium w-[140px]"><span className="sr-only">Actions</span></TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {data.data.map((w) => (
                    <WebhookTableRow
                      key={w.id}
                      webhook={w}
                      expanded={expandedId === w.id}
                      onToggleExpand={() => setExpandedId(expandedId === w.id ? null : w.id)}
                      onToggleActive={(active) => toggle.mutate({ id: w.id, active })}
                      onDelete={() => remove.mutate(w.id)}
                      orgId={currentOrg.id}
                      teamId={team.id}
                      canManage={canManage}
                    />
                  ))}
                </TableBody>
              </Table>
            </div>

            {/* Mobile: stacked rows */}
            <div className="sm:hidden rounded-xl border divide-y">
              {data.data.map((w) => (
                <WebhookMobileRow
                  key={w.id}
                  webhook={w}
                  expanded={expandedId === w.id}
                  onToggleExpand={() => setExpandedId(expandedId === w.id ? null : w.id)}
                  onToggleActive={(active) => toggle.mutate({ id: w.id, active })}
                  onDelete={() => remove.mutate(w.id)}
                  orgId={currentOrg.id}
                  teamId={team.id}
                  canManage={canManage}
                />
              ))}
            </div>

            <Pagination page={page} totalPages={data.total_pages} onPageChange={setPage} />
          </div>
        )}
      </>
      )}
    </div>
  );
}

/* ── Status badge ── */

function WebhookStatusBadge({ webhook: w }: { webhook: Webhook }) {
  const h = webhookHealth(w);
  switch (h.state) {
    case "auto-disabled":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px]" title={w.disabled_reason}>
          <Power className="h-2.5 w-2.5" /> Auto-disabled
        </Badge>
      );
    case "disabled":
      return <Badge variant="secondary" className="text-[10px]">Disabled</Badge>;
    case "secret-unavailable":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px]" title="The signing secret cannot be read on this server; deliveries are skipped. Rotate the secret, or configure the ENCRYPTION_KEY it was encrypted with.">
          <KeyRound className="h-2.5 w-2.5" /> Secret unreadable
        </Badge>
      );
    case "failing":
      return (
        <Badge variant="destructive" className="gap-1 text-[10px] tabular-nums" title={disableWarning(h) ?? undefined}>
          <AlertTriangle className="h-2.5 w-2.5" /> Failing · {h.threshold > 0 ? `${h.streak}/${h.threshold}` : h.streak}
        </Badge>
      );
    case "healthy":
      return (
        <Badge variant="success" className="gap-1 text-[10px]">
          <CheckCircle2 className="h-2.5 w-2.5" /> Healthy
        </Badge>
      );
    default:
      return <Badge variant="outline" className="text-[10px]">No deliveries</Badge>;
  }
}

/** Failure streak toward auto-disable, with a warning near the limit. */
function FailureStreakNotice({ webhook: w }: { webhook: Webhook }) {
  const h = webhookHealth(w);
  if (h.state !== "failing") return null;
  const warning = disableWarning(h);
  return (
    <div
      className={cn(
        "rounded-lg border p-3 text-sm flex items-start gap-2",
        warning ? "border-destructive/20 bg-destructive/5" : "border-warning/20 bg-warning/5",
      )}
      role="status"
    >
      <AlertTriangle className={cn("h-4 w-4 mt-0.5 shrink-0", warning ? "text-destructive" : "text-warning")} aria-hidden="true" />
      <div className="space-y-0.5">
        <p className="font-medium tabular-nums">{failureStreakLabel(h)}</p>
        <p className="text-xs text-muted-foreground">
          {warning ?? (h.threshold > 0
            ? `The webhook is disabled automatically after ${h.threshold} consecutive failed deliveries. A successful delivery resets the count.`
            : "A successful delivery resets the count.")}
        </p>
      </div>
    </div>
  );
}

/** Secret problems and an open rotation overlap. */
function SecretNotice({ webhook: w, orgId, teamId, canManage }: { webhook: Webhook; orgId: string; teamId: string; canManage: boolean }) {
  if (w.secret_unavailable) {
    return (
      <SecretUnavailableNotice
        webhook={w}
        rotateAction={canManage ? (
          <RotateSecretDialog
            orgId={orgId}
            teamId={teamId}
            webhook={w}
            trigger={
              <Button variant="outline" size="sm" className="h-8 gap-1">
                <KeyRound className="h-3.5 w-3.5" /> Rotate secret
              </Button>
            }
          />
        ) : undefined}
      />
    );
  }
  if (rotationOverlapActive(w)) {
    return (
      <div className="rounded-lg border p-3 text-xs text-muted-foreground flex items-start gap-2" role="status">
        <KeyRound className="h-4 w-4 shrink-0" aria-hidden="true" />
        <span>
          Secret rotated{w.secret_rotated_at ? ` ${timeAgo(w.secret_rotated_at)}` : ""}. Deliveries are signed with both the new and the previous secret until{" "}
          {new Date(w.previous_secret_expires_at!).toLocaleString()}.
        </span>
      </div>
    );
  }
  return null;
}

/* ── Active toggle ── */

/**
 * Turning a webhook on is confirmed when the dispatcher switched it off: the
 * endpoint was failing, and re-enabling resets its failure budget.
 */
function ActiveToggle({ webhook: w, onToggleActive }: { webhook: Webhook; onToggleActive: (v: boolean) => void }) {
  if (!canEnableWebhook(w)) {
    // The server refuses to turn it on (409) until the secret is rotated.
    return (
      <span title="Rotate the signing secret before turning this webhook on">
        <Switch checked={false} disabled aria-label="Enable (rotate the signing secret first)" size="sm" />
      </span>
    );
  }
  if (!w.active && w.disabled_reason) {
    return (
      <ReEnableButton webhook={w} onConfirm={() => onToggleActive(true)} compact />
    );
  }
  return <Switch checked={w.active} onCheckedChange={onToggleActive} aria-label={w.active ? "Disable" : "Enable"} size="sm" />;
}

function ReEnableButton({ webhook: w, onConfirm, compact = false }: { webhook: Webhook; onConfirm: () => void; compact?: boolean }) {
  return (
    <ConfirmDialog
      trigger={
        <Button variant="outline" size="sm" className={cn("gap-1", compact ? "h-7 px-2 text-xs" : "h-8")}>
          <Power className="h-3.5 w-3.5" /> Re-enable
        </Button>
      }
      title="Re-enable webhook?"
      description={`${w.url} was disabled automatically after repeated failed deliveries. Re-enabling resets its consecutive-failure count and starts delivering events again; make sure the endpoint is fixed first.`}
      onConfirm={onConfirm}
      variant="default"
    />
  );
}

/** Why the dispatcher disabled this webhook, with a way to turn it back on. */
function AutoDisabledNotice({ webhook: w, canManage, onReEnable }: { webhook: Webhook; canManage: boolean; onReEnable: () => void }) {
  // An unreadable secret is explained (with its fix) by SecretNotice;
  // re-enabling would be refused until the secret is rotated.
  if (w.active || !w.disabled_reason || w.secret_unavailable) return null;
  return (
    <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3 text-sm flex items-start gap-2" role="status">
      <Power className="h-4 w-4 mt-0.5 shrink-0 text-destructive" aria-hidden="true" />
      <div className="flex-1 min-w-0 space-y-0.5">
        <p className="font-medium text-destructive">
          Disabled automatically{w.disabled_at ? ` ${timeAgo(w.disabled_at)}` : ""}
        </p>
        <p className="text-xs text-muted-foreground break-words">{w.disabled_reason}</p>
        {w.consecutive_failures > 0 && (
          <p className="text-xs text-muted-foreground tabular-nums">{failureStreakLabel(webhookHealth(w))}</p>
        )}
      </div>
      {canManage && <ReEnableButton webhook={w} onConfirm={onReEnable} />}
    </div>
  );
}

/* ── Signature verification help ── */

const VERIFY_SNIPPET = `import hmac, hashlib, time

def verify(secret: bytes, ts: str, body: bytes, header: str, tolerance=300) -> bool:
    if abs(time.time() - int(ts)) > tolerance:
        return False
    want = hmac.new(secret, ts.encode() + b"." + body, hashlib.sha256).hexdigest()
    # During a secret rotation the header lists one v1= entry per secret:
    # "v1=<new>,v1=<old>". Accept the request if any entry matches.
    sigs = [e.strip()[3:] for e in header.split(",") if e.strip().startswith("v1=")]
    return any(hmac.compare_digest(want, s) for s in sigs)`;

function SignatureHelp() {
  const [open, setOpen] = useState(false);
  return (
    <div className="rounded-xl border">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        className="w-full flex items-center gap-2 px-4 py-3 text-sm font-medium text-left hover:bg-muted/40 transition-colors duration-150 rounded-xl"
      >
        <ShieldCheck className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
        Verifying deliveries
        <span className="text-xs font-normal text-muted-foreground hidden sm:inline">· X-BurnerByte-Signature-V1 with X-BurnerByte-Timestamp</span>
        {open ? <ChevronDown className="h-4 w-4 ml-auto" /> : <ChevronRight className="h-4 w-4 ml-auto" />}
      </button>
      {open && (
        <div className="px-4 pb-4 space-y-3 text-sm animate-in fade-in duration-150">
          <p className="text-muted-foreground">Each delivery is a JSON <span className="font-mono">POST</span> with these headers:</p>
          <dl className="grid gap-1.5 text-xs">
            {[
              ["X-BurnerByte-Event", "Event name, e.g. email.received"],
              ["X-BurnerByte-Delivery-ID", "Same on every retry of one delivery; use it to de-duplicate"],
              ["X-BurnerByte-Timestamp", "Unix seconds at which this attempt was signed"],
              ["X-BurnerByte-Signature-V1", "v1= followed by hex HMAC-SHA256 of timestamp + \".\" + raw body, keyed with the webhook secret. During a rotation overlap: a comma-separated list, v1=<new>,v1=<old>"],
              ["X-BurnerByte-Signature", "Legacy: HMAC of the body only, with the current secret. It does not cover the timestamp, so it cannot stop replays; migrate to V1"],
            ].map(([h, d]) => (
              <div key={h} className="flex flex-col sm:flex-row sm:gap-3">
                <dt className="font-mono shrink-0 sm:w-56">{h}</dt>
                <dd className="text-muted-foreground">{d}</dd>
              </div>
            ))}
          </dl>
          <p className="text-muted-foreground">
            To verify, recompute <span className="font-mono">HMAC-SHA256(secret, timestamp + &quot;.&quot; + raw_body)</span>, compare it in constant time with the hex after <span className="font-mono">v1=</span>, and reject requests whose timestamp is more than a few minutes from your clock. Use the raw request bytes, not re-serialised JSON.
          </p>
          <pre className="rounded-md bg-muted p-3 text-[11px] font-mono overflow-x-auto">{VERIFY_SNIPPET}</pre>
          <p className="text-muted-foreground">
            <span className="font-medium text-foreground">Rotating the secret without dropping events.</span>{" "}
            Rotate with an overlap window: until it ends, the V1 header carries one <span className="font-mono">v1=</span> entry signed with the new secret and one with the old, so a receiver that accepts any matching entry verifies with either. Deploy the new secret to your receiver during the window; the old one stops signing when it ends. A receiver that compares the whole header with a single signature rejects deliveries during the overlap; for such a receiver, rotate without an overlap and update it straight away.
          </p>
          <p className="text-xs text-muted-foreground">Any 2xx counts as success; redirects are not followed. Each webhook shows its consecutive failed deliveries against the auto-disable limit and warns before it is reached; when a webhook is disabled automatically the reason is shown here.</p>
        </div>
      )}
    </div>
  );
}

/* ── Desktop table row ── */

interface WebhookStats {
  total_deliveries: number;
  success_count: number;
  failure_count: number;
  success_rate: number;
  avg_response_time_ms: number;
  last_delivery_at?: string;
}

function WebhookTableRow({ webhook: w, expanded, onToggleExpand, onToggleActive, onDelete, orgId, teamId, canManage }: {
  webhook: Webhook; expanded: boolean; onToggleExpand: () => void; onToggleActive: (v: boolean) => void; onDelete: () => void; orgId: string; teamId: string; canManage: boolean;
}) {
  const { data: stats } = useQuery({
    queryKey: ["webhook-stats", w.id],
    queryFn: () => api.get<WebhookStats>(`/orgs/${orgId}/teams/${teamId}/webhooks/${w.id}/stats`),
    enabled: expanded,
    staleTime: 30000,
  });

  return (
    <>
      <TableRow className={cn("group", !w.active && "opacity-60")}>
        {/* Endpoint */}
        <TableCell>
          <div className="flex items-center gap-2 min-w-0">
            <span className={cn(
              "h-7 w-7 rounded-md flex items-center justify-center shrink-0",
              rowTint(w).bg,
            )}>
              <Link2 className={cn(
                "h-3.5 w-3.5",
                rowTint(w).fg,
              )} />
            </span>
            <span className="font-mono text-sm truncate">{w.url}</span>
          </div>
        </TableCell>

        {/* Status */}
        <TableCell>
          <WebhookStatusBadge webhook={w} />
        </TableCell>

        {/* Events */}
        <TableCell>
          <div className="flex flex-wrap gap-1">
            {w.events?.map((e) => (
              <span key={e} className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                {e.split(".")[1]}
              </span>
            ))}
          </div>
        </TableCell>

        {/* Last delivery */}
        <TableCell>
          {w.last_attempt_at ? (
            <div className="text-xs text-muted-foreground space-y-0.5">
              <span>{timeAgo(w.last_attempt_at)}</span>
              {w.last_status && (
                <span className={cn(
                  "ml-1.5 font-mono tabular-nums",
                  w.last_status >= 200 && w.last_status < 300 ? "text-success" : "text-destructive",
                )}>{w.last_status}</span>
              )}
            </div>
          ) : (
            <span className="text-xs text-muted-foreground">Never</span>
          )}
        </TableCell>

        {/* Actions */}
        <TableCell>
          <div className="flex items-center justify-end gap-1.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity duration-150">
            {canManage && <ActiveToggle webhook={w} onToggleActive={onToggleActive} />}
            <button
              onClick={onToggleExpand}
              className="h-7 w-7 flex items-center justify-center rounded-md hover:bg-muted transition-colors duration-150"
              aria-expanded={expanded}
              aria-label="Toggle delivery logs"
            >
              {expanded ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
            </button>
            {canManage && <RotateSecretDialog orgId={orgId} teamId={teamId} webhook={w} />}
            {canManage && <EditWebhookDialog orgId={orgId} teamId={teamId} webhook={w} />}
            {canManage && (
              <ConfirmDialog
                trigger={<Button variant="ghost" size="sm" className="h-7 w-7 p-0 text-destructive hover:text-destructive" aria-label="Delete"><Trash2 className="h-3.5 w-3.5" /></Button>}
                title="Delete webhook?"
                description={`${w.url} will stop receiving events.`}
                onConfirm={onDelete}
              />
            )}
          </div>
        </TableCell>
      </TableRow>
      {/* An unreadable secret is shown with its fix without expanding. */}
      {w.secret_unavailable && !expanded && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={5} className="pt-0 border-t-0">
            <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />
          </TableCell>
        </TableRow>
      )}
      {/* Expanded: stats + delivery logs */}
      {expanded && (
        <TableRow>
          <TableCell colSpan={5} className="p-0 border-t-0">
            <div className="px-4 py-3 bg-muted/20 animate-in fade-in slide-in-from-top-1 duration-150 space-y-3">
              <AutoDisabledNotice webhook={w} canManage={canManage} onReEnable={() => onToggleActive(true)} />
              <FailureStreakNotice webhook={w} />
              <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />
              {/* Stats summary */}
              {stats && stats.total_deliveries > 0 && (
                <div className="flex items-center gap-4 text-xs text-muted-foreground pb-2 border-b">
                  <span className="tabular-nums"><strong className="text-foreground">{stats.total_deliveries}</strong> deliveries</span>
                  <span className={cn("tabular-nums", stats.success_rate >= 95 ? "text-success" : stats.success_rate >= 80 ? "text-warning" : "text-destructive")}>
                    {stats.success_rate.toFixed(1)}% success
                  </span>
                  <span className="tabular-nums">{Math.round(stats.avg_response_time_ms)}ms avg</span>
                  {stats.failure_count > 0 && (
                    <span className="text-destructive tabular-nums">{stats.failure_count} failed</span>
                  )}
                </div>
              )}
              <DeliveryLogPanel orgId={orgId} teamId={teamId} webhookId={w.id} />
            </div>
          </TableCell>
        </TableRow>
      )}
    </>
  );
}

/* ── Mobile stacked row ── */

function WebhookMobileRow({ webhook: w, expanded, onToggleExpand, onToggleActive, onDelete, orgId, teamId, canManage }: {
  webhook: Webhook; expanded: boolean; onToggleExpand: () => void; onToggleActive: (v: boolean) => void; onDelete: () => void; orgId: string; teamId: string; canManage: boolean;
}) {
  return (
    <div className={cn("px-4 py-3 space-y-2", !w.active && "opacity-60")}>
      {/* Top: URL + status */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className={cn(
            "h-7 w-7 rounded-md flex items-center justify-center shrink-0",
            rowTint(w).bg,
          )}>
            <Link2 className={cn(
              "h-3.5 w-3.5",
              rowTint(w).fg,
            )} />
          </span>
          <span className="font-mono text-sm truncate">{w.url}</span>
        </div>
        <WebhookStatusBadge webhook={w} />
      </div>

      {/* Meta row */}
      <div className="flex items-center gap-3 text-xs text-muted-foreground pl-9">
        <div className="flex flex-wrap gap-1">
          {w.events?.map((e) => (
            <span key={e} className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium">
              {e.split(".")[1]}
            </span>
          ))}
        </div>
        {w.last_attempt_at && (
          <span className="ml-auto shrink-0">{timeAgo(w.last_attempt_at)}</span>
        )}
      </div>

      {/* Actions */}
      <AutoDisabledNotice webhook={w} canManage={canManage} onReEnable={() => onToggleActive(true)} />
      <FailureStreakNotice webhook={w} />
      <SecretNotice webhook={w} orgId={orgId} teamId={teamId} canManage={canManage} />

      <div className="flex items-center gap-1.5 pt-1 border-t">
        {canManage && <ActiveToggle webhook={w} onToggleActive={onToggleActive} />}
        <button
          onClick={onToggleExpand}
          className="h-7 px-2 flex items-center gap-1 rounded-md text-xs text-muted-foreground hover:text-foreground hover:bg-muted transition-colors duration-150"
          aria-expanded={expanded}
        >
          {expanded ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
          Logs
        </button>
        {canManage && (
          <div className="ml-auto flex items-center gap-1">
            <RotateSecretDialog orgId={orgId} teamId={teamId} webhook={w} />
            <EditWebhookDialog orgId={orgId} teamId={teamId} webhook={w} />
            <ConfirmDialog
              trigger={<Button variant="ghost" size="sm" className="h-7 w-7 p-0 text-destructive hover:text-destructive" aria-label="Delete"><Trash2 className="h-3.5 w-3.5" /></Button>}
              title="Delete webhook?"
              description={`${w.url} will stop receiving events.`}
              onConfirm={onDelete}
            />
          </div>
        )}
      </div>

      {/* Expanded delivery logs */}
      {expanded && (
        <div className="border-t pt-2 animate-in fade-in slide-in-from-top-1 duration-150">
          <DeliveryLogPanel orgId={orgId} teamId={teamId} webhookId={w.id} />
        </div>
      )}
    </div>
  );
}

/* ── Delivery log panel ── */

function DeliveryLogPanel({ orgId, teamId, webhookId }: { orgId: string; teamId: string; webhookId: string }) {
  const [logPage, setLogPage] = useState(1);
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["webhook-deliveries", webhookId, logPage],
    queryFn: () => api.get<PaginatedResponse<DeliveryLog>>(
      `/orgs/${orgId}/teams/${teamId}/webhooks/${webhookId}/deliveries`,
      { page: String(logPage), per_page: "10" }
    ),
  });

  if (isLoading) return <div className="py-3 text-xs text-muted-foreground">Loading deliveries…</div>;
  if (isError) return <ErrorState message="Failed to load delivery logs" onRetry={() => refetch()} />;
  if (!data?.data?.length) return <div className="py-3 text-xs text-muted-foreground">No delivery logs yet.</div>;

  return (
    <div className="space-y-2">
      <div className="overflow-x-auto rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="text-[11px]">Time</TableHead>
              <TableHead className="text-[11px]">Event</TableHead>
              <TableHead className="text-[11px]">Status</TableHead>
              <TableHead className="text-[11px]">Latency</TableHead>
              <TableHead className="text-[11px]">Result</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {data.data.map((l) => (
              <TableRow key={l.id}>
                <TableCell className="text-xs text-muted-foreground">{timeAgo(l.created_at)}</TableCell>
                <TableCell>
                  <span className="inline-flex items-center rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                    {l.event.split(".")[1]}
                  </span>
                </TableCell>
                <TableCell className={cn(
                  "text-xs font-mono tabular-nums",
                  l.response_status && l.response_status >= 200 && l.response_status < 300 ? "text-success" : l.response_status ? "text-destructive" : "text-muted-foreground",
                )}>
                  {l.response_status ?? "timeout"}
                </TableCell>
                <TableCell className="text-xs tabular-nums text-muted-foreground">
                  {l.response_time_ms != null ? `${l.response_time_ms}ms` : "—"}
                </TableCell>
                <TableCell>
                  {l.success
                    ? <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-label="Success" />
                    : <XCircle className="h-3.5 w-3.5 text-destructive" aria-label="Failed" />
                  }
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      {(data.total_pages ?? 1) > 1 && <Pagination page={logPage} totalPages={data.total_pages} onPageChange={setLogPage} />}
    </div>
  );
}

/* ── Skeleton ── */

function WebhookListSkeleton() {
  return (
    <div className="rounded-xl border overflow-hidden">
      <div className="divide-y">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="flex items-center gap-4 px-4 py-3">
            <Skeleton className="h-7 w-7 rounded-md shrink-0" />
            <Skeleton className="h-4 w-48" />
            <Skeleton className="h-5 w-16 rounded-full ml-4" />
            <div className="flex gap-1 ml-4">
              <Skeleton className="h-4 w-14 rounded-full" />
              <Skeleton className="h-4 w-12 rounded-full" />
            </div>
            <Skeleton className="h-4 w-16 ml-auto" />
          </div>
        ))}
      </div>
    </div>
  );
}

/* ── Event card (for create/edit dialogs) ── */

function EventCard({ info, selected, onToggle }: { info: typeof EVENT_INFO[number]; selected: boolean; onToggle: () => void }) {
  const [showExample, setShowExample] = useState(false);
  const Icon = info.icon;

  return (
    <div className={cn(
      "rounded-lg border p-3 transition-colors duration-150",
      selected ? "border-primary/40 bg-primary/5" : "border-border hover:bg-muted/40",
    )}>
      <label className="flex items-start gap-3 cursor-pointer">
        <div className="flex items-center justify-center h-8 w-8 rounded-md bg-muted shrink-0 mt-0.5" aria-hidden="true">
          <Icon className="h-4 w-4 text-muted-foreground" />
        </div>
        <div className="flex-1 min-w-0">
          <div className="flex items-center gap-2">
            <span className="text-sm font-medium">{info.label}</span>
            <Badge variant="outline" className="text-[10px] font-mono ml-auto shrink-0">{info.key}</Badge>
          </div>
          <p className="text-xs text-muted-foreground mt-1">{info.description}</p>
        </div>
        <Switch checked={selected} onCheckedChange={onToggle} className="mt-1 shrink-0" aria-label={`Subscribe to ${info.label}`} />
      </label>
      <button
        type="button"
        onClick={() => setShowExample(!showExample)}
        className="ml-11 mt-2 inline-flex items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground transition-colors duration-150 rounded focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        aria-expanded={showExample}
      >
        <Code2 className="h-3 w-3" aria-hidden="true" />
        {showExample ? "Hide" : "Show"} example payload
        {showExample ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
      </button>
      {showExample && (
        <pre className="ml-11 mt-1.5 rounded-md bg-muted p-2 text-[11px] font-mono text-muted-foreground overflow-x-auto whitespace-pre-wrap break-all">
          {info.example}
        </pre>
      )}
    </div>
  );
}

/* ── URL input ── */

function UrlInput({ url, onChange }: { url: string; onChange: (v: string) => void }) {
  const showError = url.length > 0 && !isValidWebhookUrl(url);

  return (
    <div className="space-y-2">
      <Label>Endpoint URL</Label>
      <Input
        value={url}
        onChange={(e) => onChange(e.target.value)}
        placeholder="https://your-server.com/webhooks/burnerbyte"
        type="url"
        className={showError ? "border-destructive focus-visible:ring-destructive" : ""}
      />
      {showError && (
        <p className="text-xs text-destructive flex items-center gap-1">
          <AlertCircle className="h-3 w-3" />
          URL must use https:// (required for signature verification)
        </p>
      )}
      <p className="text-[11px] text-muted-foreground">Payloads are signed with HMAC-SHA256 over the timestamp and body (X-BurnerByte-Signature-V1). Localhost and private IPs are blocked.</p>
    </div>
  );
}

/* ── Event selector ── */

function EventSelector({ events, onToggle }: { events: string[]; onToggle: (event: string) => void }) {
  return (
    <div className="space-y-3">
      <div>
        <Label className="text-sm font-medium">Events</Label>
        <p className="text-xs text-muted-foreground mt-0.5">Which events should trigger a delivery.</p>
      </div>
      <div className="space-y-2">
        {EVENT_INFO.map((info) => (
          <EventCard key={info.key} info={info} selected={events.includes(info.key)} onToggle={() => onToggle(info.key)} />
        ))}
      </div>
      {events.length === 0 && (
        <p className="text-xs text-destructive flex items-center gap-1">
          <AlertCircle className="h-3 w-3" /> Select at least one event
        </p>
      )}
    </div>
  );
}

/* ── Create dialog ── */

function CreateWebhookDialog({ orgId, teamId }: { orgId: string; teamId: string }) {
  const [url, setUrl] = useState("");
  const [events, setEvents] = useState<string[]>(["email.received"]);
  const [open, setOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<string | null>(null);
  const qc = useQueryClient();

  const toggleEvent = (event: string) =>
    setEvents((prev) => prev.includes(event) ? prev.filter((e) => e !== event) : [...prev, event]);

  const copySecret = () => {
    if (secret) { copyToClipboard(secret); toast.success("Secret copied"); }
  };

  const urlValid = isValidWebhookUrl(url);
  const canSubmit = urlValid && events.length > 0 && !creating;

  const create = async () => {
    if (!canSubmit) return;
    setCreating(true);
    try {
      const res = await api.post<Webhook>(`/orgs/${orgId}/teams/${teamId}/webhooks`, createWebhookBody(url, events));
      qc.invalidateQueries({ queryKey: ["webhooks"] });
      setSecret(res.secret ?? null);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed");
    } finally {
      setCreating(false);
    }
  };

  const close = () => { setOpen(false); setSecret(null); setUrl(""); setEvents(["email.received"]); };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) close(); else setOpen(true); }}>
      <DialogTrigger asChild>
        <Button className="gap-2"><Plus className="h-4 w-4" /> Add Webhook</Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{secret ? "Webhook Created" : "Create a webhook"}</DialogTitle>
          {!secret && <DialogDescription>We&apos;ll send an HTTP POST to your URL when selected events occur.</DialogDescription>}
        </DialogHeader>
        {secret ? (
          <div className="space-y-4">
            <div className="rounded-lg border border-warning/20 bg-warning/5 p-3 text-sm text-warning flex items-start gap-2">
              <AlertTriangle className="h-4 w-4 mt-0.5 shrink-0" />
              <span>Copy this signing secret now. It won&apos;t be shown again.</span>
            </div>
            <button onClick={copySecret} className="w-full rounded-md bg-muted border p-3 text-left font-mono text-sm break-all hover:bg-muted/80 transition-colors duration-150 group">
              {secret}
              <Copy className="inline-block ml-2 h-3.5 w-3.5 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150" />
            </button>
            <p className="text-xs text-muted-foreground">Use this secret to verify the <span className="font-mono">X-BurnerByte-Signature-V1</span> header: HMAC-SHA256 of <span className="font-mono">X-BurnerByte-Timestamp + &quot;.&quot; + body</span>. Reject stale timestamps to block replays.</p>
            <Button onClick={close} className="w-full">Done</Button>
          </div>
        ) : (
          <div className="space-y-5">
            <UrlInput url={url} onChange={setUrl} />
            <EventSelector events={events} onToggle={toggleEvent} />
            <Button onClick={create} className="w-full" disabled={!canSubmit}>
              {creating ? "Creating…" : "Create Webhook"}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

/* ── Edit dialog ── */

function EditWebhookDialog({ orgId, teamId, webhook }: { orgId: string; teamId: string; webhook: Webhook }) {
  const [url, setUrl] = useState(webhook.url);
  const [events, setEvents] = useState<string[]>(webhook.events ?? []);
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const qc = useQueryClient();

  const toggleEvent = (event: string) =>
    setEvents((prev) => prev.includes(event) ? prev.filter((e) => e !== event) : [...prev, event]);

  const urlValid = isValidWebhookUrl(url);
  const canSubmit = urlValid && events.length > 0 && !saving;

  const save = async () => {
    if (!canSubmit) return;
    setSaving(true);
    try {
      await api.patch(`/orgs/${orgId}/teams/${teamId}/webhooks/${webhook.id}`, updateWebhookBody(webhook, url, events));
      qc.invalidateQueries({ queryKey: ["webhooks"] });
      toast.success("Webhook updated");
      setOpen(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to update webhook");
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (v) { setUrl(webhook.url); setEvents(webhook.events ?? []); } }}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="sm" className="h-7 w-7 p-0" aria-label="Edit webhook"><Pencil className="h-3.5 w-3.5" /></Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Edit webhook</DialogTitle>
          <DialogDescription>Update the endpoint URL or subscribed events.</DialogDescription>
        </DialogHeader>
        <div className="space-y-5">
          {/* Status banner */}
          <EditStatusBanner webhook={webhook} />

          <UrlInput url={url} onChange={setUrl} />
          <EventSelector events={events} onToggle={toggleEvent} />

          <Button onClick={save} className="w-full" disabled={!canSubmit}>
            {saving ? "Saving…" : "Save Changes"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function EditStatusBanner({ webhook }: { webhook: Webhook }) {
  const h = webhookHealth(webhook);
  const tone =
    h.state === "disabled" ? "bg-muted text-muted-foreground" :
    h.state === "healthy" ? "bg-success/10 text-success" :
    h.state === "idle" ? "bg-muted text-muted-foreground" :
    "bg-destructive/10 text-destructive";
  const Icon =
    h.state === "disabled" || h.state === "auto-disabled" ? XCircle :
    h.state === "healthy" ? CheckCircle2 :
    h.state === "idle" ? Link2 :
    h.state === "secret-unavailable" ? KeyRound : AlertTriangle;
  const label =
    h.state === "auto-disabled" ? `Auto-disabled: ${webhook.disabled_reason}` :
    h.state === "disabled" ? "Disabled" :
    h.state === "secret-unavailable" ? "Signing secret cannot be read on this server; deliveries are skipped until it is rotated" :
    h.state === "failing" ? `Failing: ${failureStreakLabel(h)}` :
    h.state === "healthy" ? "Healthy" : "No deliveries yet";
  return (
    <div className={cn("flex items-center gap-2 rounded-lg px-3 py-2 text-sm", tone)}>
      <Icon className="h-4 w-4 shrink-0" />
      <span className="font-medium">{label}</span>
    </div>
  );
}

/* ── Rotate secret dialog ── */

function overlapLabel(hours: number): string {
  if (hours === 0) return "No overlap";
  if (hours < 24) return `${hours} hour${hours === 1 ? "" : "s"}`;
  const days = hours / 24;
  return `${days} day${days === 1 ? "" : "s"}`;
}

function RotateSecretDialog({ orgId, teamId, webhook, trigger }: { orgId: string; teamId: string; webhook: Webhook; trigger?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [overlapHours, setOverlapHours] = useState<number>(24);
  const [confirming, setConfirming] = useState(false);
  const [rotating, setRotating] = useState(false);
  const [result, setResult] = useState<Webhook | null>(null);
  const qc = useQueryClient();
  // An unreadable secret cannot sign the overlap, and the server refuses one.
  const allowOverlap = !webhook.secret_unavailable;
  const hours = allowOverlap ? overlapHours : 0;

  const close = () => { setOpen(false); setConfirming(false); setResult(null); setOverlapHours(24); };

  const rotate = async () => {
    setRotating(true);
    try {
      const res = await api.post<Webhook>(
        `/orgs/${orgId}/teams/${teamId}/webhooks/${webhook.id}/rotate-secret`,
        rotateSecretBody(hours),
      );
      qc.invalidateQueries({ queryKey: ["webhooks"] });
      setResult(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to rotate the secret");
    } finally {
      setRotating(false);
      setConfirming(false);
    }
  };

  const copy = () => {
    if (result?.secret) { copyToClipboard(result.secret); toast.success("Secret copied"); }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) close(); else setOpen(true); }}>
      <DialogTrigger asChild>
        {trigger ?? (
          <Button variant="ghost" size="sm" className="h-7 w-7 p-0" aria-label="Rotate signing secret" title="Rotate signing secret">
            <KeyRound className="h-3.5 w-3.5" />
          </Button>
        )}
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{result ? "New signing secret" : "Rotate signing secret"}</DialogTitle>
          {!result && (
            <DialogDescription>
              Generates a new secret for <span className="font-mono break-all">{webhook.url}</span>. The new secret is shown once.
            </DialogDescription>
          )}
        </DialogHeader>
        {result?.secret ? (
          <div className="space-y-4">
            <div className="rounded-lg border border-warning/20 bg-warning/5 p-3 text-sm text-warning flex items-start gap-2">
              <AlertTriangle className="h-4 w-4 mt-0.5 shrink-0" />
              <span>Copy this signing secret now. It won&apos;t be shown again.</span>
            </div>
            <button onClick={copy} className="w-full rounded-md bg-muted border p-3 text-left font-mono text-sm break-all hover:bg-muted/80 transition-colors duration-150 group">
              {result.secret}
              <Copy className="inline-block ml-2 h-3.5 w-3.5 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150" />
            </button>
            <p className="text-xs text-muted-foreground">
              {result.previous_secret_expires_at
                ? `Until ${new Date(result.previous_secret_expires_at).toLocaleString()}, deliveries carry a v1= signature for each secret. Update your receiver before then.`
                : "The previous secret no longer signs deliveries. Update your receiver now."}
              {!webhook.active && " The webhook is still off: turn it on once your receiver has the new secret."}
            </p>
            <Button onClick={close} className="w-full">Done</Button>
          </div>
        ) : (
          <div className="space-y-4">
            <fieldset className="space-y-2" disabled={!allowOverlap}>
              <legend className="text-sm font-medium">Keep the old secret signing for</legend>
              <div className="flex flex-wrap gap-2">
                {ROTATION_OVERLAP_HOURS.map((h) => (
                  <Button
                    key={h}
                    type="button"
                    size="sm"
                    variant={hours === h ? "default" : "outline"}
                    aria-pressed={hours === h}
                    onClick={() => setOverlapHours(h)}
                  >
                    {overlapLabel(h)}
                  </Button>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">
                {!allowOverlap
                  ? "The current secret cannot be read, so it cannot sign during an overlap."
                  : hours > 0
                    ? "During the overlap every delivery carries two v1= signatures, one per secret. Your receiver must accept a request when any entry matches."
                    : "The old secret stops signing immediately; deliveries fail verification until your receiver has the new one."}
              </p>
            </fieldset>
            {confirming ? (
              <div className="rounded-lg border border-destructive/20 bg-destructive/5 p-3 space-y-3">
                <p className="text-sm">
                  Rotate the secret{hours > 0 ? ` with a ${overlapLabel(hours).toLowerCase()} overlap` : " with no overlap"}? This cannot be undone.
                </p>
                <div className="flex gap-2">
                  <Button variant="outline" className="flex-1" onClick={() => setConfirming(false)} disabled={rotating}>Cancel</Button>
                  <Button variant="destructive" className="flex-1" onClick={rotate} disabled={rotating}>
                    {rotating ? "Rotating…" : "Rotate secret"}
                  </Button>
                </div>
              </div>
            ) : (
              <Button className="w-full" onClick={() => setConfirming(true)}>Continue</Button>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
