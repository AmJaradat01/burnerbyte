"use client";

import { useState } from "react";
import { useUpdateApiKey } from "@/hooks/use-api-keys";
import { useSetSelection } from "@/hooks/use-set-selection";
import { apiKeyUpdateBody } from "@/lib/api-key-form";
import type { PermissionInfo } from "@/hooks/use-roles";
import type { APIKey } from "@/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ScopePicker } from "./scope-picker";

/** The creator's edit: name, active, scopes and IP allowlist. Sends only changes. */
export function EditApiKeyDialog({
  apiKey: key,
  orgId,
  teamId,
  teamPermissions,
  open,
  onOpenChange,
  onSaved,
}: {
  apiKey: APIKey;
  orgId: string;
  teamId: string;
  teamPermissions: PermissionInfo[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const [name, setName] = useState(key.name);
  const [isActive, setIsActive] = useState(key.is_active);
  const { selected: scopes, toggle: toggleScope, selectAll: selectAllGroup, deselectAll: deselectAllGroup } = useSetSelection(key.scopes ?? []);
  const [allowedIps, setAllowedIps] = useState((key.allowed_ips ?? []).join(", "));
  const update = useUpdateApiKey(orgId, teamId, key.id);
  const saving = update.isPending;

  const save = () => {
    const body = apiKeyUpdateBody(key, { name, isActive, scopes, allowedIps });
    if (Object.keys(body).length === 0) {
      onOpenChange(false);
      return;
    }
    update.mutate(body, { onSuccess: onSaved });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Edit API Key</DialogTitle>
          <DialogDescription>
            Update the name, scopes, status, or IP allowlist for this key.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-5">
          {/* Name */}
          <div className="space-y-2">
            <Label>Name</Label>
            <Input value={name} onChange={(e) => setName(e.target.value)} />
          </div>

          {/* Active toggle */}
          <div className="flex items-center justify-between">
            <div>
              <Label>Active</Label>
              <p className="text-xs text-muted-foreground">Inactive keys reject all requests.</p>
            </div>
            <Switch aria-label="Active" checked={isActive} onCheckedChange={setIsActive} />
          </div>

          {/* Scopes */}
          <div className="space-y-2">
            <Label>Scopes</Label>
            <ScopePicker
              teamPermissions={teamPermissions}
              selected={scopes}
              onToggle={toggleScope}
              onSelectAllGroup={selectAllGroup}
              onDeselectAllGroup={deselectAllGroup}
            />
          </div>

          {/* IP Allowlist */}
          <div className="space-y-2">
            <Label>IP Allowlist</Label>
            <Textarea
              value={allowedIps}
              onChange={(e) => setAllowedIps(e.target.value)}
              placeholder="Comma-separated IPs or CIDRs"
              rows={2}
            />
            <p className="text-xs text-muted-foreground">
              Leave empty to allow requests from any IP.
            </p>
          </div>
        </div>

        <DialogFooter>
          <Button onClick={save} className="w-full" disabled={!name.trim() || scopes.size === 0 || saving}>
            {saving ? "Saving…" : "Save Changes"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
