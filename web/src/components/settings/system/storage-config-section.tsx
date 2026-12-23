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
import { CheckCircle2, HardDrive, Loader2, Play, Save, XCircle } from "lucide-react";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { SectionHeading } from "./section-heading";
import type { SmtpTestResult } from "./types";

interface StorageConfig {
  endpoint: string;
  access_key: string;
  bucket: string;
  use_ssl: boolean;
  has_secret_key: boolean;
}

// StorageConfigSection edits the S3/MinIO object-storage settings at runtime.
// Saving verifies the connection, persists (secret key encrypted), and broadcasts
// a reload so the API and SMTP ingest server both rebuild their clients live. The
// bucket is read-only here: changing it would strand existing attachments. The
// secret key is never returned; leave it blank to keep the stored value.
export function StorageConfigSection() {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({
    queryKey: ["storage-config"],
    queryFn: () => api.get<StorageConfig>("/admin/config/storage"),
  });

  const [form, setForm] = useState<{ endpoint: string; accessKey: string; secretKey: string; useSSL: boolean } | null>(null);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<SmtpTestResult | null>(null);

  // Re-seed the form whenever the saved config (re)loads.
  const [syncedData, setSyncedData] = useState<typeof data | null>(null);
  if (data !== syncedData) {
    setSyncedData(data);
    if (data) setForm({ endpoint: data.endpoint, accessKey: data.access_key, secretKey: "", useSSL: data.use_ssl });
  }

  const dirty = !!form && !!data && (
    form.endpoint !== data.endpoint || form.accessKey !== data.access_key || form.secretKey !== "" || form.useSSL !== data.use_ssl
  );
  useUnsavedChanges(dirty);

  const save = async () => {
    if (!form) return;
    setSaving(true);
    try {
      await api.put("/admin/config/storage", {
        endpoint: form.endpoint.trim(),
        access_key: form.accessKey.trim(),
        secret_key: form.secretKey,
        use_ssl: form.useSSL,
      });
      toast.success("Storage settings saved");
      setForm({ ...form, secretKey: "" });
      qc.invalidateQueries({ queryKey: ["storage-config"] });
      qc.invalidateQueries({ queryKey: ["admin-health"] });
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
      setResult(await api.post<SmtpTestResult>("/admin/infra/test-storage", {}));
    } catch (e) {
      setResult({ success: false, message: e instanceof Error ? e.message : "Test failed" });
    } finally {
      setTesting(false);
    }
  };

  return (
    <Card>
      <SectionHeading icon={HardDrive} title="Object Storage" description="S3-compatible storage for email attachments. Supports AWS S3, MinIO, and any S3-compatible provider." />
      <CardContent className="space-y-4">
        {isLoading || !form ? (
          <Skeleton className="h-48 w-full" />
        ) : (
          <>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-1.5 sm:col-span-2">
                <Label htmlFor="storage-endpoint">Endpoint</Label>
                <Input id="storage-endpoint" value={form.endpoint} onChange={(e) => setForm({ ...form, endpoint: e.target.value })} placeholder="s3.amazonaws.com or minio.internal:9000" />
                <p className="text-xs text-muted-foreground">For AWS use your region endpoint (e.g. s3.us-east-1.amazonaws.com). For self-hosted MinIO use host:port.</p>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="storage-bucket">Bucket</Label>
                <Input id="storage-bucket" value={data?.bucket ?? ""} disabled className="bg-muted font-mono" />
                <p className="text-xs text-muted-foreground">Set during initial setup. Cannot be changed without migrating data.</p>
              </div>
              <div className="flex items-center gap-3 self-end pb-0.5">
                <Switch id="storage-ssl" checked={form.useSSL} onCheckedChange={(v) => setForm({ ...form, useSSL: v })} />
                <Label htmlFor="storage-ssl" className="text-sm font-normal">Use TLS (HTTPS)</Label>
              </div>
            </div>
            <div className="grid gap-4 sm:grid-cols-2 pt-2 border-t">
              <div className="space-y-1.5">
                <Label htmlFor="storage-ak">Access Key ID</Label>
                <Input id="storage-ak" value={form.accessKey} onChange={(e) => setForm({ ...form, accessKey: e.target.value })} placeholder="AKIA..." className="font-mono text-sm" />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="storage-sk">Secret Access Key</Label>
                <Input id="storage-sk" type="password" value={form.secretKey} onChange={(e) => setForm({ ...form, secretKey: e.target.value })} placeholder={data?.has_secret_key ? "•••••••• (leave blank to keep current)" : "Enter secret key"} />
                {data?.has_secret_key && <p className="text-xs text-muted-foreground">Leave blank to keep the stored key unchanged.</p>}
              </div>
            </div>
            {result && (
              <div className="flex items-center gap-2 text-sm rounded-lg border px-3 py-2">
                {result.success ? <CheckCircle2 className="h-4 w-4 shrink-0 text-success" /> : <XCircle className="h-4 w-4 shrink-0 text-destructive" />}
                <span className={result.success ? "text-success" : "text-destructive"}>{result.message}</span>
                {result.success && result.response_time && (
                  <span className="font-mono text-xs text-muted-foreground tabular-nums ml-auto">{result.response_time}</span>
                )}
              </div>
            )}
            <div className="flex items-center justify-end gap-2 border-t pt-4">
              <Button variant="outline" size="sm" onClick={test} disabled={testing || saving || !form.endpoint} className="gap-1.5">
                {testing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                {testing ? "Testing…" : "Test Connection"}
              </Button>
              <Button size="sm" onClick={save} disabled={saving || !form.endpoint || !form.accessKey} className="gap-1.5">
                {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                Save
              </Button>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
