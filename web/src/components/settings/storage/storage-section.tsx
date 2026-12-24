"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import { ExternalLink, HardDrive, Lock, Plus } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { EmptyState } from "@/components/empty-state";
import { SectionHeading } from "@/components/settings/system/section-heading";
import { usePlatformOwner, useStorageProviders, useStorageUsage } from "@/hooks/use-storage-providers";
import { consumeReauthResult } from "@/lib/reauth";
import { STORAGE_OVERVIEW_DOCS_URL, storageErrorMessage, type StorageProvider } from "@/lib/storage-providers";
import { OwnerCard } from "./owner-card";
import { ProviderCard } from "./provider-card";
import { ProviderFormDialog, type ProviderFormMode } from "./provider-form-dialog";
import { ActivateProviderDialog, RemoveProviderDialog, StoredFilesLink } from "./provider-actions";
import { takePendingStorageAction } from "./pending-action";

type Dialog =
  | { type: "form"; mode: ProviderFormMode }
  | { type: "activate"; id: string }
  | { type: "remove"; id: string }
  | { type: "transfer" }
  | null;

/**
 * Settings → Storage: the platform owner, and the storage providers with
 * what each holds. Only the owner can add, edit, test, activate or remove a
 * provider, or transfer the role; other system admins see the same page
 * read-only, with who to ask.
 */
export function StorageSection() {
  const owner = usePlatformOwner();
  const providers = useStorageProviders();
  const usage = useStorageUsage();
  const [dialog, setDialog] = useState<Dialog>(null);

  // Back from the identity provider (an SSO account confirming a change):
  // reopen what they were doing. Nothing typed into a form was kept.
  useEffect(() => {
    const result = consumeReauthResult();
    const pending = takePendingStorageAction();
    if (!result) return;
    if (!result.ok) {
      toast.error(result.error);
      return;
    }
    if (pending?.action === "activate" || pending?.action === "remove") setDialog({ type: pending.action, id: pending.providerId }); // eslint-disable-line react-hooks/set-state-in-effect -- one-time read of the return URL
    else if (pending?.action === "transfer") setDialog({ type: "transfer" });
    toast.success("Identity confirmed", {
      description: pending?.action === "save" ? "Enter the settings again and save them now." : "Confirm the change now.",
    });
  }, []);

  const isOwner = owner.data?.you_are_owner === true;
  const list = providers.data ?? [];
  const active = list.find((p) => p.active);
  const byId = (id: string) => list.find((p) => p.id === id);
  const usageOf = (p: StorageProvider) => usage.data?.find((u) => u.id === p.id) ?? p.usage;

  const target = dialog && (dialog.type === "activate" || dialog.type === "remove") ? byId(dialog.id) : undefined;
  const close = () => setDialog(null);

  return (
    <div className="space-y-4">
      <OwnerCard
        state={owner.data}
        loading={owner.isLoading}
        transferOpen={dialog?.type === "transfer"}
        onTransferOpenChange={(v) => setDialog(v ? { type: "transfer" } : null)}
      />

      <Card>
        <div className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between sm:pr-6">
          <div className="min-w-0 flex-1">
          <SectionHeading
            icon={HardDrive}
            title="Storage providers"
            description="Where email attachments are stored. New files go to the active provider; existing files stay on the provider that holds them."
          />
          </div>
          {isOwner && (
            <div className="shrink-0 px-6 sm:px-0 sm:pt-6">
              <Button size="sm" className="gap-1.5" onClick={() => setDialog({ type: "form", mode: { type: "add" } })}>
                <Plus className="h-4 w-4" aria-hidden="true" /> Add provider
              </Button>
            </div>
          )}
        </div>
        <CardContent className="space-y-3">
          {owner.data && !isOwner && (
            <div className="flex gap-2 rounded-lg border bg-muted/40 p-3 text-sm" role="note">
              <Lock className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
              <p>
                <span className="font-medium">Read-only.</span> Only the platform owner,{" "}
                <span className="font-medium">{owner.data.owner.display_name || owner.data.owner.email}</span> (
                <span className="font-mono">{owner.data.owner.email}</span>), can add, change, activate or remove storage
                providers. Ask them to make a change, or to transfer the owner role to you.
              </p>
            </div>
          )}

          {providers.isLoading ? (
            <ul className="space-y-3" aria-label="Loading storage providers">
              {[0, 1].map((i) => <li key={i}><Skeleton className="h-32 w-full rounded-lg" /></li>)}
            </ul>
          ) : providers.isError ? (
            <ErrorState message={storageErrorMessage(providers.error, "The storage providers could not be loaded.")} onRetry={() => providers.refetch()} />
          ) : list.length === 0 ? (
            <EmptyState icon={HardDrive} title="No storage providers" description="The configured storage appears here once the API has started." />
          ) : (
            <ul className="space-y-3" aria-label="Storage providers">
              {list.map((p) => (
                <ProviderCard
                  key={p.id}
                  provider={p}
                  usage={usageOf(p)}
                  canManage={isOwner}
                  onEdit={() => setDialog({ type: "form", mode: { type: "edit", provider: p } })}
                  onActivate={() => setDialog({ type: "activate", id: p.id })}
                  onRemove={() => setDialog({ type: "remove", id: p.id })}
                />
              ))}
            </ul>
          )}
          {usage.isError && <p className="text-xs text-muted-foreground" role="status">Live usage could not be loaded; the counts shown are from the provider list.</p>}

          <p className="pt-1 text-sm text-muted-foreground">
            Files already stored stay on the provider that holds them. To see them or move them to another provider, open{" "}
            <StoredFilesLink />.
          </p>
          <p className="text-xs text-muted-foreground">
            Every change asks for your password again and is recorded in the audit log, and the owner is emailed.{" "}
            <a href={STORAGE_OVERVIEW_DOCS_URL} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline">
              How storage providers work <ExternalLink className="h-3 w-3" aria-hidden="true" />
              <span className="sr-only">(opens in a new tab)</span>
            </a>
          </p>
        </CardContent>
      </Card>

      {isOwner && dialog?.type === "form" && <ProviderFormDialog key={dialog.mode.type === "edit" ? dialog.mode.provider.id : "add"} mode={dialog.mode} onClose={close} />}
      {isOwner && target && dialog?.type === "activate" && (
        <ActivateProviderDialog provider={target} active={active} open onOpenChange={(v) => { if (!v) close(); }} />
      )}
      {isOwner && target && dialog?.type === "remove" && (
        <RemoveProviderDialog provider={target} open onOpenChange={(v) => { if (!v) close(); }} />
      )}
    </div>
  );
}
