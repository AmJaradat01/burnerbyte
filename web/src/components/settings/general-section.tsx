"use client";

import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { toast } from "sonner";
import { CheckCircle2, Clock, Lock, Paperclip, RefreshCw, Save, Settings, Shield } from "lucide-react";
import { OrgDangerZone } from "@/components/settings/org-danger-zone";
import { useLeaveQuestionOpen, useUnsavedChanges } from "@/components/settings/unsaved-changes";
import type { Organization, OrgSettings } from "@/types";
import { errorMessage } from "@/lib/errors";
import { diffOrgIdentity, diffOrgSettings } from "@/lib/org-settings";

/**
 * General: the organization's identity (name, logo) and its policies. Edits
 * autosave after two seconds (held while the page asks whether to discard
 * them); Save Settings saves at once.
 */
export function GeneralSection({ org, onSaved }: { org: Organization; onSaved: () => void | Promise<void> }) {
  const [name, setName] = useState(org.name);
  const [logoUrl, setLogoUrl] = useState(org.logo_url ?? "");
  const [settings, setSettings] = useState<OrgSettings>(org.settings || {});
  const [saving, setSaving] = useState(false);
  const [autoSaveStatus, setAutoSaveStatus] = useState<"idle" | "saving" | "saved">("idle");

  // Re-sync local state when the org refreshes (after a save, or another
  // admin's change). A render-time adjustment keyed on the org version, so
  // the form never renders one frame of stale values.
  const orgVersion = `${org.id}|${org.updated_at}`;
  const [syncedVersion, setSyncedVersion] = useState(orgVersion);
  if (orgVersion !== syncedVersion) {
    setSyncedVersion(orgVersion);
    setName(org.name);
    setLogoUrl(org.logo_url ?? "");
    setSettings(org.settings || {});
  }

  // Only what the user edited is sent. Echoing the whole settings object back
  // made every save fail for org admins once a system admin had set a quota.
  const identityPatch = diffOrgIdentity(org, name, logoUrl);
  const settingsPatch = diffOrgSettings(org.settings || {}, settings);
  const nameError = name.trim() === "" ? "Name is required" : null;
  const dirty = Object.keys(identityPatch).length > 0 || Object.keys(settingsPatch).length > 0;
  useUnsavedChanges(dirty);
  // While the user is asked whether to discard these edits, they are not
  // saved behind the question; keeping them starts the two seconds again.
  const asking = useLeaveQuestionOpen();

  const persist = async () => {
    if (Object.keys(identityPatch).length > 0) await api.patch(`/orgs/${org.id}`, identityPatch);
    if (Object.keys(settingsPatch).length > 0) await api.put(`/orgs/${org.id}/settings`, settingsPatch);
    await onSaved();
  };

  // Autosave with 2-second debounce
  const patchKey = JSON.stringify([identityPatch, settingsPatch]);
  useEffect(() => {
    if (!dirty || nameError || asking) return;
    const timeout = setTimeout(async () => {
      setAutoSaveStatus("saving");
      try {
        await persist();
        setAutoSaveStatus("saved");
        setTimeout(() => setAutoSaveStatus("idle"), 2000);
      } catch (err) {
        setAutoSaveStatus("idle");
        toast.error(errorMessage(err, "Autosave failed"));
      }
    }, 2000);
    return () => clearTimeout(timeout);
  }, [dirty, nameError, patchKey, asking]); // eslint-disable-line react-hooks/exhaustive-deps

  const save = async () => {
    if (nameError) { toast.error(nameError); return; }
    setSaving(true);
    try {
      await persist();
      toast.success("Settings saved");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Save failed");
    } finally {
      setSaving(false);
    }
  };

  const set = <K extends keyof OrgSettings>(key: K, val: OrgSettings[K]) => setSettings({ ...settings, [key]: val });

  return (
    <div className="space-y-6">
      <div className="grid gap-6 md:grid-cols-2">
        <div className="space-y-6">
          {/* Org identity */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <div className="h-7 w-7 rounded-md bg-muted flex items-center justify-center">
                  <Settings className="h-4 w-4 text-muted-foreground" />
                </div>
                Organization
              </CardTitle>
              <CardDescription>Name and branding for your org.</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="flex items-center gap-4 pb-2">
                {logoUrl ? (
                  /* eslint-disable-next-line @next/next/no-img-element */
                  <img src={logoUrl} alt="" className="h-14 w-14 rounded-lg border object-cover" onError={(e) => { (e.target as HTMLImageElement).style.display = "none"; }} />
                ) : (
                  <div className="flex h-14 w-14 items-center justify-center rounded-lg bg-muted text-xl font-bold text-muted-foreground">
                    {name.charAt(0).toUpperCase()}
                  </div>
                )}
                <div>
                  <p className="font-semibold">{name}</p>
                  <p className="text-xs text-muted-foreground font-mono">{org.slug}</p>
                  <p className="text-xs text-muted-foreground mt-0.5">Created {new Date(org.created_at).toLocaleDateString()}</p>
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="org-name">Name</Label>
                <Input id="org-name" value={name} onChange={(e) => setName(e.target.value)} aria-invalid={!!nameError} />
                {nameError && <p className="text-xs text-destructive">{nameError}</p>}
              </div>
              <div className="space-y-2">
                <Label htmlFor="org-slug">Slug</Label>
                <Input id="org-slug" value={org.slug} disabled className="bg-muted font-mono" />
              </div>
              <div className="space-y-2">
                <Label htmlFor="org-logo-url">Logo URL</Label>
                <Input id="org-logo-url" value={logoUrl} onChange={(e) => setLogoUrl(e.target.value)} placeholder="https://..." />
              </div>
            </CardContent>
          </Card>


        </div>

        <div className="space-y-6">
          {/* Policies */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <div className="h-7 w-7 rounded-md bg-muted flex items-center justify-center">
                  <Shield className="h-4 w-4 text-muted-foreground" />
                </div>
                Organization Policies
              </CardTitle>
              <CardDescription>Security and feature policies for this organization.</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
                <div className="flex items-center gap-3">
                  <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                    <Paperclip className="h-4 w-4 text-muted-foreground" />
                  </div>
                  <div>
                    <Label htmlFor="org-attachments-enabled">Attachments enabled</Label>
                    <p className="text-xs text-muted-foreground">Allow file attachments on emails</p>
                  </div>
                </div>
                <Switch id="org-attachments-enabled" checked={settings.attachments_enabled ?? true} onCheckedChange={(v) => set("attachments_enabled", v)} />
              </div>
              <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
                <div className="flex items-center gap-3">
                  <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                    <Lock className="h-4 w-4 text-muted-foreground" />
                  </div>
                  <div>
                    <Label htmlFor="org-enforce-sso">Enforce SSO</Label>
                    <p className="text-xs text-muted-foreground">Require SSO for all members</p>
                  </div>
                </div>
                <Switch id="org-enforce-sso" checked={settings.enforce_sso ?? false} onCheckedChange={(v) => {
                  if (v) { toast.warning("Make sure SSO is configured before enforcing — members won't be able to sign in with passwords.", { duration: 6000 }); }
                  set("enforce_sso", v);
                }} />
              </div>
              <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
                <div className="flex items-center gap-3">
                  <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                    <Clock className="h-4 w-4 text-muted-foreground" />
                  </div>
                  <div>
                    <Label htmlFor="org-default-inbox-ttl">Default Inbox TTL</Label>
                    <p className="text-xs text-muted-foreground">Override platform default for this org</p>
                  </div>
                </div>
                <Input id="org-default-inbox-ttl" value={settings.default_inbox_ttl ?? ""} onChange={(e) => set("default_inbox_ttl", e.target.value)} placeholder="1h" className="h-8 w-24 text-xs text-right font-mono" />
              </div>
              <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
                <div className="flex items-center gap-3">
                  <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                    <Clock className="h-4 w-4 text-muted-foreground" />
                  </div>
                  <div>
                    <Label htmlFor="org-max-inbox-ttl">Max Inbox TTL</Label>
                    <p className="text-xs text-muted-foreground">Maximum inbox lifetime for this org</p>
                  </div>
                </div>
                <Input id="org-max-inbox-ttl" value={settings.max_inbox_ttl ?? ""} onChange={(e) => set("max_inbox_ttl", e.target.value)} placeholder="24h" className="h-8 w-24 text-xs text-right font-mono" />
              </div>
              <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
                <div className="flex items-center gap-3">
                  <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                    <RefreshCw className="h-4 w-4 text-muted-foreground" />
                  </div>
                  <div>
                    <Label htmlFor="org-renewal-policy">Renewal Policy</Label>
                    <p className="text-xs text-muted-foreground">How inbox renewal duration is determined</p>
                  </div>
                </div>
                <Select value={settings.renewal_policy ?? "original"} onValueChange={(v) => set("renewal_policy", v)}>
                  <SelectTrigger id="org-renewal-policy" className="h-8 w-32 text-xs"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="original">Original TTL</SelectItem>
                    <SelectItem value="default">System default</SelectItem>
                    <SelectItem value="fixed">Fixed duration</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              {settings.renewal_policy === "fixed" && (
                <div className="flex items-center justify-between rounded-lg border border-dashed p-3 ml-11">
                  <div>
                    <Label htmlFor="org-renewal-ttl">Fixed Renewal Duration</Label>
                    <p className="text-xs text-muted-foreground">Duration used for all renewals (e.g. 30m, 1h)</p>
                  </div>
                  <Input id="org-renewal-ttl" value={settings.renewal_ttl ?? ""} onChange={(e) => set("renewal_ttl", e.target.value)} placeholder="1h" className="h-8 w-24 text-xs text-right font-mono" />
                </div>
              )}
            </CardContent>
          </Card>

          <OrgDangerZone org={org} onDeleted={onSaved} />
        </div>
      </div>

      {dirty && (
        <div className="sticky bottom-4 flex items-center justify-end gap-3">
          {autoSaveStatus === "saving" && <span className="text-xs text-muted-foreground" role="status">Saving…</span>}
          {autoSaveStatus === "saved" && (
            <span className="flex items-center gap-1 text-xs text-success" role="status">
              <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
              Saved
            </span>
          )}
          <Button onClick={save} disabled={saving || !!nameError} size="lg" className="gap-2">
            <Save className="h-4 w-4" aria-hidden="true" />
            {saving ? "Saving…" : "Save Settings"}
          </Button>
        </div>
      )}
    </div>
  );
}
