"use client";

import { useState } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { CircleCheck, HardDrive, LoaderCircle, Play, CircleX } from "lucide-react";
import { SectionHeading } from "./section-heading";
import type { SmtpTestResult } from "./types";

/** GET /admin/config/storage: the active storage provider, without secrets. */
interface ActiveStorage {
  provider_id: string;
  kind: string;
  name: string;
  endpoint: string;
  bucket: string;
  region: string;
  path: string;
  has_secret_key: boolean;
  managed_by_config: boolean;
}

const KIND_LABELS: Record<string, string> = {
  minio: "MinIO",
  local: "Local disk",
  s3: "Amazon S3",
  r2: "Cloudflare R2",
  azure: "Azure Blob Storage",
  gcs: "Google Cloud Storage",
};

// StorageConfigSection shows the storage provider new attachments are
// written to and checks that it is reachable. Providers are added, changed
// and activated by the platform owner only, through the storage provider
// API (/admin/storage/providers), with re-verification and a connection
// test; this section does not change them.
export function StorageConfigSection() {
  const { data, isLoading, error } = useQuery({
    queryKey: ["storage-config"],
    queryFn: () => api.get<ActiveStorage>("/admin/config/storage"),
  });
  const [testing, setTesting] = useState(false);
  const [result, setResult] = useState<SmtpTestResult | null>(null);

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

  const rows: [string, string][] = data
    ? [
        ["Provider", `${data.name} (${KIND_LABELS[data.kind] ?? data.kind})`],
        ...(data.kind === "local" ? [["Directory", data.path] as [string, string]] : [["Bucket", data.bucket] as [string, string]]),
        ...(data.endpoint ? [["Endpoint", data.endpoint] as [string, string]] : []),
        ...(data.region ? [["Region", data.region] as [string, string]] : []),
        ["Settings from", data.managed_by_config ? "Configuration file / environment" : "Saved by the platform owner"],
      ]
    : [];

  return (
    <Card>
      <SectionHeading icon={HardDrive} title="Object Storage" description="Where new email attachments are stored. Only the platform owner can change storage providers." />
      <CardContent className="space-y-4">
        {isLoading ? (
          <Skeleton className="h-32 w-full" />
        ) : error || !data ? (
          <p className="text-sm text-destructive">{error instanceof Error ? error.message : "No active storage provider"}</p>
        ) : (
          <>
            <dl className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]">
              {rows.map(([label, value]) => (
                <div key={label} className="contents">
                  <dt className="text-muted-foreground">{label}</dt>
                  <dd className="font-mono break-all">{value}</dd>
                </div>
              ))}
            </dl>
            {result && (
              <div className="flex items-center gap-2 text-sm rounded-lg border px-3 py-2">
                {result.success ? <CircleCheck className="h-4 w-4 shrink-0 text-success" /> : <CircleX className="h-4 w-4 shrink-0 text-destructive" />}
                <span className={result.success ? "text-success" : "text-destructive"}>{result.message}</span>
                {result.response_time && (
                  <span className="font-mono text-xs text-muted-foreground tabular-nums ml-auto">{result.response_time}</span>
                )}
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-4">
              <Link href="/settings?section=storage" scroll={false} className="text-sm text-primary underline-offset-4 hover:underline">
                Storage providers and owner
              </Link>
              <Button variant="outline" size="sm" onClick={test} disabled={testing} className="gap-1.5">
                {testing ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                {testing ? "Testing…" : "Test Connection"}
              </Button>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
