"use client";

import { useQuery } from "@tanstack/react-query";
import { listAll } from "@/lib/pagination";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import type { Organization } from "@/types";

/**
 * Every organization on the platform except `excludeId`, from the system
 * admin org list (GET /admin/orgs). Used as the target of a transfer.
 */
export function OrgTargetSelect({ excludeId, value, onChange, enabled = true }: {
  excludeId: string; value: string; onChange: (id: string) => void; enabled?: boolean;
}) {
  const { data = [], isLoading, isError } = useQuery({
    queryKey: ["admin-orgs-all"],
    queryFn: () => listAll<Organization>("/admin/orgs"),
    enabled,
  });
  if (isLoading) return <Skeleton className="h-9 w-full" />;
  if (isError) return <p className="text-sm text-destructive">Failed to load organizations.</p>;
  const options = data.filter((o) => o.id !== excludeId);
  if (options.length === 0) return <p className="text-sm text-muted-foreground">There is no other organization to transfer to.</p>;
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger aria-label="Target organization"><SelectValue placeholder="Select an organization…" /></SelectTrigger>
      <SelectContent>
        {options.map((o) => (
          <SelectItem key={o.id} value={o.id}>{o.name} <span className="text-muted-foreground font-mono text-xs">({o.slug})</span></SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
