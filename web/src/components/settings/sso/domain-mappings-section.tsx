"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { useOrgStore } from "@/stores/org-store";
import { useRoles } from "@/hooks/use-roles";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { toast } from "sonner";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { DomainMappingPreviewInput, DomainMappingPreviewResultView, useDomainMappingPreview } from "./domain-mapping-preview";
import type { SSODomainMapping } from "./types";

interface DomainMappingFormState {
  domain: string;
  team_id: string;
  team_role: string;
  org_role: string;
}

const emptyMappingForm: DomainMappingFormState = {
  domain: "",
  team_id: "",
  team_role: "member",
  org_role: "member",
};

/** Domain → team routing rules of one provider, inside its edit card. */
export function DomainMappingsSection({ providerId, providerName }: { providerId: string; providerName: string }) {
  const qc = useQueryClient();
  const teams = useOrgStore((s) => s.teams);
  const { orgRoles, teamRoles } = useRoles();

  const [addingMapping, setAddingMapping] = useState(false);
  const [editingMappingId, setEditingMappingId] = useState<string | null>(null);
  const [form, setForm] = useState<DomainMappingFormState>({ ...emptyMappingForm });
  const [saving, setSaving] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const preview = useDomainMappingPreview(providerName);
  // The form as it was when Add/Edit was opened, to tell whether it changed.
  const [startForm, setStartForm] = useState<DomainMappingFormState>({ ...emptyMappingForm });

  // Fetch domain mappings for this provider
  const { data: mappings, isLoading } = useQuery({
    queryKey: ["sso-domain-mappings", providerId],
    queryFn: () => api.get<SSODomainMapping[]>(`/admin/sso/providers/${providerId}/domain-mappings`),
    enabled: !!providerId,
  });

  const domainValid = /^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*\.[a-zA-Z]{2,}$/.test(form.domain);

  const setFormField = (key: keyof DomainMappingFormState, value: string) => {
    setForm(f => ({ ...f, [key]: value }));
  };

  const startAdd = () => {
    setAddingMapping(true);
    setEditingMappingId(null);
    const start = { ...emptyMappingForm, team_id: teams[0]?.id ?? "" };
    setForm(start);
    setStartForm(start);
  };

  const startEdit = (mapping: SSODomainMapping) => {
    setEditingMappingId(mapping.id);
    setAddingMapping(false);
    const start = {
      domain: mapping.domain,
      team_id: mapping.team_id,
      team_role: mapping.team_role,
      org_role: mapping.org_role,
    };
    setForm(start);
    setStartForm(start);
  };

  const cancelForm = () => {
    setAddingMapping(false);
    setEditingMappingId(null);
    setForm({ ...emptyMappingForm });
  };

  const handleSaveMapping = async () => {
    if (!form.domain || !form.team_id) return;
    setSaving(true);
    try {
      if (editingMappingId) {
        await api.put(`/admin/sso/providers/${providerId}/domain-mappings/${editingMappingId}`, {
          domain: form.domain,
          team_id: form.team_id,
          team_role: form.team_role,
          org_role: form.org_role,
        });
        toast.success("Domain mapping updated");
      } else {
        await api.post(`/admin/sso/providers/${providerId}/domain-mappings`, {
          domain: form.domain,
          team_id: form.team_id,
          team_role: form.team_role,
          org_role: form.org_role,
        });
        toast.success("Domain mapping created");
      }
      qc.invalidateQueries({ queryKey: ["sso-domain-mappings", providerId] });
      cancelForm();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save mapping");
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteMapping = async (mappingId: string) => {
    setDeletingId(mappingId);
    try {
      await api.del(`/admin/sso/providers/${providerId}/domain-mappings/${mappingId}`);
      qc.invalidateQueries({ queryKey: ["sso-domain-mappings", providerId] });
      toast.success("Domain mapping deleted");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to delete mapping");
    } finally {
      setDeletingId(null);
    }
  };

  const formOpen = addingMapping || !!editingMappingId;
  useUnsavedChanges(formOpen && (Object.keys(form) as (keyof DomainMappingFormState)[]).some((k) => form[k] !== startForm[k]));

  const mappingsList = mappings ?? [];

  return (
    <div className="border-t pt-3 space-y-3">
      <div className="flex items-center justify-between">
        <div>
          <Label className="text-xs font-semibold">Domain Mappings</Label>
          <p className="text-[11px] text-muted-foreground">Route users from specific email domains to teams automatically.</p>
        </div>
        {!addingMapping && !editingMappingId && (
          <Button variant="outline" size="sm" className="h-6 text-xs gap-1" onClick={startAdd}>
            <Plus className="h-3 w-3" /> Add Mapping
          </Button>
        )}
      </div>

      {/* Existing mappings list */}
      {isLoading ? (
        <Skeleton className="h-12 w-full" />
      ) : mappingsList.length > 0 ? (
        <div className="space-y-1.5">
          {mappingsList.map((m) => (
            <div key={m.id} className="flex items-center justify-between rounded-lg border p-2 text-xs">
              <div className="flex items-center gap-2 flex-wrap">
                <Badge variant="outline" className="font-mono text-[10px]">@{m.domain}</Badge>
                <span className="text-muted-foreground">→</span>
                <Badge variant="outline" className="text-[10px] text-primary border-primary/20">
                  {m.team_name || m.team_id.slice(0, 8)} · {m.team_role}
                </Badge>
                <Badge variant="outline" className="text-[10px]">org: {m.org_role}</Badge>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <Button variant="ghost" size="sm" className="h-6 w-6 p-0" onClick={() => startEdit(m)} title="Edit" aria-label="Edit mapping">
                  <Pencil className="h-3 w-3" />
                </Button>
                <ConfirmDialog
                  trigger={
                    <Button variant="ghost" size="sm" className="h-6 w-6 p-0 text-muted-foreground hover:text-destructive" disabled={deletingId === m.id} title="Delete" aria-label="Delete mapping">
                      <Trash2 className="h-3 w-3" />
                    </Button>
                  }
                  title="Delete domain mapping?"
                  description={`Remove the mapping for @${m.domain} → ${m.team_name || "team"}? Users from this domain will no longer be auto-provisioned to this team.`}
                  onConfirm={() => handleDeleteMapping(m.id)}
                />
              </div>
            </div>
          ))}
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">No domain mappings configured.</p>
      )}

      {/* Add/Edit mapping form */}
      {(addingMapping || editingMappingId) && (
        <div className="rounded-lg border p-3 space-y-2 bg-muted/30">
          <p className="text-xs font-medium">{editingMappingId ? "Edit Mapping" : "New Mapping"}</p>
          <div className="grid grid-cols-2 gap-2">
            <div className="space-y-1">
              <Label className="text-[10px]">Domain</Label>
              <Input
                value={form.domain}
                onChange={(e) => setFormField("domain", e.target.value)}
                placeholder="example.com"
                className="h-7 text-xs font-mono"
              />
              {form.domain && !domainValid && (
                <p className="text-[10px] text-destructive">Invalid domain format</p>
              )}
            </div>
            <div className="space-y-1">
              <Label className="text-[10px]">Team</Label>
              <Select value={form.team_id} onValueChange={(v) => setFormField("team_id", v)}>
                <SelectTrigger className="h-7 text-xs"><SelectValue placeholder="Select team" /></SelectTrigger>
                <SelectContent>
                  {teams.map((t) => (
                    <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1">
              <Label className="text-[10px]">Team Role</Label>
              <Select value={form.team_role} onValueChange={(v) => setFormField("team_role", v)}>
                <SelectTrigger className="h-7 text-xs"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {teamRoles.map((r) => (
                    <SelectItem key={r.value} value={r.value}>{r.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1">
              <Label className="text-[10px]">Org Role</Label>
              <Select value={form.org_role} onValueChange={(v) => setFormField("org_role", v)}>
                <SelectTrigger className="h-7 text-xs"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {orgRoles.map((r) => (
                    <SelectItem key={r.value} value={r.value}>{r.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <div className="flex gap-2">
            <Button size="sm" className="h-6 text-xs" onClick={handleSaveMapping} disabled={!form.domain || !domainValid || !form.team_id || saving}>
              {saving ? "Saving…" : editingMappingId ? "Update" : "Add"}
            </Button>
            <Button variant="outline" size="sm" className="h-6 text-xs" onClick={cancelForm}>Cancel</Button>
          </div>
        </div>
      )}

      {/* Test Email Preview (Task 14.2) */}
      <div className="border-t pt-3 space-y-2">
        <Label className="text-xs font-semibold">Test Email</Label>
        <p className="text-[11px] text-muted-foreground">Preview what would happen if a user with this email authenticated via this provider.</p>
        <DomainMappingPreviewInput preview={preview} compact />

        {preview.result && <DomainMappingPreviewResultView result={preview.result} />}
      </div>
    </div>
  );
}
