"use client";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Key, Plus, Trash2 } from "lucide-react";
import { useOrgStore } from "@/stores/org-store";
import { DomainMappingsSection } from "./domain-mappings-section";
import type { SSOProviderEditor } from "./use-sso-provider-editor";

/** The inline create/edit card for an SSO provider. */
export function SSOProviderForm({ editor }: { editor: SSOProviderEditor }) {
  const { editing, touched, errors, handleFieldChange, handleFieldBlur, set, save, saving, isFormValid, cancel } = editor;
  const teams = useOrgStore((s) => s.teams);
  if (!editing) return null;

  return (
    <Card className="border-primary/50">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <div className="h-7 w-7 rounded-md bg-primary/10 flex items-center justify-center">
            <Key className="h-4 w-4 text-primary" />
          </div>
          {editing.id ? "Edit Provider" : "Add Provider"}
        </CardTitle>
        <CardDescription>Configure SSO provider settings.</CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid grid-cols-2 gap-3">
          <div className="space-y-1">
            <Label className="text-xs">Name <span className="text-destructive">*</span></Label>
            <Input value={editing.name ?? ""} onChange={(e) => handleFieldChange("name", e.target.value)} onBlur={() => handleFieldBlur("name")} placeholder="e.g. google, github-corp" className="h-8 text-xs" disabled={!!editing.id} />
            {touched.name && errors.name && <p className="text-[10px] text-destructive">{errors.name}</p>}
          </div>
          <div className="space-y-1">
            <Label className="text-xs">Provider Type</Label>
            <Select value={editing.provider_type ?? "google"} onValueChange={(v) => set("provider_type", v)}>
              <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="google">Google</SelectItem>
                <SelectItem value="github">GitHub</SelectItem>
                <SelectItem value="azure">Azure AD</SelectItem>
                <SelectItem value="okta">Okta</SelectItem>
                <SelectItem value="oidc">Generic OIDC</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>

        {editing.provider_type === "azure" && (
          <div className="space-y-1">
            <Label className="text-xs">Tenant ID</Label>
            <Input value={editing.tenant_id ?? ""} onChange={(e) => set("tenant_id", e.target.value)} placeholder="your-tenant-id" className="h-8 font-mono text-xs" />
          </div>
        )}
        {(editing.provider_type === "okta" || editing.provider_type === "oidc") && (
          <div className="space-y-1">
            <Label className="text-xs">Issuer URL</Label>
            <Input value={editing.issuer_url ?? ""} onChange={(e) => set("issuer_url", e.target.value)} placeholder="https://your-idp.com" className="h-8 font-mono text-xs" />
          </div>
        )}

        <div className="space-y-1">
          <Label className="text-xs">Client ID <span className="text-destructive">*</span></Label>
          <Input value={editing.client_id ?? ""} onChange={(e) => handleFieldChange("client_id", e.target.value)} onBlur={() => handleFieldBlur("client_id")} placeholder="your-client-id" className="h-8 font-mono text-xs" />
          {touched.client_id && errors.client_id && <p className="text-[10px] text-destructive">{errors.client_id}</p>}
        </div>
        <div className="space-y-1">
          <Label className="text-xs">Client Secret <span className="text-destructive">*</span></Label>
          <Input type="password" value={editing.client_secret ?? ""} onChange={(e) => handleFieldChange("client_secret", e.target.value)} onBlur={() => handleFieldBlur("client_secret")} placeholder="your-client-secret" className="h-8 font-mono text-xs" />
          {touched.client_secret && errors.client_secret && <p className="text-[10px] text-destructive">{errors.client_secret}</p>}
        </div>
        <div className="space-y-1">
          <Label className="text-xs">Redirect URL <span className="text-destructive">*</span></Label>
          <Input value={editing.redirect_url ?? ""} onChange={(e) => handleFieldChange("redirect_url", e.target.value)} onBlur={() => handleFieldBlur("redirect_url")} placeholder="https://your-domain/api/v1/auth/sso/{name}/callback" className="h-8 font-mono text-xs" />
          {touched.redirect_url && errors.redirect_url && <p className="text-[10px] text-destructive">{errors.redirect_url}</p>}
        </div>

        <div className="border-t pt-3 space-y-3">
          <div className="flex items-center justify-between">
            <div>
              <Label className="text-xs">Enabled</Label>
              <p className="text-[11px] text-muted-foreground">Show this provider on login pages</p>
            </div>
            <Switch aria-label="Enabled" checked={editing.enabled ?? true} onCheckedChange={(v) => set("enabled", v)} />
          </div>
          <div className="flex items-center justify-between">
            <div>
              <Label className="text-xs">Auto-provision users</Label>
              <p className="text-[11px] text-muted-foreground">Automatically add new SSO users to the organization</p>
            </div>
            <Switch aria-label="Auto-provision users" checked={editing.auto_provision ?? false} onCheckedChange={(v) => set("auto_provision", v)} />
          </div>
          <div className={`grid grid-cols-2 gap-3 ${!editing.auto_provision ? "opacity-60" : ""}`}>
            <div className="space-y-1">
              <Label className="text-xs">Default Org Role</Label>
              <Select value={editing.default_org_role ?? "member"} onValueChange={(v) => set("default_org_role", v)}>
                <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="member">Member</SelectItem>
                  <SelectItem value="admin">Admin</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1">
              <Label className="text-xs">Default Team Role</Label>
              <Select value={editing.default_team_role ?? "member"} onValueChange={(v) => set("default_team_role", v)}>
                <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="member">Member</SelectItem>
                  <SelectItem value="lead">Lead</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
          <div className={`${!editing.auto_provision ? "opacity-60" : ""}`}>
            <div className="space-y-1">
              <Label className="text-xs">Default Team</Label>
              <Select value={editing.default_team_id || "__none__"} onValueChange={(v) => set("default_team_id", v === "__none__" ? undefined : v)}>
                <SelectTrigger className="h-8"><SelectValue placeholder="No default team" /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="__none__">None</SelectItem>
                  {teams.map((t) => (
                    <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>
                  ))}
                  {editing.default_team_id && !teams.some((t) => t.id === editing.default_team_id) && (
                    <SelectItem value={editing.default_team_id}>{editing.default_team_id.slice(0, 8)}…</SelectItem>
                  )}
                </SelectContent>
              </Select>
            </div>
          </div>
          <p className="text-[11px] text-muted-foreground">These roles are applied when auto-provision is enabled.</p>
          <div className="space-y-1">
            <Label className="text-xs">Allowed Email Domains</Label>
            <Input value={editing.allowed_domains ?? ""} onChange={(e) => set("allowed_domains", e.target.value)} placeholder="company.com, corp.com" className="h-8 text-xs" />
          </div>
        </div>

        {/* Claim Mappings Editor */}
        <div className="border-t pt-3 space-y-2">
          <div className="flex items-center justify-between">
            <Label className="text-xs font-semibold">Claim Mappings</Label>
            <Button variant="outline" size="sm" className="h-6 text-xs gap-1" onClick={() => {
              const mappings = [...(editing.claim_mappings ?? []), { claim_name: "", claim_value: "", org_role: "member", team_id: "", team_role: "" }];
              set("claim_mappings", mappings);
            }}>
              <Plus className="h-3 w-3" /> Add Rule
            </Button>
          </div>
          {(editing.claim_mappings ?? []).map((m, i) => (
            <div key={i} className="relative rounded-lg border p-3 space-y-2">
              <Button variant="ghost" size="sm" className="absolute top-2 right-2 h-6 w-6 p-0" aria-label="Remove claim mapping" title="Remove" onClick={() => {
                const mappings = (editing.claim_mappings ?? []).filter((_, idx) => idx !== i);
                set("claim_mappings", mappings);
              }}>
                <Trash2 className="h-3 w-3" />
              </Button>
              <div className="grid grid-cols-2 gap-2">
                <div className="space-y-1">
                  <Label className="text-[10px]">Claim Name</Label>
                  <Input value={m.claim_name} onChange={(e) => {
                    const mappings = [...(editing.claim_mappings ?? [])];
                    mappings[i] = { ...mappings[i], claim_name: e.target.value };
                    set("claim_mappings", mappings);
                  }} placeholder="claim" className="h-7 text-xs" />
                </div>
                <div className="space-y-1">
                  <Label className="text-[10px]">Claim Value</Label>
                  <Input value={m.claim_value} onChange={(e) => {
                    const mappings = [...(editing.claim_mappings ?? [])];
                    mappings[i] = { ...mappings[i], claim_value: e.target.value };
                    set("claim_mappings", mappings);
                  }} placeholder="value" className="h-7 text-xs" />
                </div>
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div className="space-y-1">
                  <Label className="text-[10px]">Org Role</Label>
                  <Input value={m.org_role} onChange={(e) => {
                    const mappings = [...(editing.claim_mappings ?? [])];
                    mappings[i] = { ...mappings[i], org_role: e.target.value };
                    set("claim_mappings", mappings);
                  }} placeholder="org role" className="h-7 text-xs" />
                </div>
                <div className="space-y-1">
                  <Label className="text-[10px]">Team</Label>
                  <Select value={m.team_id || "__none__"} onValueChange={(v) => {
                    const mappings = [...(editing.claim_mappings ?? [])];
                    mappings[i] = { ...mappings[i], team_id: v === "__none__" ? "" : v };
                    set("claim_mappings", mappings);
                  }}>
                    <SelectTrigger className="h-7 text-xs"><SelectValue placeholder="No team" /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__none__">No team</SelectItem>
                      {teams.map((t) => (
                        <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>
                      ))}
                      {m.team_id && !teams.some((t) => t.id === m.team_id) && (
                        <SelectItem value={m.team_id}>{m.team_id.slice(0, 8)}…</SelectItem>
                      )}
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1">
                  <Label className="text-[10px]">Team Role</Label>
                  <Input value={m.team_role ?? ""} onChange={(e) => {
                    const mappings = [...(editing.claim_mappings ?? [])];
                    mappings[i] = { ...mappings[i], team_role: e.target.value };
                    set("claim_mappings", mappings);
                  }} placeholder="team role" className="h-7 text-xs" />
                </div>
              </div>
            </div>
          ))}
        </div>

        {/* Domain Mappings Section (only for existing providers) */}
        {editing.id && (
          <DomainMappingsSection providerId={editing.id} providerName={editing.name ?? ""} />
        )}

        <div className="flex gap-2 pt-2">
          <Button onClick={save} disabled={saving || !isFormValid} size="sm">
            {saving ? "Saving…" : editing.id ? "Update Provider" : "Create Provider"}
          </Button>
          <Button variant="outline" size="sm" onClick={cancel}>Cancel</Button>
        </div>
      </CardContent>
    </Card>
  );
}
