"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "sonner";
import { CircleCheck, LoaderCircle, Mail, Play, Save, CircleX } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { SectionHeading } from "./section-heading";
import type { SmtpTestResult } from "./types";

interface MailerConfig {
  host: string;
  port: number;
  username: string;
  from: string;
  tls: boolean;
  has_password: boolean;
}

// MailerConfigSection edits the outbound SMTP settings at runtime. Saving
// persists to the database (password encrypted) and hot-reloads the live mailer,
// so changes take effect without a restart. "Test connection" dials the
// currently saved config; save before testing edits. The password is never
// returned by the API: leave it blank to keep the stored secret.
export function MailerConfigSection() {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({
    queryKey: ["mailer-config"],
    queryFn: () => api.get<MailerConfig>("/admin/config/mailer"),
  });

  const [form, setForm] = useState<{ host: string; port: string; username: string; password: string; from: string; tls: boolean } | null>(null);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<SmtpTestResult | null>(null);

  // Re-seed the form whenever the saved config (re)loads.
  const [syncedData, setSyncedData] = useState<typeof data | null>(null);
  if (data !== syncedData) {
    setSyncedData(data);
    if (data) setForm({ host: data.host, port: data.port ? String(data.port) : "", username: data.username, password: "", from: data.from, tls: data.tls });
  }

  const dirty = !!form && !!data && (
    form.host !== data.host || form.port !== (data.port ? String(data.port) : "") || form.username !== data.username ||
    form.password !== "" || form.from !== data.from || form.tls !== data.tls
  );
  useUnsavedChanges(dirty);

  const save = async () => {
    if (!form) return;
    setSaving(true);
    try {
      await api.put("/admin/config/mailer", {
        host: form.host.trim(),
        port: Number(form.port),
        username: form.username.trim(),
        password: form.password,
        from: form.from.trim(),
        tls: form.tls,
      });
      toast.success("SMTP settings saved");
      setForm({ ...form, password: "" });
      qc.invalidateQueries({ queryKey: ["mailer-config"] });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to save");
    } finally {
      setSaving(false);
    }
  };

  const test = async () => {
    setTesting(true);
    setResult(null);
    try {
      setResult(await api.post<SmtpTestResult>("/admin/infra/test-smtp", {}));
    } catch (e) {
      setResult({ success: false, message: e instanceof Error ? e.message : "Test failed" });
    } finally {
      setTesting(false);
    }
  };

  return (
    <Card>
      <SectionHeading icon={Mail} title="Email (SMTP)" description="Outbound mail for verification, password resets, and invites" />
      <CardContent className="space-y-4">
        {isLoading || !form ? (
          <Skeleton className="h-48 w-full" />
        ) : (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>Host</Label>
                <Input value={form.host} onChange={(e) => setForm({ ...form, host: e.target.value })} placeholder="smtp.example.com" />
              </div>
              <div className="space-y-1.5">
                <Label>Port</Label>
                <Input value={form.port} inputMode="numeric" onChange={(e) => setForm({ ...form, port: e.target.value.replace(/[^0-9]/g, "") })} placeholder="587" />
              </div>
              <div className="space-y-1.5">
                <Label>Username</Label>
                <Input value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} placeholder="optional" />
              </div>
              <div className="space-y-1.5">
                <Label>Password</Label>
                <Input type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} placeholder={data?.has_password ? "•••••••• (unchanged)" : "optional"} />
              </div>
              <div className="space-y-1.5 sm:col-span-2">
                <Label>From address</Label>
                <Input value={form.from} onChange={(e) => setForm({ ...form, from: e.target.value })} placeholder="no-reply@example.com" />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Switch aria-label="Use TLS" checked={form.tls} onCheckedChange={(v) => setForm({ ...form, tls: v })} />
              <Label className="text-sm font-normal">Use TLS</Label>
            </div>
            {result && (
              <div className="flex items-center gap-2 text-sm">
                {result.success ? <CircleCheck className="h-4 w-4 shrink-0 text-success" /> : <CircleX className="h-4 w-4 shrink-0 text-destructive" />}
                <span className={result.success ? "" : "text-destructive"}>{result.message}</span>
                {result.success && result.response_time && (
                  <span className="font-mono text-xs text-muted-foreground tabular-nums">{result.response_time}</span>
                )}
              </div>
            )}
            <div className="flex items-center justify-end gap-2 border-t pt-4">
              <Button variant="outline" size="sm" onClick={test} disabled={testing || saving} className="gap-1.5">
                {testing ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                {testing ? "Testing" : "Test connection"}
              </Button>
              <Button size="sm" onClick={save} disabled={saving} className="gap-1.5">
                {saving ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                Save
              </Button>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
