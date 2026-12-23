"use client";

import { useState } from "react";
import { useAuthStore } from "@/stores/auth-store";
import { apiKeyActions } from "@/lib/api-key-actions";
import { useApiKeyDetail, useDeactivateApiKey, useRevokeApiKey, useRotateApiKey } from "@/hooks/use-api-keys";
import type { PermissionInfo } from "@/hooks/use-roles";
import type { APIKey } from "@/types";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Edit2, Globe, Power, RefreshCw, Shield, Trash2 } from "lucide-react";
import { ApiKeyStatusBadge } from "./api-key-status-badge";
import { EditApiKeyDialog } from "./edit-api-key-dialog";
import { RawKeyDisplay } from "./raw-key-display";

/**
 * A key's details and the actions the viewer may take on it: the creator may
 * edit and rotate; any manager may deactivate and revoke.
 */
export function ApiKeyDetailDialog({
  apiKey: initialKey,
  orgId,
  teamId,
  canManage,
  teamPermissions,
  scopeLabelMap,
  open,
  onOpenChange,
}: {
  apiKey: APIKey;
  orgId: string;
  teamId: string;
  canManage: boolean;
  teamPermissions: PermissionInfo[];
  scopeLabelMap: Map<string, string>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [editing, setEditing] = useState(false);
  const [rotatedKey, setRotatedKey] = useState<string | null>(null);

  // Fetch fresh detail
  const { data: key } = useApiKeyDetail(orgId, teamId, initialKey, open);

  const isExpired = key.expires_at && new Date(key.expires_at) < new Date();
  const userId = useAuthStore((s) => s.user?.id);
  const actions = apiKeyActions(key, { userId, canManage });
  const rotate = useRotateApiKey(orgId, teamId, key.id);
  const deactivate = useDeactivateApiKey(orgId, teamId, key.id);
  const revoke = useRevokeApiKey(orgId, teamId);
  const rotating = rotate.isPending;
  const deactivating = deactivate.isPending;

  if (editing) {
    return (
      <EditApiKeyDialog
        apiKey={key}
        orgId={orgId}
        teamId={teamId}
        teamPermissions={teamPermissions}
        open={open}
        onOpenChange={(v) => {
          if (!v) {
            setEditing(false);
            onOpenChange(false);
          }
        }}
        onSaved={() => setEditing(false)}
      />
    );
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{key.name}</DialogTitle>
          <DialogDescription>
            <span className="font-mono text-xs">{key.key_prefix}•••</span>
          </DialogDescription>
        </DialogHeader>

        {rotatedKey ? (
          <RawKeyDisplay
            rawKey={rotatedKey}
            onDone={() => {
              setRotatedKey(null);
            }}
          />
        ) : (
          <div className="space-y-4">
            {/* Status */}
            <div className="flex items-center gap-2">
              <ApiKeyStatusBadge apiKey={key} />
            </div>

            <Separator />

            {/* Details grid */}
            <div className="grid grid-cols-2 gap-3 text-sm">
              <div>
                <p className="text-muted-foreground text-xs">Created</p>
                <p>{new Date(key.created_at).toLocaleDateString()}</p>
              </div>
              <div>
                <p className="text-muted-foreground text-xs">Expiration</p>
                <p>
                  {key.expires_at
                    ? `${isExpired ? "Expired" : "Expires"} ${new Date(key.expires_at).toLocaleDateString()}`
                    : "Never"}
                </p>
              </div>
              <div>
                <p className="text-muted-foreground text-xs">Last Used</p>
                <p>{key.last_used_at ? new Date(key.last_used_at).toLocaleDateString() : "Never"}</p>
              </div>
              <div>
                <p className="text-muted-foreground text-xs">Requests</p>
                <p>{typeof key.request_count === "number" ? key.request_count.toLocaleString() : "—"}</p>
              </div>
              {key.last_used_ip && (
                <div>
                  <p className="text-muted-foreground text-xs">Last Used IP</p>
                  <p className="font-mono text-xs">{key.last_used_ip}</p>
                </div>
              )}
              {key.created_by_email && (
                <div>
                  <p className="text-muted-foreground text-xs">Created By</p>
                  <p className="truncate">{key.created_by_name || key.created_by_email}</p>
                </div>
              )}
            </div>

            {/* IP Allowlist */}
            {key.allowed_ips && key.allowed_ips.length > 0 && (
              <>
                <Separator />
                <div>
                  <p className="text-xs text-muted-foreground mb-1.5 flex items-center gap-1">
                    <Globe className="h-3 w-3" /> IP Allowlist
                  </p>
                  <div className="flex flex-wrap gap-1.5">
                    {key.allowed_ips.map((ip) => (
                      <Badge key={ip} variant="outline" className="font-mono text-xs">
                        {ip}
                      </Badge>
                    ))}
                  </div>
                </div>
              </>
            )}

            {/* Scopes */}
            <Separator />
            <div>
              <p className="text-xs text-muted-foreground mb-1.5 flex items-center gap-1">
                <Shield className="h-3 w-3" /> Scopes ({key.scopes?.length ?? 0})
              </p>
              <div className="flex flex-wrap gap-1.5">
                {key.scopes?.map((s) => (
                  <Badge key={s} variant="outline" className="text-xs">
                    {scopeLabelMap.get(s) ?? s}
                  </Badge>
                ))}
              </div>
            </div>

            {/* Actions */}
            {(actions.edit || actions.rotate || actions.deactivate || actions.revoke) && (
              <>
                <Separator />
                <div className="flex flex-wrap gap-2">
                  {actions.edit && (
                    <Button variant="outline" size="sm" className="gap-1.5" onClick={() => setEditing(true)}>
                      <Edit2 className="h-3.5 w-3.5" /> Edit
                    </Button>
                  )}
                  {actions.rotate && (
                  <ConfirmDialog
                    trigger={
                      <Button variant="outline" size="sm" className="gap-1.5" disabled={rotating}>
                        <RefreshCw className={`h-3.5 w-3.5 ${rotating ? "animate-spin" : ""}`} /> Rotate
                      </Button>
                    }
                    title="Rotate API key?"
                    description="The current key will be invalidated and a new one generated. Any systems using the old key will stop working."
                    onConfirm={() => rotate.mutate(undefined, { onSuccess: (res) => setRotatedKey(res.raw_key ?? null) })}
                    variant="default"
                  />
                  )}
                  {actions.deactivate && (
                    <ConfirmDialog
                      trigger={
                        <Button variant="outline" size="sm" className="gap-1.5" disabled={deactivating}>
                          <Power className="h-3.5 w-3.5" /> Deactivate
                        </Button>
                      }
                      title="Deactivate API key?"
                      description={`"${key.name}" will stop working until its creator re-activates it. Only the creator can edit or rotate this key.`}
                      onConfirm={() => deactivate.mutate()}
                      variant="default"
                    />
                  )}
                  {actions.revoke && (
                  <ConfirmDialog
                    trigger={
                      <Button variant="outline" size="sm" className="gap-1.5 text-destructive hover:text-destructive">
                        <Trash2 className="h-3.5 w-3.5" /> Revoke
                      </Button>
                    }
                    title="Revoke API key?"
                    description={`"${key.name}" will immediately stop working. This cannot be undone.`}
                    onConfirm={() => revoke.mutate(key.id, { onSuccess: () => onOpenChange(false) })}
                  />
                  )}
                </div>
                {!actions.edit && actions.revoke && (
                  <p className="text-xs text-muted-foreground">
                    Only the key&apos;s creator{key.created_by_email ? ` (${key.created_by_email})` : ""} can edit or rotate it.
                  </p>
                )}
              </>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
