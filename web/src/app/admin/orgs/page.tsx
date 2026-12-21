"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { timeAgo } from "@/lib/time";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Pagination } from "@/components/pagination";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { Building2, LogIn } from "lucide-react";
import type { Organization, PaginatedResponse } from "@/types";

const PER_PAGE = 25;

function limit(v: number | undefined) {
  return v && v > 0 ? String(v) : "No limit";
}

/** Every organization on the platform, for system admins (GET /admin/orgs). */
export default function AdminOrgsPage() {
  const isSystemAdmin = useAuthStore((s) => !!s.user?.is_system_admin);
  const currentOrg = useOrgStore((s) => s.currentOrg);
  const setCurrentOrg = useOrgStore((s) => s.setCurrentOrg);
  const qc = useQueryClient();
  const router = useRouter();
  const [page, setPage] = useState(1);

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["admin-orgs", page],
    queryFn: () => api.get<PaginatedResponse<Organization>>("/admin/orgs", { page: String(page), per_page: String(PER_PAGE) }),
    enabled: isSystemAdmin,
  });

  if (!isSystemAdmin) {
    return (
      <div className="flex items-center justify-center min-h-[50vh]">
        <p className="text-muted-foreground">Only system administrators can view all organizations.</p>
      </div>
    );
  }

  const open = (org: Organization) => {
    if (org.id !== currentOrg?.id) {
      setCurrentOrg(org);
      // Data cached for the previous org must not show up in the new one.
      qc.removeQueries({ predicate: (q) => q.queryKey[0] !== "roles" && q.queryKey[0] !== "sso-status" && q.queryKey[0] !== "admin-orgs" });
    }
    router.push("/");
  };

  const orgs = data?.data ?? [];

  return (
    <div className="space-y-6">
      <header className="flex items-center gap-3">
        <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
          <Building2 className="h-4 w-4 text-muted-foreground" />
        </div>
        <div>
          <h1 className="text-headline">Organizations</h1>
          <p className="text-sm text-muted-foreground tabular-nums">
            {data ? `${data.total} ${data.total === 1 ? "organization" : "organizations"} on this platform` : "All organizations on this platform"}
          </p>
        </div>
      </header>

      {isError ? (
        <ErrorState message="Failed to load organizations" onRetry={() => refetch()} />
      ) : isLoading ? (
        <div className="space-y-2">{Array.from({ length: 5 }).map((_, i) => <Skeleton key={i} className="h-12 w-full" />)}</div>
      ) : orgs.length === 0 ? (
        <EmptyState icon={Building2} title="No organizations yet" description="Organizations appear here once users create them." />
      ) : (
        <>
          <div className="rounded-xl border overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="text-xs">Name</TableHead>
                  <TableHead className="text-xs">Slug</TableHead>
                  <TableHead className="text-xs text-right">Max domains</TableHead>
                  <TableHead className="text-xs text-right">Max teams</TableHead>
                  <TableHead className="text-xs">SSO</TableHead>
                  <TableHead className="text-xs">Created</TableHead>
                  <TableHead className="text-xs w-[90px]"><span className="sr-only">Actions</span></TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {orgs.map((o) => (
                  <TableRow key={o.id}>
                    <TableCell className="font-medium">
                      <span className="flex items-center gap-2">
                        {o.name}
                        {o.id === currentOrg?.id && <Badge variant="outline" className="text-[10px]">Current</Badge>}
                      </span>
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">{o.slug}</TableCell>
                    <TableCell className="text-right text-xs tabular-nums">{limit(o.settings?.max_domains)}</TableCell>
                    <TableCell className="text-right text-xs tabular-nums">{limit(o.settings?.max_teams)}</TableCell>
                    <TableCell className="text-xs">{o.settings?.enforce_sso ? <Badge variant="secondary" className="text-[10px]">Enforced</Badge> : <span className="text-muted-foreground">Optional</span>}</TableCell>
                    <TableCell className="text-xs text-muted-foreground" title={new Date(o.created_at).toLocaleString()}>{timeAgo(o.created_at)}</TableCell>
                    <TableCell>
                      <Button variant="ghost" size="sm" className="h-7 gap-1 text-xs" onClick={() => open(o)} aria-label={`Open ${o.name}`}>
                        <LogIn className="h-3.5 w-3.5" /> Open
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          <Pagination page={page} totalPages={data?.total_pages ?? 1} onPageChange={setPage} />
        </>
      )}
    </div>
  );
}
