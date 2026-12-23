"use client";

import Image from "next/image";
import { useRouter } from "next/navigation";
import { guardNavigation } from "@/lib/navigation-guard";
import { useQueryClient } from "@tanstack/react-query";
import { Check, ChevronsUpDown } from "lucide-react";
import { useOrgStore } from "@/stores/org-store";
import { cn } from "@/lib/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import type { Organization } from "@/types";

function OrgAvatar({ org, size = 30 }: { org: Organization; size?: number }) {
  return org.logo_url ? (
    <Image src={org.logo_url} alt="" width={size} height={size} style={{ width: size, height: size }} className="rounded-md object-cover ring-1 ring-border" unoptimized />
  ) : (
    <div style={{ width: size, height: size }} className="flex shrink-0 items-center justify-center rounded-md bg-sidebar-primary/10 text-xs font-bold text-sidebar-primary">
      {org.name.charAt(0).toUpperCase()}
    </div>
  );
}

/**
 * The current organization, and a menu to switch to another one when the
 * user belongs to several. Switching resets role, teams and cached queries.
 */
export function OrgSwitcher({ compact = false }: { compact?: boolean }) {
  const { orgs, currentOrg, setCurrentOrg } = useOrgStore();
  const qc = useQueryClient();
  const router = useRouter();
  if (!currentOrg) return null;

  const switchTo = (org: Organization) => {
    if (org.id === currentOrg.id) return;
    // Switching replaces everything on the page, so unsaved edits are asked
    // about before the switch, not after.
    guardNavigation(() => {
      setCurrentOrg(org);
      // Org-scoped data of the previous org must not leak into the new view.
      qc.removeQueries({ predicate: (q) => q.queryKey[0] !== "roles" && q.queryKey[0] !== "sso-status" });
      router.push("/");
    });
  };

  const card = (
    <div className={cn("flex items-center gap-2.5 min-w-0", compact && "gap-2")}>
      <OrgAvatar org={currentOrg} size={compact ? 24 : 30} />
      <div className="min-w-0 flex-1 text-left">
        <p className="truncate text-sm font-semibold leading-tight">{currentOrg.name}</p>
        {!compact && <p className="truncate text-[11px] text-muted-foreground leading-tight">{currentOrg.slug}</p>}
      </div>
      {orgs.length > 1 && <ChevronsUpDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />}
    </div>
  );

  if (orgs.length <= 1) return card;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        className="w-full rounded-md focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        aria-label={`Organization: ${currentOrg.name}. Switch organization`}
      >
        {card}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-64 max-h-80 overflow-y-auto">
        <DropdownMenuLabel className="text-xs text-muted-foreground">Organizations ({orgs.length})</DropdownMenuLabel>
        <DropdownMenuSeparator />
        {orgs.map((o) => (
          <DropdownMenuItem key={o.id} onSelect={() => switchTo(o)} className="gap-2.5">
            <OrgAvatar org={o} size={22} />
            <span className="flex-1 truncate">{o.name}</span>
            {o.id === currentOrg.id && <Check className="h-3.5 w-3.5 text-primary" aria-label="Current" />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
