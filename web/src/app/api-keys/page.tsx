"use client";

import { useMemo, useState } from "react";
import { revocableKeyIds } from "@/lib/selection";
import { buildScopeLabelMap } from "@/lib/permission-groups";
import { useRoles } from "@/hooks/use-roles";
import { useTeamScopedPage } from "@/hooks/use-team-scoped-page";
import { useApiKeys, useBulkRevokeApiKeys, useRevokeApiKey } from "@/hooks/use-api-keys";
import { TeamSwitcher } from "@/components/layout/team-switcher";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { NoTeamState } from "@/components/no-team-state";
import { TeamAccessDenied } from "@/components/team-access-denied";
import { ApiKeyCard } from "@/components/api-keys/api-key-card";
import { ApiKeyBulkBar, ApiKeyViewOnlyBar } from "@/components/api-keys/api-key-bulk-bar";
import {
  ApiKeyListSkeleton, ApiKeysPageSkeleton, PlaceholderRoom, TWO_LINE_PHONE_DESCRIPTION,
} from "@/components/skeletons/page-skeletons";
import { ApiKeyDetailDialog } from "@/components/api-keys/api-key-detail-dialog";
import { CreateApiKeyDialog } from "@/components/api-keys/create-api-key-dialog";
import { Key } from "lucide-react";
import type { APIKey } from "@/types";

export default function ApiKeysPage() {
  const { currentOrg, teams, permsLoaded, allowedTeams, team, canManage, page, setPage, clampToLastPage } =
    useTeamScopedPage({ view: "team.apikeys.view", manage: "team.apikeys.manage" });
  const { teamPermissions } = useRoles();
  const [detailKey, setDetailKey] = useState<APIKey | null>(null);
  const [selection, setSelection] = useState<{ teamId: string | null; ids: Set<string> }>({ teamId: null, ids: new Set() });

  const scopeLabelMap = useMemo(() => buildScopeLabelMap(teamPermissions), [teamPermissions]);

  // The selection belongs to one team; switching team starts empty.
  const selected = selection.teamId === (team?.id ?? null) ? selection.ids : new Set<string>();
  const setSelected = (ids: Set<string>) => setSelection({ teamId: team?.id ?? null, ids });

  const orgId = currentOrg?.id ?? "";
  const teamId = team?.id ?? "";
  const { data, isLoading, isError, refetch } = useApiKeys(currentOrg?.id, team?.id, page);
  if (data) clampToLastPage(data.total_pages);

  const revoke = useRevokeApiKey(orgId, teamId, { page, errorFallback: "Failed" });
  const bulkRevoke = useBulkRevokeApiKeys(orgId, teamId, () => setSelected(new Set()));

  if (!currentOrg || teams.length === 0) return <NoTeamState resource="API keys" />;
  if (!permsLoaded) return <ApiKeysPageSkeleton />;
  if (!team) return <TeamAccessDenied />;

  const pageKeys = data?.data ?? [];
  const selectable = revocableKeyIds(pageKeys);
  const toggleOne = (id: string, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(id);
    else next.delete(id);
    setSelected(next);
  };

  const total = data?.total ?? data?.data?.length ?? 0;
  const activeCount = (data?.data ?? []).filter(
    (k) => k.is_active && (!k.expires_at || new Date(k.expires_at) >= new Date()),
  ).length;
  const inactiveCount = (data?.data ?? []).filter(
    (k) => !k.is_active || (k.expires_at && new Date(k.expires_at) < new Date()),
  ).length;

  return (
    <div className="space-y-6">
      {/* Header */}
      <header className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-4">
        <div className="flex items-center gap-3 min-w-0">
          <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
            <Key className="h-4 w-4 text-muted-foreground" />
          </div>
          <div className="min-w-0">
            <h1 className="text-headline">API Keys</h1>
            <p className={`text-sm text-muted-foreground tabular-nums ${TWO_LINE_PHONE_DESCRIPTION}`}>
              {total > 0
                ? `${total} ${total === 1 ? "key" : "keys"} · ${activeCount} active${inactiveCount > 0 ? `, ${inactiveCount} inactive` : ""} · Programmatic access for ${team.name}.`
                : `Manage programmatic access for ${team.name}.`}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2 flex-wrap sm:justify-end">
          <TeamSwitcher teams={allowedTeams} value={team} />
          {canManage && (
            <CreateApiKeyDialog
              orgId={currentOrg.id}
              teamId={team.id}
              teamPermissions={teamPermissions}
            />
          )}
        </div>
      </header>

      {/* Key list. Loading, it is the bar and three placeholder keys (as in
          loading.tsx); loaded, the same bar over the keys, or an empty state
          in the room the placeholder took, so nothing moves either way. */}
      {isError ? (
        <ErrorState message="Failed to load API keys" onRetry={() => refetch()} />
      ) : isLoading ? (
        <ApiKeyListSkeleton />
      ) : pageKeys.length === 0 ? (
        <PlaceholderRoom placeholder={<ApiKeyListSkeleton />}>
          <EmptyState
            icon={Key}
            title="No API keys"
            description={canManage ? "Create an API key for programmatic access to inboxes and emails." : "This team has no API keys yet. A team lead or org admin can create one."}
          />
        </PlaceholderRoom>
      ) : (
        <>
          {canManage ? (
            <ApiKeyBulkBar
              selectable={selectable}
              selected={selected}
              onSelectedChange={setSelected}
              onRevoke={(ids) => bulkRevoke.mutate(ids)}
              pending={bulkRevoke.isPending}
            />
          ) : (
            <ApiKeyViewOnlyBar />
          )}
          <div className="space-y-4">
            {pageKeys.map((k) => (
              <ApiKeyCard
                key={k.id}
                apiKey={k}
                scopeLabelMap={scopeLabelMap}
                canManage={canManage}
                selected={selected.has(k.id)}
                onSelectChange={(on) => toggleOne(k.id, on)}
                onRevoke={() => revoke.mutate(k.id)}
                onClick={() => setDetailKey(k)}
              />
            ))}
            <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
          </div>
        </>
      )}

      {/* Detail dialog */}
      {detailKey && (
        <ApiKeyDetailDialog
          apiKey={detailKey}
          orgId={currentOrg.id}
          teamId={team.id}
          canManage={canManage}
          teamPermissions={teamPermissions}
          scopeLabelMap={scopeLabelMap}
          open={!!detailKey}
          onOpenChange={(open) => {
            if (!open) setDetailKey(null);
          }}
        />
      )}
    </div>
  );
}
