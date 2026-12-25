"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { copyToClipboard } from "@/lib/clipboard";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ProviderIcon, providerTypeLabel } from "@/components/provider-icon";
import { toast } from "sonner";
import { Check, CircleCheck, Copy, LoaderCircle, Pencil, Trash, CircleX } from "lucide-react";
import { TestEmailDialog } from "./test-email-dialog";
import type { SSODomainMapping, SSOProviderData, SSOTestResultData } from "./types";

/** One configured provider: status, redirect URL, mappings and actions. */
export function ProviderCard({
  provider: p,
  testing,
  deleting,
  testResults,
  onTest,
  onEdit,
  onDelete,
}: {
  provider: SSOProviderData;
  testing: string | null;
  deleting: string | null;
  testResults: Record<string, SSOTestResultData>;
  onTest: (p: SSOProviderData) => void;
  onEdit: (p: Partial<SSOProviderData>) => void;
  onDelete: (p: SSOProviderData) => void;
}) {
  const providerColors: Record<string, string> = {
    github: "bg-foreground text-background",
    google: "bg-info/10 text-info",
    azure: "bg-info/10 text-info",
    okta: "bg-primary/10 text-primary",
    oidc: "bg-primary/10 text-primary",
  };
  const iconBg = p.enabled ? (providerColors[p.provider_type] ?? "bg-success/10 text-success") : "bg-muted text-muted-foreground";

  // Fetch domain mappings count for this provider
  const { data: domainMappings } = useQuery({
    queryKey: ["sso-domain-mappings", p.id],
    queryFn: () => api.get<SSODomainMapping[]>(`/admin/sso/providers/${p.id}/domain-mappings`),
    enabled: !!p.id,
  });
  const domainMappingsCount = domainMappings?.length ?? 0;

  const [copiedUrl, setCopiedUrl] = useState(false);
  const handleCopyUrl = () => {
    if (!p.redirect_url) return;
    copyToClipboard(p.redirect_url);
    setCopiedUrl(true);
    toast.success("Redirect URL copied");
    setTimeout(() => setCopiedUrl(false), 2000);
  };

  // Parse allowed domains
  const allowedDomainsList = p.allowed_domains
    ? p.allowed_domains.split(",").map((d) => d.trim()).filter(Boolean)
    : [];

  return (
    <Card>
      <CardContent className="pt-5 pb-4">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between sm:gap-2">
          <div className="flex items-center gap-3 min-w-0">
            <div className={`h-10 w-10 rounded-lg flex items-center justify-center ${iconBg}`}>
              <ProviderIcon providerType={p.provider_type} />
            </div>
            <div>
              <div className="flex items-center gap-2 flex-wrap">
                <p className="font-medium">{p.name}</p>
                <Badge variant={p.enabled ? "success" : "secondary"} className="text-xs gap-1">
                  {p.enabled && <CircleCheck className="h-3 w-3" aria-hidden="true" />}
                  {p.enabled ? "Enabled" : "Disabled"}
                </Badge>
                <Badge variant="outline" className="text-xs capitalize">{providerTypeLabel(p.provider_type)}</Badge>
              </div>
              <p className="text-xs text-muted-foreground tabular-nums">
                {p.linked_user_count ?? 0} linked users · Created {new Date(p.created_at).toLocaleDateString()}
                {domainMappingsCount > 0 && <> · {domainMappingsCount} domain mapping{domainMappingsCount !== 1 ? "s" : ""}</>}
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2 flex-wrap">
            <Button variant="outline" size="sm" className="gap-1" onClick={() => onTest(p)} disabled={testing === p.id}>
              {testing === p.id ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <CircleCheck className="h-3.5 w-3.5" />}
              Test
            </Button>
            <TestEmailDialog provider={p} />
            <Button variant="outline" size="sm" className="gap-1" onClick={() => onEdit(p)}>
              <Pencil className="h-3.5 w-3.5" /> Edit
            </Button>
            <ConfirmDialog
              trigger={
                <Button variant="destructive" size="sm" className="gap-1" disabled={deleting === p.id}>
                  <Trash className="h-3.5 w-3.5" /> {deleting === p.id ? "Deleting…" : "Delete"}
                </Button>
              }
              title="Delete SSO provider?"
              description={`Remove "${p.name}"? This provider has ${p.linked_user_count ?? 0} linked users who will lose SSO access.`}
              onConfirm={() => onDelete(p)}
            />
          </div>
        </div>

        {/* Provider details */}
        <div className="mt-3 pt-3 border-t space-y-2">
          {p.redirect_url && (
            <div className="flex items-center gap-2 text-xs min-w-0">
              <span className="text-muted-foreground shrink-0">Redirect URL:</span>
              <span className="font-mono text-[11px] truncate min-w-0" title={p.redirect_url}>{p.redirect_url}</span>
              <button
                type="button"
                onClick={handleCopyUrl}
                className="shrink-0 text-muted-foreground hover:text-foreground transition-colors duration-150"
                aria-label="Copy redirect URL"
              >
                {copiedUrl ? <Check className="h-3.5 w-3.5 text-success" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
              </button>
            </div>
          )}
          <div className="flex items-center gap-2 flex-wrap">
            {allowedDomainsList.length > 0 && allowedDomainsList.map((d) => (
              <Badge key={d} variant="outline" className="text-[10px] font-mono">@{d}</Badge>
            ))}
            <Badge variant={p.auto_provision ? "secondary" : "outline"} className="text-[10px]">
              {p.auto_provision ? "Auto-provision on" : "Auto-provision off"}
            </Badge>
            {domainMappingsCount > 0 && (
              <Badge variant="outline" className="text-[10px]">{domainMappingsCount} mapping{domainMappingsCount !== 1 ? "s" : ""}</Badge>
            )}
          </div>
        </div>

        {/* Test result */}
        {testResults[p.id] && (
          <div className={`mt-3 p-3 rounded-lg border text-xs ${testResults[p.id].success ? "bg-success/5 text-success border-success/20" : "bg-destructive/5 text-destructive border-destructive/20"}`}>
            <div className="flex items-center gap-1.5">
              {testResults[p.id].success ? <CircleCheck className="h-3.5 w-3.5" /> : <CircleX className="h-3.5 w-3.5" />}
              <span className="font-medium">{testResults[p.id].success ? "Connection successful" : "Connection failed"}</span>
            </div>
            <p className="mt-1 text-[11px] opacity-80">{testResults[p.id].message}
            {testResults[p.id].endpoint && <span className="ml-1 font-mono">{testResults[p.id].endpoint}</span>}
            {testResults[p.id].response_time && <span className="ml-1">({testResults[p.id].response_time})</span>}
            </p>
          </div>
        )}

        {/* Claim mappings display */}
        {p.claim_mappings && p.claim_mappings.length > 0 && (
          <div className="mt-3 pt-3 border-t">
            <p className="text-xs font-medium text-muted-foreground mb-1">Claim Mappings</p>
            <div className="space-y-1">
              {p.claim_mappings.map((m, i) => (
                <div key={i} className="text-xs text-muted-foreground">
                  {m.claim_name}={m.claim_value} → org:{m.org_role}{m.team_id ? `, team:${m.team_role}` : ""}
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
