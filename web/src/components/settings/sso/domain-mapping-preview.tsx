"use client";

import { useState } from "react";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { toast } from "sonner";
import { CircleCheck, LoaderCircle, Search, CircleX } from "lucide-react";
import type { DomainMappingPreviewResult } from "./types";

/**
 * "Test Email" state for one provider: what would happen if a user with the
 * entered address signed in through it (matching domain rules, team
 * assignments, invite bypass). Used by the provider card's dialog and by the
 * domain-mappings editor.
 */
export function useDomainMappingPreview(providerName: string) {
  const [email, setEmail] = useState("");
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<DomainMappingPreviewResult | null>(null);

  const run = async () => {
    if (!email) return;
    setLoading(true);
    setResult(null);
    try {
      setResult(await api.post<DomainMappingPreviewResult>("/admin/sso/domain-mappings/preview", {
        email,
        provider: providerName,
      }));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Preview failed");
    } finally {
      setLoading(false);
    }
  };

  return { email, setEmail, loading, result, run };
}

type Preview = ReturnType<typeof useDomainMappingPreview>;

/** The address field and Preview button. `compact` is the editor's denser size. */
export function DomainMappingPreviewInput({ preview, compact = false }: { preview: Preview; compact?: boolean }) {
  return (
    <div className="flex gap-2">
      <Input
        value={preview.email}
        onChange={(e) => preview.setEmail(e.target.value)}
        placeholder="user@example.com"
        className={cn(compact ? "h-7" : "h-8", "text-xs font-mono flex-1")}
        onKeyDown={(e) => e.key === "Enter" && preview.run()}
      />
      <Button variant="outline" size="sm" className={cn(compact ? "h-7" : "h-8", "text-xs gap-1 shrink-0")} onClick={preview.run} disabled={!preview.email || preview.loading}>
        {preview.loading ? <LoaderCircle className="h-3 w-3 animate-spin" /> : <Search className="h-3 w-3" />}
        Preview
      </Button>
    </div>
  );
}

/** The outcome of a preview. */
export function DomainMappingPreviewResultView({ result }: { result: DomainMappingPreviewResult }) {
  return (
    <div className="rounded-lg border p-3 space-y-2 text-xs">
      <div className="flex items-center gap-2">
        <span className="text-muted-foreground">Domain:</span>
        <Badge variant="outline" className="font-mono text-[10px]">@{result.email_domain}</Badge>
      </div>
      <div className="flex items-center gap-2">
        <span className="text-muted-foreground">Would bypass invite:</span>
        {result.would_bypass_invite ? (
          <Badge className="text-[10px] bg-success/10 text-success border-success/20">
            <CircleCheck className="h-3 w-3 mr-0.5" /> Yes
          </Badge>
        ) : (
          <Badge variant="outline" className="text-[10px] text-warning border-warning/20">
            <CircleX className="h-3 w-3 mr-0.5" /> No
          </Badge>
        )}
      </div>
      {result.matching_rules.length > 0 ? (
        <div className="space-y-1">
          <span className="text-muted-foreground">Matching rules:</span>
          {result.matching_rules.map((rule, i) => (
            <div key={i} className="flex items-center gap-1.5 ml-2">
              <Badge variant="outline" className="font-mono text-[10px]">@{rule.domain}</Badge>
              <span className="text-muted-foreground">→</span>
              <Badge variant="outline" className="text-[10px] text-primary border-primary/20">
                {rule.team_name || rule.team_id.slice(0, 8)} · {rule.team_role}
              </Badge>
              <Badge variant="outline" className="text-[10px]">org: {rule.org_role}</Badge>
            </div>
          ))}
        </div>
      ) : (
        <p className="text-muted-foreground">No matching rules found for this domain.</p>
      )}
      {result.team_assignments && result.team_assignments.length > 0 && (
        <div className="space-y-1">
          <span className="text-muted-foreground">Predicted team assignments:</span>
          <div className="flex flex-wrap gap-1 ml-2">
            {result.team_assignments.map((ta, i) => (
              <Badge key={i} variant="outline" className="text-[10px] text-primary border-primary/20">
                {ta.team_name} · {ta.team_role}
              </Badge>
            ))}
          </div>
        </div>
      )}
      {result.org_role && (
        <div className="flex items-center gap-2">
          <span className="text-muted-foreground">Org role:</span>
          <Badge variant="outline" className="text-[10px] capitalize">{result.org_role}</Badge>
        </div>
      )}
    </div>
  );
}
