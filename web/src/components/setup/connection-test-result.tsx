import { CheckCircle2, Info, XCircle } from "lucide-react";
import type { ConnectionTestResult } from "@/lib/connection-test";

/** Shows a setup-wizard connection test outcome: passed, failed or not tested. */
export function ConnectionTestResultView({ result }: { result: ConnectionTestResult }) {
  const tone = result.success
    ? "bg-success/5 border-success/20 text-success"
    : result.notTested
      ? "bg-muted border-border text-muted-foreground"
      : "bg-destructive/5 border-destructive/20 text-destructive";
  const Icon = result.success ? CheckCircle2 : result.notTested ? Info : XCircle;
  const title = result.success ? "Connection successful" : result.notTested ? "Not tested here" : "Connection failed";
  return (
    <div role="status" className={`rounded-lg border p-3 text-sm flex items-start gap-2 ${tone}`}>
      <Icon className="h-4 w-4 mt-0.5 shrink-0" aria-hidden="true" />
      <div>
        <p className="font-medium">{title}</p>
        <p className="text-xs mt-0.5 opacity-80">
          {result.message}
          {result.response_time && ` (${result.response_time})`}
        </p>
      </div>
    </div>
  );
}
