"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "sonner";
import { Activity, TriangleExclamationPoint, CircleCheck, Clock, Key, LoaderCircle, Lock, Mail, Monitor, Play, Save, Settings, Users } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { SectionHeading } from "./section-heading";

export function PlatformSettingsCard() {
  const { data, isLoading } = useQuery({
    queryKey: ["admin-platform"],
    queryFn: () => api.get<{
      allow_registration: boolean; email_verification: boolean;
      password_min_length: number; password_require_upper: boolean; password_require_lower: boolean;
      password_require_number: boolean; password_require_special: boolean;
      lockout_max_attempts: number; lockout_duration_mins: number;
      timezone: string; date_format: string; time_format: string;
      default_inbox_ttl: string; max_inbox_ttl: string;
      max_attachment_size_mb: number; max_domains: number; max_teams: number; max_inboxes_per_domain: number;
      max_sessions_per_user: number;
      demo_enabled: boolean;
      demo_configured: boolean;
    }>("/admin/platform"),
    staleTime: 300_000,
  });
  const qc = useQueryClient();
  const [form, setForm] = useState({
    allow_registration: true, email_verification: true,
    password_min_length: 8, password_require_upper: true, password_require_lower: true,
    password_require_number: true, password_require_special: true,
    lockout_max_attempts: 5, lockout_duration_mins: 15,
    timezone: "UTC", date_format: "YYYY-MM-DD", time_format: "24h",
    default_inbox_ttl: "", max_inbox_ttl: "",
    max_attachment_size_mb: 0, max_domains: 0, max_teams: 0, max_inboxes_per_domain: 0,
    max_sessions_per_user: 5,
    demo_enabled: false,
  });
  const [saving, setSaving] = useState(false);

  // Sync the form when data loads or refreshes (render-time adjustment keyed
  // on the query result, instead of an effect that renders stale values once).
  const [syncedData, setSyncedData] = useState<typeof data | null>(null);
  if (data !== syncedData) {
    setSyncedData(data);
    if (data) setForm(data);
  }

  const set = <K extends keyof typeof form>(k: K, v: typeof form[K]) => setForm((f) => ({ ...f, [k]: v }));
  const dirty = !!data && (Object.keys(form) as (keyof typeof form)[]).some((k) => form[k] !== data[k]);
  useUnsavedChanges(dirty);

  const save = async () => {
    setSaving(true);
    try {
      await api.put("/admin/platform", form);
      qc.invalidateQueries({ queryKey: ["admin-platform"] });
      toast.success("Platform settings saved");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed");
    } finally {
      setSaving(false);
    }
  };

  if (isLoading) return <Card><CardContent className="pt-6"><Skeleton className="h-40 w-full" /></CardContent></Card>;

  return (
    <Card>
      <SectionHeading icon={Settings} title="Platform Settings" description="Control access, security, and authentication policies." />
      <CardContent className="space-y-6">
        {/* Access */}
        <div className="space-y-3">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Users className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Access</p>
          </div>
          <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
            <div className="flex items-center gap-3">
              <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                <Users className="h-4 w-4 text-muted-foreground" />
              </div>
              <div>
                <Label>Allow public registration</Label>
                <p className="text-xs text-muted-foreground">When disabled, only invited users can join.</p>
              </div>
            </div>
            <Switch aria-label="Allow public registration" checked={form.allow_registration} onCheckedChange={(v) => set("allow_registration", v)} />
          </div>
          <div className="flex items-center justify-between rounded-lg border p-3 transition-colors duration-150 hover:bg-muted/50">
            <div className="flex items-center gap-3">
              <div className="h-8 w-8 rounded-md bg-muted flex items-center justify-center shrink-0">
                <Mail className="h-4 w-4 text-muted-foreground" />
              </div>
              <div>
                <Label>Require email verification</Label>
                <p className="text-xs text-muted-foreground">New users must verify their email before accessing the platform.</p>
              </div>
            </div>
            <Switch aria-label="Require email verification" checked={form.email_verification} onCheckedChange={(v) => set("email_verification", v)} />
          </div>
        </div>

        {/* Password policy */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Key className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Password Policy</p>
          </div>
          <div className="bg-muted/40 rounded-lg p-4 space-y-4">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label className="text-xs">Min length</Label>
                <Input type="number" min={6} max={128} value={form.password_min_length} onChange={(e) => set("password_min_length", Number(e.target.value) || 8)} className="h-8" />
              </div>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="flex items-center justify-between rounded-md border px-3 py-2 transition-colors duration-150 hover:bg-muted/50"><Label className="text-xs">Uppercase</Label><Switch aria-label="Require uppercase" checked={form.password_require_upper} onCheckedChange={(v) => set("password_require_upper", v)} /></div>
              <div className="flex items-center justify-between rounded-md border px-3 py-2 transition-colors duration-150 hover:bg-muted/50"><Label className="text-xs">Lowercase</Label><Switch aria-label="Require lowercase" checked={form.password_require_lower} onCheckedChange={(v) => set("password_require_lower", v)} /></div>
              <div className="flex items-center justify-between rounded-md border px-3 py-2 transition-colors duration-150 hover:bg-muted/50"><Label className="text-xs">Number</Label><Switch aria-label="Require number" checked={form.password_require_number} onCheckedChange={(v) => set("password_require_number", v)} /></div>
              <div className="flex items-center justify-between rounded-md border px-3 py-2 transition-colors duration-150 hover:bg-muted/50"><Label className="text-xs">Special char</Label><Switch aria-label="Require special character" checked={form.password_require_special} onCheckedChange={(v) => set("password_require_special", v)} /></div>
            </div>
          </div>
        </div>

        {/* Lockout */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Lock className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Account Lockout</p>
          </div>
          <div className="bg-muted/40 rounded-lg p-4">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label className="text-xs">Max failed attempts</Label>
                <Input type="number" min={1} max={50} value={form.lockout_max_attempts} onChange={(e) => set("lockout_max_attempts", Number(e.target.value) || 5)} className="h-8" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Lockout duration (min)</Label>
                <Input type="number" min={1} max={1440} value={form.lockout_duration_mins} onChange={(e) => set("lockout_duration_mins", Number(e.target.value) || 15)} className="h-8" />
              </div>
            </div>
          </div>
        </div>

        {/* Date & Time */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Clock className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Date & Time Defaults</p>
          </div>
          <div className="bg-muted/40 rounded-lg p-4 space-y-3">
            <div className="space-y-1">
              <Label className="text-xs">Timezone</Label>
              <Select value={form.timezone} onValueChange={(v) => set("timezone", v)}>
                <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
                <SelectContent>
                  {["UTC","America/New_York","America/Chicago","America/Denver","America/Los_Angeles","Europe/London","Europe/Berlin","Europe/Paris","Asia/Amman","Asia/Dubai","Asia/Tokyo","Asia/Shanghai","Australia/Sydney"].map((t) => (
                    <SelectItem key={t} value={t}>{t.replace(/_/g, " ")}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label className="text-xs">Date Format</Label>
                <Select value={form.date_format} onValueChange={(v) => set("date_format", v)}>
                  <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="YYYY-MM-DD">YYYY-MM-DD</SelectItem>
                    <SelectItem value="DD/MM/YYYY">DD/MM/YYYY</SelectItem>
                    <SelectItem value="MM/DD/YYYY">MM/DD/YYYY</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Time Format</Label>
                <Select value={form.time_format} onValueChange={(v) => set("time_format", v)}>
                  <SelectTrigger className="h-8"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="24h">24-hour</SelectItem>
                    <SelectItem value="12h">12-hour</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
          </div>
        </div>

        {/* Quotas & Limits */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Activity className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Quotas & Limits</p>
          </div>
          <div className="bg-muted/40 rounded-lg p-4">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label className="text-xs">Default inbox TTL</Label>
                <Input value={form.default_inbox_ttl} onChange={(e) => set("default_inbox_ttl", e.target.value)} placeholder="1h" className="h-8 font-mono text-xs" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Max inbox TTL</Label>
                <Input value={form.max_inbox_ttl} onChange={(e) => set("max_inbox_ttl", e.target.value)} placeholder="24h" className="h-8 font-mono text-xs" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Max attachment (MB)</Label>
                <Input type="number" min={0} value={form.max_attachment_size_mb} onChange={(e) => set("max_attachment_size_mb", Number(e.target.value) || 0)} className="h-8" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Max domains</Label>
                <Input type="number" min={0} value={form.max_domains} onChange={(e) => set("max_domains", Number(e.target.value) || 0)} className="h-8" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Max teams</Label>
                <Input type="number" min={0} value={form.max_teams} onChange={(e) => set("max_teams", Number(e.target.value) || 0)} className="h-8" />
              </div>
              <div className="space-y-1">
                <Label className="text-xs">Max inboxes/domain</Label>
                <Input type="number" min={0} value={form.max_inboxes_per_domain} onChange={(e) => set("max_inboxes_per_domain", Number(e.target.value) || 0)} className="h-8" />
              </div>
            </div>
          </div>
        </div>

        {/* Session Limits */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Monitor className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Session Limits</p>
          </div>
          <div className="bg-muted/40 rounded-lg p-4">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label className="text-xs">Max sessions per user</Label>
                <Input type="number" min={1} max={100} value={form.max_sessions_per_user} onChange={(e) => set("max_sessions_per_user", Math.max(1, Math.min(100, Number(e.target.value) || 1)))} className="h-8" />
              </div>
            </div>
          </div>
        </div>

        {/* Demo Mode */}
        <div className="space-y-3 border-t pt-5">
          <div className="flex items-center gap-2">
            <div className="h-6 w-6 rounded-md bg-muted flex items-center justify-center">
              <Play className="h-3.5 w-3.5 text-muted-foreground" />
            </div>
            <p className="text-sm font-semibold">Demo Mode</p>
          </div>
          <div className="rounded-lg border p-4 space-y-3">
            <div className="flex items-center justify-between">
              <div>
                <Label htmlFor="demo-toggle" className="text-sm font-medium">Enable public demo</Label>
                <p className="text-xs text-muted-foreground mt-0.5">Shows a live inbox on the landing page and <code className="font-mono text-[11px] bg-muted px-1 rounded">/try</code> route. Visitors can see incoming emails without signing in.</p>
              </div>
              <Switch id="demo-toggle" checked={form.demo_enabled} onCheckedChange={(v) => set("demo_enabled", v)} />
            </div>
            {form.demo_enabled && data && !data.demo_configured && (
              <div className="flex items-start gap-2.5 rounded-lg border border-warning/30 bg-warning/5 px-3 py-2.5">
                <TriangleExclamationPoint className="h-4 w-4 text-warning shrink-0 mt-0.5" />
                <div className="text-xs space-y-1">
                  <p className="font-medium text-foreground">Configuration required</p>
                  <p className="text-muted-foreground">Set <code className="font-mono bg-muted px-1 rounded">DEMO_ASSIGNMENT_ID</code> and <code className="font-mono bg-muted px-1 rounded">DEMO_USER_ID</code> in your environment or config file. The demo will remain inactive until both values are provided.</p>
                </div>
              </div>
            )}
            {form.demo_enabled && data?.demo_configured && (
              <div className="flex items-center gap-2 rounded-lg border border-success/20 bg-success/5 px-3 py-2 text-xs">
                <CircleCheck className="h-3.5 w-3.5 text-success shrink-0" />
                <span className="text-muted-foreground">Demo is configured and active. Visitors can access it at <code className="font-mono bg-muted px-1 rounded">/try</code>.</span>
              </div>
            )}
          </div>
        </div>

        <div className="border-t pt-5 flex items-center justify-between">
          <p className="text-xs text-muted-foreground">Changes take effect immediately after save.</p>
          <Button onClick={save} disabled={saving} size="sm" className="gap-2">
            {saving ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-4 w-4" />}
            {saving ? "Saving…" : "Save Platform Settings"}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
