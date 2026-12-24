import { CheckCircle2, Circle, XCircle } from "lucide-react";
import { STEP_LABELS, type ProbeResult } from "@/lib/storage-providers";

const ORDER = ["bucket", "put", "get", "list", "delete"];

/**
 * The outcome of a storage connection test, step by step: check the bucket,
 * write a test object, read it back, find it in a listing, delete it. Steps
 * after a failed one did not run and are shown as skipped. Announced to
 * screen readers when it appears.
 */
export function ProbeResultView({ result, title }: { result: ProbeResult; title?: string }) {
  const ran = new Map(result.steps.map((s) => [s.name, s]));
  // A build failure reports a single "connect" step; otherwise list every step in order.
  const names = ran.has("connect") ? ["connect", ...ORDER] : ORDER;
  const tone = result.ok ? "border-success/25 bg-success/5" : "border-destructive/25 bg-destructive/5";
  return (
    <div role={result.ok ? "status" : "alert"} className={`rounded-lg border p-3 text-sm ${tone}`} data-testid="probe-result">
      <p className={`flex items-start gap-2 font-medium ${result.ok ? "text-success" : "text-destructive"}`}>
        {result.ok ? <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" /> : <XCircle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />}
        <span>{title ?? (result.ok ? "Connection test passed" : "Connection test failed")}</span>
      </p>
      <ol className="mt-2 space-y-1" aria-label="Test steps">
        {names.map((name) => {
          const s = ran.get(name);
          if (name === "connect" && !s) return null;
          return (
            <li key={name} className="flex items-start gap-2 text-xs">
              {s ? (
                s.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0 text-success" aria-hidden="true" /> : <XCircle className="mt-px h-3.5 w-3.5 shrink-0 text-destructive" aria-hidden="true" />
              ) : (
                <Circle className="mt-px h-3.5 w-3.5 shrink-0 text-muted-foreground/60" aria-hidden="true" />
              )}
              <span className="min-w-0 flex-1">
                <span className={s ? "text-foreground" : "text-muted-foreground"}>{STEP_LABELS[name] ?? name}</span>
                <span className="sr-only">{s ? (s.ok ? ": passed" : ": failed") : ": not run"}</span>
                {s?.error && <span className="mt-0.5 block break-words font-mono text-[11px] text-destructive">{s.error}</span>}
              </span>
              {s && <span className="shrink-0 font-mono tabular-nums text-muted-foreground">{s.duration_ms} ms</span>}
            </li>
          );
        })}
      </ol>
    </div>
  );
}
