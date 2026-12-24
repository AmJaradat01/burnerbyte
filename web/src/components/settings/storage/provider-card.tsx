"use client";

import { useState } from "react";
import { CircleCheck, CircleDashed, KeyRound, LoaderCircle, Pencil, Play, Power, Trash, CircleX } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { KindIcon } from "@/components/storage/kind-icon";
import { ProbeResultView } from "@/components/storage/probe-result";
import { useTestSaved } from "@/hooks/use-storage-providers";
import { timeAgo } from "@/lib/time";
import {
  authModeLabel,
  formatBytes,
  kindLabel,
  providerLocation,
  storageErrorMessage,
  type ProbeResult,
  type StorageProvider,
  type StorageUsage,
} from "@/lib/storage-providers";

const SECRET_LABELS: Record<string, string> = {
  secret_access_key: "secret access key",
  session_token: "session token",
  account_key: "account key",
  sas_token: "SAS token",
  connection_string: "connection string",
  service_account_json: "service-account key",
};

/** Which credentials are stored, without their values. */
export function secretSummary(p: Pick<StorageProvider, "kind" | "secret_set" | "managed_by_config">): string {
  if (p.kind === "local") return "No credentials";
  if (p.secret_set.length === 0) return p.managed_by_config ? "Credentials from the configuration file" : "No stored secret (ambient credentials)";
  return `Secret set: ${p.secret_set.map((s) => SECRET_LABELS[s] ?? s).join(", ")}`;
}

/**
 * One provider in the list: what it is, where it stores files, how much it
 * holds and how its last connection test went. The owner gets the actions;
 * everyone else reads.
 */
export function ProviderCard({ provider: p, usage, canManage, onEdit, onActivate, onRemove }: {
  provider: StorageProvider;
  /** From /admin/storage/usage; the list's own count until it loads. */
  usage: StorageUsage;
  canManage: boolean;
  onEdit: () => void;
  onActivate: () => void;
  onRemove: () => void;
}) {
  const test = useTestSaved();
  const [result, setResult] = useState<ProbeResult | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const headingId = `provider-${p.id}-name`;

  const runTest = async () => {
    setResult(null);
    setTestError(null);
    try {
      setResult(await test.mutateAsync(p.id));
    } catch (err) {
      setTestError(storageErrorMessage(err, "The test could not be run."));
    }
  };

  const location = providerLocation(p);
  return (
    <li aria-labelledby={headingId} className={`rounded-lg border p-4 ${p.active ? "border-primary/40 bg-primary/[0.03]" : ""}`} data-testid="storage-provider">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
        <KindIcon kind={p.kind} />
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <h3 id={headingId} className="text-sm font-semibold break-all">{p.name}</h3>
            {p.active && <Badge variant="success" className="text-[10px]"><Power className="h-3 w-3" aria-hidden="true" /> Active</Badge>}
            {p.managed_by_config && <Badge variant="outline" className="text-[10px]">From configuration file</Badge>}
          </div>
          <p className="text-xs text-muted-foreground">
            {kindLabel(p.kind)}
            {p.kind !== "local" && <> · {authModeLabel(p.kind, p.config.auth_mode)}</>}
          </p>
          {location && <p className="font-mono text-xs break-all">{location}</p>}
          <dl className="grid grid-cols-2 gap-x-4 gap-y-1 pt-1 text-xs sm:grid-cols-4">
            <div>
              <dt className="text-muted-foreground">Files</dt>
              <dd className="font-medium tabular-nums">{usage.objects.toLocaleString()}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Size</dt>
              <dd className="font-medium tabular-nums">{formatBytes(usage.bytes)}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Waiting to delete</dt>
              <dd className="font-medium tabular-nums">{usage.pending_deletion.toLocaleString()}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Last test</dt>
              <dd className="flex items-center gap-1 font-medium">
                {p.last_test ? (
                  <>
                    {p.last_test.ok ? <CircleCheck className="h-3 w-3 text-success" aria-hidden="true" /> : <CircleX className="h-3 w-3 text-destructive" aria-hidden="true" />}
                    <span title={`${new Date(p.last_test.at).toLocaleString()}: ${p.last_test.message}`}>
                      {p.last_test.ok ? "Passed" : "Failed"} {timeAgo(p.last_test.at)}
                    </span>
                  </>
                ) : (
                  <><CircleDashed className="h-3 w-3 text-muted-foreground" aria-hidden="true" /> Never</>
                )}
              </dd>
            </div>
          </dl>
          {p.last_test && !p.last_test.ok && <p className="text-xs text-destructive break-words">{p.last_test.message}</p>}
          <p className="flex items-center gap-1 text-xs text-muted-foreground">
            <KeyRound className="h-3 w-3" aria-hidden="true" /> {secretSummary(p)}
          </p>
        </div>
        {canManage && (
          <div className="flex flex-wrap gap-1.5 sm:max-w-[13rem] sm:justify-end">
            <Button variant="outline" size="sm" className="gap-1.5" onClick={runTest} disabled={test.isPending} aria-describedby={headingId}>
              {test.isPending ? <LoaderCircle className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <Play className="h-3.5 w-3.5" aria-hidden="true" />}
              Test
            </Button>
            <Button variant="outline" size="sm" className="gap-1.5" onClick={onEdit} aria-describedby={headingId}>
              <Pencil className="h-3.5 w-3.5" aria-hidden="true" /> Edit
            </Button>
            {!p.active && (
              <Button variant="outline" size="sm" className="gap-1.5" onClick={onActivate} aria-describedby={headingId}>
                <Power className="h-3.5 w-3.5" aria-hidden="true" /> Activate
              </Button>
            )}
            {!p.active && (
              <Button variant="outline" size="sm" className="gap-1.5 text-destructive hover:text-destructive" onClick={onRemove} aria-describedby={headingId}>
                <Trash className="h-3.5 w-3.5" aria-hidden="true" /> Remove
              </Button>
            )}
          </div>
        )}
      </div>
      {(result || testError || test.isPending) && (
        <div className="mt-3" aria-live="polite">
          {test.isPending && <p className="text-xs text-muted-foreground" role="status">Testing {p.name}…</p>}
          {testError && <p role="alert" className="text-sm text-destructive">{testError}</p>}
          {result && <ProbeResultView result={result} title={result.ok ? `${p.name} passed the connection test` : `${p.name} failed the connection test`} />}
        </div>
      )}
    </li>
  );
}
