"use client";

import { useEffect, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import Link from "next/link";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { NoOrgState } from "@/components/no-org-state";
import { useOrgStore } from "@/stores/org-store";
import { usePermissions } from "@/hooks/use-permissions";
import { OrgTargetSelect } from "@/components/admin/org-target-select";
import { Pagination } from "@/components/pagination";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { copyToClipboard } from "@/lib/clipboard";
import { accessLabel } from "@/lib/assignments";
import { timeAgo } from "@/lib/time";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { NotFoundState } from "@/components/not-found-state";
import { isMissingResource, retryUnlessMissing } from "@/lib/missing-resource";
import { EmptyState } from "@/components/empty-state";
import { toast } from "sonner";
import { TriangleExclamationPoint, ArrowLeft, ArrowRightLeft, Check, CircleCheck, Circle, Clock, Copy, FileText, Globe, RotateCcwClock, Inbox, LoaderCircle, RefreshCw, CircleX } from "lucide-react";
import type { Domain, DomainVerificationRecord, PaginatedResponse } from "@/types";

/* ── Copy helper ── */

function CopyableValue({ value, ariaLabel }: { value: string; ariaLabel?: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    copyToClipboard(value);
    setCopied(true);
    toast.success("Copied");
    setTimeout(() => setCopied(false), 2000);
  };
  return (
    <button
      onClick={copy}
      className="flex items-center gap-2 rounded-md bg-muted/50 border px-3 py-1.5 font-mono text-sm break-all text-left hover:bg-muted transition-colors duration-150 group flex-1 min-w-0 w-full focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
      aria-label={ariaLabel ?? `Copy ${value}`}
    >
      <span className="flex-1 truncate">{value}</span>
      {copied ? (
        <Check className="h-3.5 w-3.5 text-success shrink-0" aria-hidden="true" />
      ) : (
        <Copy className="h-3.5 w-3.5 text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity duration-150 shrink-0" aria-hidden="true" />
      )}
    </button>
  );
}

/* ── DNS record card ── */

function DnsRecordCard({ title, icon: Icon, description, verified, records, canManage }: {
  title: string; icon: typeof Globe; description: string; verified: boolean;
  records: { label: string; value: string }[]; canManage: boolean;
}) {
  return (
    <Card className={cn(verified ? "" : "border-dashed border-warning/30")}>
      <CardContent className="space-y-4">
        <div className="flex items-start gap-3">
          <div
            className={cn(
              "h-9 w-9 rounded-lg flex items-center justify-center shrink-0",
              verified ? "bg-success/10" : "bg-warning/10",
            )}
            aria-hidden="true"
          >
            <Icon className={cn("h-4 w-4", verified ? "text-success" : "text-warning")} />
          </div>
          <div className="flex-1 min-w-0">
            <div className="flex items-center gap-2 flex-wrap">
              <h3 className="text-title">{title}</h3>
              {verified ? (
                <Badge variant="success" className="gap-1 text-[10px]">
                  <CircleCheck className="h-2.5 w-2.5" aria-hidden="true" /> Verified
                </Badge>
              ) : (
                <Badge variant="warning" className="gap-1 text-[10px]">
                  <Circle className="h-2.5 w-2.5" aria-hidden="true" /> Pending
                </Badge>
              )}
            </div>
            <p className="text-xs text-muted-foreground mt-0.5">{description}</p>
          </div>
        </div>

        {/* Step instruction for pending records */}
        {!verified && (
          <div className="rounded-lg bg-warning/5 border border-warning/15 px-3 py-2 text-xs text-warning space-y-1">
            <p>
              {canManage
                ? <>Add the following record to your DNS provider, then click &quot;Verify DNS Records&quot; below.</>
                : <>This record still needs to be added at the DNS provider by an organization admin.</>}
            </p>
            <p className="text-warning/70">Some providers use <span className="font-mono">@</span> for the Host field when adding records to the root domain.</p>
          </div>
        )}

        <dl className="space-y-1.5">
          {records.map((r) => (
            <div key={r.label} className="flex items-center gap-3">
              <dt className="text-xs text-muted-foreground font-medium w-16 shrink-0">{r.label}</dt>
              <dd className="flex-1 min-w-0">
                <CopyableValue value={r.value} ariaLabel={`Copy ${title} ${r.label}: ${r.value}`} />
              </dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  );
}

/* ── Main page ── */

export default function DomainDetailPage() {
  const { domainId } = useParams<{ domainId: string }>();
  const org = useOrgStore((s) => s.currentOrg);
  const { can, isSystemAdmin, loaded } = usePermissions();
  const canView = can("org.domains.view");
  const canManage = can("org.domains.manage");
  const qc = useQueryClient();

  const { data: domain, isLoading, isError, error, refetch } = useQuery({
    queryKey: ["domain", org?.id, domainId],
    queryFn: () => api.get<Domain>(`/orgs/${org!.id}/domains/${domainId}`),
    enabled: !!org && canView,
    retry: retryUnlessMissing,
  });

  const needsPoll = canView && domain && (!domain.mx_verified || !domain.txt_verified);
  useEffect(() => {
    if (!needsPoll) return;
    const iv = setInterval(() => qc.invalidateQueries({ queryKey: ["domain", org?.id, domainId] }), 30000);
    return () => clearInterval(iv);
  }, [needsPoll, qc, org?.id, domainId]);

  const verify = useMutation({
    mutationFn: () => api.post(`/orgs/${org!.id}/domains/${domainId}/verify`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["domain", org?.id, domainId] });
      qc.invalidateQueries({ queryKey: ["domain-history", org?.id, domainId] });
      qc.invalidateQueries({ queryKey: ["domains"] });
      toast.success("Verification triggered");
    },
    onError: (e: Error) => toast.error(e.message),
  });

  if (!org) return <NoOrgState />;
  if (loaded && !canView) return <div className="flex items-center justify-center min-h-[50vh]"><p className="text-muted-foreground">You don&apos;t have permission to access this page.</p></div>;
  if (isMissingResource(error)) {
    return (
      <NotFoundState
        icon={Globe}
        headingLevel={1}
        title="Domain not found"
        description={`This domain is not part of ${org.name}. It may have been removed, or the link may belong to another organization.`}
        primary={{ href: "/domains", label: "Go to domains" }}
      />
    );
  }
  if (isError) return <ErrorState message="Failed to load domain" onRetry={() => refetch()} />;

  const assignments = domain?.assignments ?? [];

  const allVerified = domain?.mx_verified && domain?.txt_verified;

  const verifiedCount = domain ? [domain.mx_verified, domain.txt_verified].filter(Boolean).length : 0;

  return (
    <div className="space-y-8">
      {/* Header */}
      <header className="flex flex-wrap items-center gap-3">
        <Link
          href="/domains"
          className="flex h-9 w-9 items-center justify-center rounded-lg border bg-card hover:bg-accent transition-colors duration-150 shrink-0"
          aria-label="Back to domains"
        >
          <ArrowLeft className="h-4 w-4" aria-hidden="true" />
        </Link>
        {isLoading ? (
          <div className="flex items-center gap-3">
            <Skeleton className="h-9 w-9 rounded-lg" />
            <Skeleton className="h-6 w-48" />
            <Skeleton className="h-5 w-20 rounded-full" />
          </div>
        ) : domain ? (
          <>
            <div className="h-9 w-9 rounded-lg bg-primary/10 flex items-center justify-center shrink-0" aria-hidden="true">
              <Globe className="h-4 w-4 text-primary" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2 flex-wrap">
                <h1 className="text-headline font-mono">{domain.domain_name}</h1>
                {allVerified ? (
                  <Badge variant="success" className="gap-1">
                    <CircleCheck className="h-3 w-3" aria-hidden="true" /> Verified
                  </Badge>
                ) : (
                  <Badge variant="warning" className="gap-1">
                    <Clock className="h-3 w-3" aria-hidden="true" /> Setup required
                  </Badge>
                )}
              </div>
              <p className="text-sm text-muted-foreground tabular-nums">
                {domain.active_inboxes ?? 0} active · {domain.inboxes_created_count ?? 0} created · {domain.team_count ?? 0} {(domain.team_count ?? 0) === 1 ? "team" : "teams"}
                {" · Added "}
                {timeAgo(domain.created_at)}
                {domain.dns_last_checked_at && (
                  <> · DNS checked {timeAgo(domain.dns_last_checked_at)}</>
                )}
              </p>
            </div>
            {canManage && !allVerified && (
              <Button
                variant="outline"
                size="sm"
                className="gap-1.5 ml-auto"
                onClick={() => verify.mutate()}
                disabled={verify.isPending}
              >
                <RefreshCw className={cn("h-3.5 w-3.5", verify.isPending && "animate-spin")} aria-hidden="true" />
                Verify DNS
              </Button>
            )}
          </>
        ) : null}
      </header>

      {domain && (
        <>
          {/* DNS Configuration section */}
          <section className="space-y-4" aria-labelledby="dns-config-heading">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <div>
                <h2 id="dns-config-heading" className="text-title">DNS Configuration</h2>
                <p className="text-sm text-muted-foreground">
                  {allVerified
                    ? <>Your DNS records for <span className="font-mono">{domain.domain_name}</span> are correctly configured.</>
                    : <>Add these records to your DNS provider for <span className="font-mono">{domain.domain_name}</span>.</>
                  }
                </p>
              </div>
              {allVerified ? (
                <Badge variant="success" className="gap-1 text-xs">
                  <CircleCheck className="h-3 w-3" /> All records verified
                </Badge>
              ) : (
                <div className="text-sm tabular-nums text-muted-foreground">
                  {verifiedCount} of 2 verified
                </div>
              )}
            </div>

            <div className="grid gap-4 lg:grid-cols-2">
              <DnsRecordCard
                title="MX Record"
                icon={Inbox}
                description={allVerified ? `Routing email to ${domain.domain_name}` : `Routes incoming email for ${domain.domain_name}`}
                verified={domain.mx_verified}
                records={[
                  { label: "Type", value: "MX" },
                  { label: "Host", value: domain.domain_name },
                  { label: "Priority", value: "10" },
                  { label: "Value", value: domain.mx_target || "mail.burnerbyte.com" },
                ]}
                canManage={canManage}
              />
              <DnsRecordCard
                title="TXT Record"
                icon={FileText}
                description={allVerified ? "Domain ownership confirmed" : "Verifies domain ownership"}
                verified={domain.txt_verified}
                records={[
                  { label: "Type", value: "TXT" },
                  { label: "Host", value: domain.domain_name },
                  { label: "Value", value: domain.verification_record || "" },
                ]}
                canManage={canManage}
              />
            </div>

            {/* Actions: only show verify button when NOT fully verified */}
            {!allVerified && (canManage || needsPoll) && (
              <div className="flex items-center gap-3 flex-wrap">
                {canManage && (
                <Button size="sm" onClick={() => verify.mutate()} disabled={verify.isPending} className="gap-1.5">
                  <RefreshCw className={cn("h-3.5 w-3.5", verify.isPending && "animate-spin")} aria-hidden="true" />
                  {verify.isPending ? "Checking…" : "Verify DNS Records"}
                </Button>
                )}
                {needsPoll && (
                  <span className="flex items-center gap-1.5 text-xs text-muted-foreground" role="status">
                    <span className="h-1.5 w-1.5 rounded-full bg-warning" aria-hidden="true" />
                    Auto-checking every 30s
                  </span>
                )}
              </div>
            )}

            {/* Verified: show last-checked time and re-check option */}
            {allVerified && domain.dns_last_checked_at && (
              <div className="flex items-center gap-3 text-xs text-muted-foreground">
                <span className="flex items-center gap-1.5">
                  <CircleCheck className="h-3.5 w-3.5 text-success" />
                  Last verified {timeAgo(domain.dns_last_checked_at)}
                </span>
                {canManage && (
                  <button
                    onClick={() => verify.mutate()}
                    disabled={verify.isPending}
                    className="text-xs text-muted-foreground hover:text-foreground transition-colors duration-150 underline underline-offset-2"
                  >
                    {verify.isPending ? "Re-checking…" : "Re-check"}
                  </button>
                )}
              </div>
            )}
          </section>

          {/* Supporting context: teams, details, settings */}
          <section className="grid gap-6 lg:grid-cols-3" aria-label="Domain context">
            <Card>
              <CardHeader className="pb-3">
                <div className="flex items-center justify-between gap-2">
                  <CardTitle className="text-title">Assigned Teams</CardTitle>
                  <span className="text-xs text-muted-foreground tabular-nums">
                    {assignments.length}
                  </span>
                </div>
              </CardHeader>
              <CardContent>
                {assignments.length > 0 ? (
                  <div className="space-y-2">
                    {assignments.map((a) => (
                      <Link
                        key={a.team_id}
                        href={`/teams?team=${a.team_id}`}
                        className="flex items-center justify-between rounded-lg border px-3 py-2.5 hover:bg-accent/50 transition-colors duration-150 group"
                      >
                        <div className="flex items-center gap-2.5 min-w-0">
                          <div className="h-8 w-8 rounded-md bg-primary/10 flex items-center justify-center text-xs font-bold text-primary shrink-0" aria-hidden="true">
                            {a.team_name.charAt(0).toUpperCase()}
                          </div>
                          <p className="text-sm font-medium truncate group-hover:text-primary transition-colors duration-150">{a.team_name}</p>
                        </div>
                        <Badge variant="outline" className="text-[10px] shrink-0">{accessLabel(a.access_level)}</Badge>
                      </Link>
                    ))}
                  </div>
                ) : (
                  <EmptyState
                    icon={Globe}
                    title="No teams assigned"
                    description="Assign this domain to a team from the team's Domains tab to start creating inboxes."
                    variant="compact"
                  />
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-3">
                <CardTitle className="text-title">Details</CardTitle>
              </CardHeader>
              <CardContent>
                <div className="grid gap-3">
                  <DetailRow label="Domain ID" value={domain.id} mono />
                  <DetailRow
                    label="Created"
                    value={new Date(domain.created_at).toLocaleDateString(undefined, { weekday: "short", year: "numeric", month: "short", day: "numeric" })}
                  />
                  <DetailRow label="MX Target" value={domain.mx_target || "—"} mono />
                </div>
              </CardContent>
            </Card>

            {canManage ? (
              <DomainSettingsCard domain={domain} orgId={org!.id} />
            ) : (
              <Card>
                <CardHeader className="pb-3">
                  <CardTitle className="text-title">Settings</CardTitle>
                </CardHeader>
                <CardContent>
                  <DetailRow label="Attachments" value={attachmentsLabel(domain.settings?.attachments_enabled)} />
                </CardContent>
              </Card>
            )}
          </section>

          {canManage && <VerificationHistoryCard orgId={org.id} domainId={domain.id} />}

          {isSystemAdmin && <TransferDomainCard orgId={org.id} domain={domain} />}
        </>
      )}
    </div>
  );
}

/* ── Detail row ── */

function DetailRow({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex items-center justify-between py-2 border-b last:border-0 gap-4">
      <span className="text-sm font-medium text-muted-foreground shrink-0">{label}</span>
      <span className={cn("text-sm truncate max-w-[60%] text-right", mono && "font-mono text-xs")}>{value}</span>
    </div>
  );
}

/* ── Domain Settings ── */

function DomainSettingsCard({ domain: d, orgId }: { domain: Domain; orgId: string }) {
  const qc = useQueryClient();
  const [attachments, setAttachments] = useState(d.settings?.attachments_enabled ?? "inherit");
  const [saving, setSaving] = useState(false);

  const dirty = attachments !== (d.settings?.attachments_enabled ?? "inherit");

  const save = async () => {
    setSaving(true);
    try {
      await api.patch(`/orgs/${orgId}/domains/${d.id}`, { settings: { attachments_enabled: attachments } });
      qc.invalidateQueries({ queryKey: ["domain", orgId, d.id] });
      toast.success("Domain settings updated");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to update settings");
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-title">Settings</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="space-y-2">
          <Label htmlFor="domain-attachments">Attachments</Label>
          <Select value={attachments} onValueChange={setAttachments}>
            <SelectTrigger id="domain-attachments" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="inherit">Inherit from org</SelectItem>
              <SelectItem value="enabled">Enabled</SelectItem>
              <SelectItem value="disabled">Disabled</SelectItem>
            </SelectContent>
          </Select>
          <p className="text-xs text-muted-foreground">Controls whether email attachments are stored for inboxes on this domain.</p>
        </div>
        {dirty && (
          <Button onClick={save} disabled={saving} size="sm" className="w-full">
            {saving ? "Saving…" : "Save Settings"}
          </Button>
        )}
      </CardContent>
    </Card>
  );
}

function attachmentsLabel(v: string | undefined) {
  if (v === "enabled") return "Enabled";
  if (v === "disabled") return "Disabled";
  return "Inherit from org";
}

/* ── Verification history ── */

const TRIGGER_LABELS: Record<string, string> = { manual: "Manual", background: "Scheduled", auto_create: "On creation" };

function ResultIcon({ ok, label }: { ok: boolean; label: string }) {
  return ok
    ? <CircleCheck className="h-4 w-4 text-success" aria-label={`${label} passed`} />
    : <CircleX className="h-4 w-4 text-muted-foreground" aria-label={`${label} failed`} />;
}

function VerificationHistoryCard({ orgId, domainId }: { orgId: string; domainId: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["domain-history", orgId, domainId, page],
    queryFn: () => api.get<PaginatedResponse<DomainVerificationRecord>>(
      `/orgs/${orgId}/domains/${domainId}/verification-history`,
      { page: String(page), per_page: "10" },
    ),
  });
  const rows = data?.data ?? [];

  return (
    <section className="space-y-3" aria-labelledby="dns-history-heading">
      <div className="flex items-center gap-2">
        <RotateCcwClock className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
        <h2 id="dns-history-heading" className="text-title">Verification history</h2>
        {data && <span className="text-xs text-muted-foreground tabular-nums">{data.total}</span>}
      </div>
      {isError ? (
        <ErrorState message="Failed to load verification history" onRetry={() => refetch()} />
      ) : isLoading ? (
        <div className="space-y-2">{[1, 2, 3].map((i) => <Skeleton key={i} className="h-10 w-full" />)}</div>
      ) : rows.length === 0 ? (
        <EmptyState icon={RotateCcwClock} title="No checks yet" description="DNS checks appear here once the domain has been verified." variant="compact" />
      ) : (
        <>
          <div className="rounded-xl border overflow-hidden">
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="text-xs">Checked</TableHead>
                  <TableHead className="text-xs">Trigger</TableHead>
                  <TableHead className="text-xs text-center">MX</TableHead>
                  <TableHead className="text-xs text-center">TXT</TableHead>
                  <TableHead className="text-xs text-center">SPF</TableHead>
                  <TableHead className="text-xs">Details</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="text-xs whitespace-nowrap" title={new Date(r.checked_at).toLocaleString()}>{timeAgo(r.checked_at)}</TableCell>
                    <TableCell className="text-xs"><Badge variant="outline" className="text-[10px]">{TRIGGER_LABELS[r.trigger_source] ?? r.trigger_source}</Badge></TableCell>
                    <TableCell className="text-center"><span className="inline-flex"><ResultIcon ok={r.mx_result} label="MX" /></span></TableCell>
                    <TableCell className="text-center"><span className="inline-flex"><ResultIcon ok={r.txt_result} label="TXT" /></span></TableCell>
                    <TableCell className="text-center"><span className="inline-flex"><ResultIcon ok={r.spf_result} label="SPF" /></span></TableCell>
                    <TableCell className="text-xs text-muted-foreground max-w-[280px] truncate" title={r.error_details}>{r.error_details || "—"}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
        </>
      )}
    </section>
  );
}

/* ── Transfer (system admin) ── */

interface DomainTransferResult {
  domain: Domain;
  removed_assignments_count: number;
  deactivated_inboxes_count: number;
}

function TransferDomainCard({ orgId, domain }: { orgId: string; domain: Domain }) {
  const router = useRouter();
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [confirmText, setConfirmText] = useState("");

  const transfer = useMutation({
    mutationFn: () => api.post<DomainTransferResult>(`/orgs/${orgId}/domains/${domain.id}/transfer`, { target_org_id: target }),
    onSuccess: (res) => {
      setOpen(false);
      const a = res?.removed_assignments_count ?? 0;
      const i = res?.deactivated_inboxes_count ?? 0;
      toast.success(`${domain.domain_name} transferred`, {
        description: `${a} team ${a === 1 ? "assignment" : "assignments"} removed; ${i} ${i === 1 ? "inbox" : "inboxes"} deactivated.`,
      });
      qc.invalidateQueries({ queryKey: ["domains"] });
      qc.invalidateQueries({ queryKey: ["domains-all"] });
      qc.removeQueries({ queryKey: ["domain", orgId, domain.id] });
      router.push("/domains");
    },
    onError: (err) => toast.error(errorMessage(err, "Failed to transfer domain")),
  });

  return (
    <Card className="border-destructive/30">
      <CardHeader className="pb-3">
        <CardTitle className="text-title">Platform administration</CardTitle>
      </CardHeader>
      <CardContent className="flex items-start justify-between gap-4">
        <div className="text-sm">
          <p className="font-medium">Transfer domain</p>
          <p className="text-xs text-muted-foreground">Move this domain to another organization. Team assignments are removed and active inboxes are deactivated.</p>
        </div>
        <Dialog open={open} onOpenChange={(v) => { setOpen(v); if (!v) { setTarget(""); setConfirmText(""); } }}>
          <DialogTrigger asChild>
            <Button variant="outline" size="sm" className="gap-1.5 shrink-0"><ArrowRightLeft className="h-3.5 w-3.5" /> Transfer</Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <TriangleExclamationPoint className="h-5 w-5 text-destructive" /> Transfer {domain.domain_name}
              </DialogTitle>
              <DialogDescription>
                The domain leaves this organization. Its {domain.team_count ?? 0} team {(domain.team_count ?? 0) === 1 ? "assignment is" : "assignments are"} removed
                and its {domain.active_inboxes ?? 0} active {(domain.active_inboxes ?? 0) === 1 ? "inbox is" : "inboxes are"} deactivated.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4">
              <div className="space-y-2">
                <Label>Target organization</Label>
                <OrgTargetSelect excludeId={orgId} value={target} onChange={setTarget} enabled={open} />
              </div>
              <div className="space-y-2">
                <Label htmlFor="transfer-domain-confirm" className="text-sm">Type <span className="font-mono font-semibold">{domain.domain_name}</span> to confirm</Label>
                <Input id="transfer-domain-confirm" value={confirmText} onChange={(e) => setConfirmText(e.target.value)} placeholder={domain.domain_name} />
              </div>
              <Button
                variant="destructive"
                className="w-full gap-1.5"
                disabled={!target || confirmText !== domain.domain_name || transfer.isPending}
                onClick={() => transfer.mutate()}
              >
                {transfer.isPending ? <LoaderCircle className="h-4 w-4 animate-spin" /> : <ArrowRightLeft className="h-4 w-4" />}
                Transfer domain
              </Button>
            </div>
          </DialogContent>
        </Dialog>
      </CardContent>
    </Card>
  );
}
