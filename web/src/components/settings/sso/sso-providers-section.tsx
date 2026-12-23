"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { ssoSummaryStats } from "@/lib/sso";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { EmptyState } from "@/components/empty-state";
import { toast } from "sonner";
import { Key, Plus, Shield } from "lucide-react";
import { ProviderCard } from "./provider-card";
import { SSOProviderForm } from "./sso-provider-form";
import { useSSOProviderEditor } from "./use-sso-provider-editor";
import { emptyProvider, type SSOProviderData, type SSOTestResultData } from "./types";

/** SSO: the platform's single sign-on providers, with an inline editor. */
export function SSOProvidersSection() {
  const qc = useQueryClient();
  const { data: providers, isLoading } = useQuery({
    queryKey: ["admin-sso-providers"],
    queryFn: () => api.get<SSOProviderData[]>("/admin/sso/providers"),
  });

  const editor = useSSOProviderEditor();
  const { setEditing } = editor;
  const [testResults, setTestResults] = useState<Record<string, SSOTestResultData>>({});
  const [testing, setTesting] = useState<string | null>(null);
  const [deleting, setDeleting] = useState<string | null>(null);

  const handleTest = async (provider: SSOProviderData) => {
    setTesting(provider.id);
    try {
      const result = await api.post<SSOTestResultData>("/admin/sso/test", provider);
      setTestResults((prev) => ({ ...prev, [provider.id]: result }));
    } catch (e: unknown) {
      setTestResults((prev) => ({ ...prev, [provider.id]: { success: false, endpoint: "", message: e instanceof Error ? e.message : "Test failed", response_time: "" } }));
    } finally {
      setTesting(null);
    }
  };

  const handleDelete = async (provider: SSOProviderData) => {
    setDeleting(provider.id);
    try {
      await api.del(`/admin/sso/providers/${provider.id}`);
      qc.invalidateQueries({ queryKey: ["admin-sso-providers"] });
      toast.success(`Provider "${provider.name}" deleted`);
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : "Failed");
    } finally {
      setDeleting(null);
    }
  };

  if (isLoading) return <div className="space-y-4">{Array.from({ length: 2 }).map((_, i) => <Card key={i}><CardContent className="pt-6"><Skeleton className="h-24 w-full" /></CardContent></Card>)}</div>;

  // Compute summary stats
  const providerList = providers ?? [];
  const { enabledCount, totalLinkedUsers } = ssoSummaryStats(providerList);

  return (
    <div className="space-y-4">
      {/* Styled header card */}
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-3">
              <div className="h-7 w-7 rounded-md bg-muted flex items-center justify-center" aria-hidden="true">
                <Shield className="h-4 w-4 text-muted-foreground" />
              </div>
              <div>
                <CardTitle className="text-base">SSO Providers</CardTitle>
                <CardDescription>Configure single sign-on providers for your platform.</CardDescription>
              </div>
            </div>
            <Button size="sm" className="gap-1.5" onClick={() => setEditing({ ...emptyProvider })}>
              <Plus className="h-4 w-4" /> Add Provider
            </Button>
          </div>
        </CardHeader>
      </Card>

      {/* Summary */}
      {providerList.length > 0 && (
        <p className="text-sm text-muted-foreground tabular-nums">
          <span className="font-semibold text-foreground">{enabledCount}</span> enabled provider{enabledCount !== 1 ? "s" : ""}
          {" · "}
          <span className="font-semibold text-foreground">{totalLinkedUsers}</span> linked user{totalLinkedUsers !== 1 ? "s" : ""}
        </p>
      )}

      {/* Provider list */}
      {providerList.map((p) => (
        <ProviderCard
          key={p.id}
          provider={p}
          testing={testing}
          deleting={deleting}
          testResults={testResults}
          onTest={handleTest}
          onEdit={setEditing}
          onDelete={handleDelete}
        />
      ))}

      {providerList.length === 0 && (
        <EmptyState
          icon={Key}
          title="No SSO providers configured"
          description="Add a provider to let your team sign in with single sign-on."
          action={{ label: "Add Provider", onClick: () => setEditing({ ...emptyProvider }) }}
        />
      )}


      {/* Edit/Create dialog - inline card */}
      <SSOProviderForm editor={editor} />

    </div>
  );
}
