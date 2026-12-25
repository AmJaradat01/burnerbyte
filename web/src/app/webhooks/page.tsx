"use client";

import { useState } from "react";
import { webhookHealth } from "@/lib/webhook-health";
import { useTeamScopedPage } from "@/hooks/use-team-scoped-page";
import { useDeleteWebhook, useToggleWebhook, useWebhooks } from "@/hooks/use-webhooks";
import { TeamSwitcher } from "@/components/layout/team-switcher";
import { Table, TableBody, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { NoTeamState } from "@/components/no-team-state";
import { TeamAccessDenied } from "@/components/team-access-denied";
import { CreateWebhookDialog } from "@/components/webhooks/create-webhook-dialog";
import { SignatureHelp } from "@/components/webhooks/signature-help";
import {
  PlaceholderRoom, TWO_LINE_PHONE_DESCRIPTION, WebhookListSkeleton, WebhooksPageSkeleton,
} from "@/components/skeletons/page-skeletons";
import { WebhookMobileRow } from "@/components/webhooks/webhook-mobile-row";
import { WebhookTableRow } from "@/components/webhooks/webhook-table-row";
import { Link2, Webhook as WebhookIcon } from "lucide-react";

export default function WebhooksPage() {
  const { currentOrg, teams, permsLoaded, allowedTeams, team, canManage, page, setPage, clampToLastPage } =
    useTeamScopedPage({ view: "team.webhooks.view", manage: "team.webhooks.manage" });
  const [expandedId, setExpandedId] = useState<string | null>(null);

  const { data, isLoading, isError, refetch } = useWebhooks(currentOrg?.id, team?.id, page);
  // A delete can empty the last page: step back to the new last page.
  if (data) clampToLastPage(data.total_pages);

  const toggle = useToggleWebhook(currentOrg?.id ?? "", team?.id ?? "");
  const remove = useDeleteWebhook(currentOrg?.id ?? "", team?.id ?? "", page);

  if (!currentOrg || teams.length === 0) return <NoTeamState resource="Webhooks" />;
  if (!permsLoaded) return <WebhooksPageSkeleton />;
  if (!team) return <TeamAccessDenied />;

  const total = data?.total ?? data?.data?.length ?? 0;
  const activeCount = (data?.data ?? []).filter((w) => w.active).length;
  const failingCount = (data?.data ?? []).filter((w) => w.active && webhookHealth(w).streak > 0).length;
  const autoDisabledCount = (data?.data ?? []).filter((w) => !w.active && !!w.disabled_reason && !w.secret_unavailable).length;
  const unreadableCount = (data?.data ?? []).filter((w) => w.secret_unavailable).length;

  return (
    <div className="space-y-6">
      {/* Header */}
      <header className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Link2 className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">Webhooks</h1>
            <p className={`text-sm text-muted-foreground tabular-nums ${TWO_LINE_PHONE_DESCRIPTION}`}>
              {total > 0
                ? `${total} ${total === 1 ? "webhook" : "webhooks"} · ${activeCount} active${failingCount > 0 ? `, ${failingCount} failing` : ""}${autoDisabledCount > 0 ? `, ${autoDisabledCount} auto-disabled` : ""}${unreadableCount > 0 ? `, ${unreadableCount} with an unreadable secret` : ""} · ${team.name}`
                : `HTTP callbacks for events in ${team.name}.`}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2 flex-wrap sm:justify-end">
          <TeamSwitcher teams={allowedTeams} value={team} />
          {canManage && <CreateWebhookDialog orgId={currentOrg.id} teamId={team.id} />}
        </div>
      </header>

      <SignatureHelp />

      {isError ? <ErrorState message="Failed to load webhooks" onRetry={() => refetch()} /> :
      isLoading ? <WebhookListSkeleton /> : (
      <>
        {(!data?.data || data.data.length === 0) ? (
          <PlaceholderRoom placeholder={<WebhookListSkeleton />}>
            <EmptyState icon={WebhookIcon} title="No webhooks" description={canManage ? "Add a webhook to receive event notifications via HTTP POST when emails arrive or inboxes change." : "This team has no webhooks yet. A team lead or org admin can add one."} />
          </PlaceholderRoom>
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
