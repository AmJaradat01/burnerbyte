"use client";

import { useState } from "react";
import { useCreateApiKey } from "@/hooks/use-api-keys";
import { useSetSelection } from "@/hooks/use-set-selection";
import { apiKeyCreateBody, EXPIRY_OPTIONS } from "@/lib/api-key-form";
import type { PermissionInfo } from "@/hooks/use-roles";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Plus } from "lucide-react";
import { RawKeyDisplay } from "./raw-key-display";
import { ScopePicker } from "./scope-picker";

/** "Create API Key": name, scopes, expiry and IP allowlist, then the key once. */
export function CreateApiKeyDialog({
  orgId,
  teamId,
  teamPermissions,
}: {
  orgId: string;
  teamId: string;
  teamPermissions: PermissionInfo[];
}) {
  const [name, setName] = useState("");
  const { selected: scopes, setSelected: setScopes, toggle: toggleScope, selectAll: selectAllGroup, deselectAll: deselectAllGroup } = useSetSelection();
  const [expiresIn, setExpiresIn] = useState("");
  const [allowedIps, setAllowedIps] = useState("");
  const [rawKey, setRawKey] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const createKey = useCreateApiKey(orgId, teamId);
  const creating = createKey.isPending;

  const create = () => {
    if (!name.trim() || scopes.size === 0 || creating) return;
    createKey.mutate(apiKeyCreateBody({ name, scopes, expiresIn, allowedIps }), {
      onSuccess: (res) => setRawKey(res.raw_key ?? null),
    });
  };

  const close = () => {
    setOpen(false);
    setRawKey(null);
    setName("");
    setScopes(new Set());
    setExpiresIn("");
    setAllowedIps("");
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v) close();
        else setOpen(true);
      }}
    >
      <DialogTrigger asChild>
        <Button className="gap-2">
          <Plus className="h-4 w-4" /> Create API Key
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-2xl max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{rawKey ? "API Key Created" : "Create an API key"}</DialogTitle>
          {!rawKey && (
            <DialogDescription>
              Keys are hashed with SHA-256 and cannot be recovered. Copy it immediately after creation.
            </DialogDescription>
          )}
        </DialogHeader>
        {rawKey ? (
          <RawKeyDisplay rawKey={rawKey} onDone={close} />
        ) : (
          <div className="space-y-5">
            {/* Name */}
            <div className="space-y-2">
              <Label htmlFor="api-key-name">Name</Label>
              <Input
                id="api-key-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="e.g. CI Pipeline"
                onKeyDown={(e) => e.key === "Enter" && create()}
              />
            </div>

            {/* Scopes */}
            <div className="space-y-2">
              <Label>Scopes</Label>
              {teamPermissions.length === 0 ? (
                <p className="text-sm text-muted-foreground">Loading available scopes…</p>
              ) : (
                <ScopePicker
                  teamPermissions={teamPermissions}
                  selected={scopes}
                  onToggle={toggleScope}
                  onSelectAllGroup={selectAllGroup}
                  onDeselectAllGroup={deselectAllGroup}
                />
              )}
              {scopes.size === 0 && teamPermissions.length > 0 && (
                <p className="text-xs text-destructive">Select at least one scope</p>
              )}
            </div>

            {/* Expiration */}
            <div className="space-y-2">
              <Label htmlFor="api-key-expiration">Expiration</Label>
              <Select value={expiresIn} onValueChange={setExpiresIn}>
                <SelectTrigger id="api-key-expiration">
                  <SelectValue placeholder="No expiration" />
                </SelectTrigger>
                <SelectContent>
                  {EXPIRY_OPTIONS.map((o) => (
                    <SelectItem key={o.value || "none"} value={o.value || "none"}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            {/* IP Allowlist */}
            <div className="space-y-2">
              <Label htmlFor="api-key-allowed-ips">IP Allowlist (optional)</Label>
              <Textarea
                id="api-key-allowed-ips"
                value={allowedIps}
                onChange={(e) => setAllowedIps(e.target.value)}
                placeholder="Comma-separated IPs or CIDRs, e.g. 10.0.0.1, 192.168.0.0/24"
                rows={2}
              />
              <p className="text-xs text-muted-foreground">
                Leave empty to allow requests from any IP.
              </p>
            </div>

            <Button
              onClick={create}
              className="w-full"
              disabled={!name.trim() || scopes.size === 0 || creating}
            >
              {creating ? "Creating…" : "Create API Key"}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
