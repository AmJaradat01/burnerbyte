"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Download, LoaderCircle } from "lucide-react";
import { API_BASE } from "@/lib/api";
import { downloadError, fetchAuthenticated, saveBlob } from "@/lib/download";
import { usePermissions } from "@/hooks/use-permissions";
import { auditExportFilename, auditExportParams, type AuditExportFilters, type AuditExportFormat } from "@/lib/audit-export";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

/**
 * Server-side audit export (GET /orgs/{org}/audit/export). The server
 * applies the same filters as the list and returns up to 10,000 rows,
 * flagging larger results with X-Truncated.
 */
export function AuditExportButton({ orgId, orgSlug, filters }: {
  orgId: string;
  orgSlug?: string;
  filters: AuditExportFilters;
}) {
  const { can } = usePermissions();
  const [busy, setBusy] = useState<AuditExportFormat | null>(null);
  if (!can("org.audit.export")) return null;

  const run = async (format: AuditExportFormat) => {
    setBusy(format);
    try {
      const qs = auditExportParams(format, filters);
      const res = await fetchAuthenticated(`${API_BASE}/orgs/${encodeURIComponent(orgId)}/audit/export?${qs}`);
      if (!res.ok) throw await downloadError(res, "Export failed");
      saveBlob(await res.blob(), auditExportFilename(format, orgSlug));
      if (res.headers.get("X-Truncated") === "true") {
        toast.warning("Export truncated to 10,000 entries", { description: "Narrow the date range or filters to export the rest." });
      } else {
        toast.success(`Audit log exported as ${format.toUpperCase()}`);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to export audit log");
    } finally {
      setBusy(null);
    }
  };

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm" className="gap-1.5" disabled={!!busy}>
          {busy ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <Download className="h-3.5 w-3.5" aria-hidden="true" />}
          {busy ? "Exporting…" : "Export"}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuLabel className="text-xs font-normal text-muted-foreground">Uses the current filters</DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => run("csv")}>CSV</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => run("json")}>JSON</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
