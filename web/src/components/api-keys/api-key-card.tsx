"use client";

import { copyToClipboard } from "@/lib/clipboard";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { toast } from "sonner";
import { Activity, Clock, Copy, Globe, Key, Trash2 } from "lucide-react";
import type { APIKey } from "@/types";
import { ApiKeyStatusBadge } from "./api-key-status-badge";

/** One key in the list; opens its detail on click or Enter/Space. */
export function ApiKeyCard({
  apiKey: k,
  scopeLabelMap,
  canManage,
  selected,
  onSelectChange,
  onRevoke,
  onClick,
}: {
  apiKey: APIKey;
  scopeLabelMap: Map<string, string>;
  canManage: boolean;
  selected: boolean;
  onSelectChange: (on: boolean) => void;
  onRevoke: () => void;
  onClick: () => void;
}) {
  const isExpired = k.expires_at && new Date(k.expires_at) < new Date();
  const isRevoked = !!k.revoked_at;
  const isInactive = !k.is_active;
  const dimmed = isExpired || isRevoked || isInactive;

  const copyPrefix = (e: React.MouseEvent) => {
    e.stopPropagation();
    copyToClipboard(k.key_prefix);
    toast.success("Prefix copied");
  };

  return (
    <Card
      className={`cursor-pointer ${dimmed ? "border-dashed opacity-60" : ""}`}
      onClick={onClick}
      role="button"
      tabIndex={0}
      onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); onClick(); } }}
      aria-label={`View API key ${k.name}`}
    >
      <CardHeader className="pb-3">
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-start gap-3 min-w-0 flex-1">
            {canManage && !isRevoked && (
              <input
                type="checkbox"
                className="mt-3 h-4 w-4 shrink-0 accent-primary"
                checked={selected}
                onClick={(e) => e.stopPropagation()}
                onKeyDown={(e) => e.stopPropagation()}
                onChange={(e) => onSelectChange(e.target.checked)}
                aria-label={`Select API key ${k.name}`}
              />
            )}
            <div className="flex items-center justify-center h-10 w-10 rounded-lg shrink-0 bg-muted text-muted-foreground">
              <Key className="h-5 w-5" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2 flex-wrap">
                <CardTitle className="text-sm truncate">{k.name}</CardTitle>
                <ApiKeyStatusBadge apiKey={k} className="shrink-0" />
              </div>
              <button
                onClick={copyPrefix}
                className="mt-1 flex items-center gap-1 text-xs font-mono text-muted-foreground hover:text-foreground transition-colors duration-150 group"
              >
                {k.key_prefix}•••
                <Copy className="h-3 w-3 opacity-0 group-hover:opacity-100 transition-opacity duration-150" />
              </button>
            </div>
          </div>
          {canManage && !isRevoked && <div onClick={(e) => e.stopPropagation()}>
            <ConfirmDialog
              trigger={
                <Button variant="ghost" size="sm" className="text-destructive hover:text-destructive shrink-0" aria-label={`Revoke API key "${k.name}"`}>
                  <Trash2 className="h-4 w-4" />
                </Button>
              }
              title="Revoke API key?"
              description={`"${k.name}" will immediately stop working. This cannot be undone.`}
              onConfirm={onRevoke}
            />
          </div>}
        </div>
      </CardHeader>
      <CardContent className="pt-0 space-y-2">
        {/* Scopes */}
        <div className="flex flex-wrap gap-1.5">
          {k.scopes?.slice(0, 6).map((s) => (
            <Badge key={s} variant="outline" className="text-xs">
              {scopeLabelMap.get(s) ?? s}
            </Badge>
          ))}
          {k.scopes && k.scopes.length > 6 && (
            <Badge variant="outline" className="text-xs">+{k.scopes.length - 6} more</Badge>
          )}
        </div>

        {/* Meta */}
        <div className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
          <span className="flex items-center gap-1">
            <Clock className="h-3 w-3" />
            Created {new Date(k.created_at).toLocaleDateString()}
          </span>
          {k.expires_at ? (
            <span>{isExpired ? "Expired" : "Expires"} {new Date(k.expires_at).toLocaleDateString()}</span>
          ) : (
            <span>No expiration</span>
          )}
          {typeof k.request_count === "number" && (
            <span className="flex items-center gap-1">
              <Activity className="h-3 w-3" />
              {k.request_count.toLocaleString()} requests
            </span>
          )}
          {k.allowed_ips && k.allowed_ips.length > 0 && (
            <span className="flex items-center gap-1">
              <Globe className="h-3 w-3" />
              {k.allowed_ips.length} IP{k.allowed_ips.length !== 1 ? "s" : ""}
            </span>
          )}
          <span className="ml-auto">
            {k.last_used_at ? `Last used ${new Date(k.last_used_at).toLocaleDateString()}` : "Never used"}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}
