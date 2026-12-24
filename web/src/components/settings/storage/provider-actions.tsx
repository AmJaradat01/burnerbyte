"use client";

import type { ReactNode } from "react";
import Link from "next/link";
import { toast } from "sonner";
import { ProbeResultView } from "@/components/storage/probe-result";
import { useActivateProvider, useRemoveProvider } from "@/hooks/use-storage-providers";
import { formatBytes, inUseFromError, probeFromError, type StorageProvider } from "@/lib/storage-providers";
import { sectionHref } from "@/components/settings/settings-sections";
import { ConfirmIdentityDialog } from "./confirm-identity-dialog";

/** A link to Settings → Stored files, where files are moved between providers. */
export function StoredFilesLink({ children = "Stored files" }: { children?: ReactNode }) {
  return (
    <Link href={sectionHref("files")} scroll={false} className="font-medium text-primary underline-offset-4 hover:underline">
      {children}
    </Link>
  );
}

/**
 * Makes a provider the one new files are written to. Its saved settings are
 * tested first by the server; files already stored stay where they are.
 */
export function ActivateProviderDialog({ provider, active, open, onOpenChange }: {
  provider: StorageProvider;
  /** The provider that is active now. */
  active: StorageProvider | undefined;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const activate = useActivateProvider();
  return (
    <ConfirmIdentityDialog
      open={open}
      onOpenChange={onOpenChange}
      title={`Activate ${provider.name}?`}
      description={
        <>
          <p>
            <strong className="text-foreground">New files go here.</strong> Every attachment received from now on is stored on{" "}
            {provider.name}{active ? <> instead of {active.name}</> : null}.
          </p>
          <p>
            <strong className="text-foreground">Existing files stay where they are.</strong> They keep being read and deleted on the
            provider that holds them{active && active.usage.objects > 0 ? <> ({active.usage.objects.toLocaleString()} files, {formatBytes(active.usage.bytes)} on {active.name})</> : null}.
            To move them, use <StoredFilesLink />.
          </p>
          <p>The provider&apos;s saved settings are tested again first; if the test fails, nothing changes.</p>
        </>
      }
      phrase={{ what: "the provider's name", value: provider.name }}
      actionLabel="Activate"
      pendingLabel="Testing and activating…"
      pendingAction={{ action: "activate", providerId: provider.id }}
      onConfirm={async (c) => {
        await activate.mutateAsync({ id: provider.id, ...c });
        toast.success(`${provider.name} is now active`, { description: "New files are stored there." });
        onOpenChange(false);
      }}
      renderError={(err) => {
        const p = probeFromError(err);
        return p ? <ProbeResultView result={p} /> : null;
      }}
    />
  );
}

/** What stops a provider from being removed, from what the list already knows. */
export function removalBlocker(p: StorageProvider): ReactNode | null {
  if (p.active) return "This is the active provider: new files are stored here. Activate another provider first.";
  const { objects, pending_deletion: pending } = p.usage;
  if (objects > 0 || pending > 0) {
    return (
      <>
        It still holds {objects.toLocaleString()} {objects === 1 ? "file" : "files"} ({formatBytes(p.usage.bytes)}) and{" "}
        {pending.toLocaleString()} {pending === 1 ? "file" : "files"} waiting to be deleted. Move its files to another provider
        from <StoredFilesLink />, or wait until they expire, then remove it.
      </>
    );
  }
  return null;
}

/** Removes a provider that is inactive and empty. */
export function RemoveProviderDialog({ provider, open, onOpenChange }: {
  provider: StorageProvider;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const remove = useRemoveProvider();
  const blocked = removalBlocker(provider);
  return (
    <ConfirmIdentityDialog
      open={open}
      onOpenChange={onOpenChange}
      destructive
      title={`Remove ${provider.name}?`}
      description={
        <p>
          The provider and its stored credentials are deleted from BurnerByte. Nothing is deleted from the bucket or directory
          itself. This cannot be undone; you can add it again later.
        </p>
      }
      blocked={blocked ? <><p className="font-medium text-foreground">This provider cannot be removed yet.</p><p className="mt-1 text-muted-foreground">{blocked}</p></> : undefined}
      phrase={{ what: "the provider's name", value: provider.name }}
      actionLabel="Remove provider"
      pendingLabel="Removing…"
      pendingAction={{ action: "remove", providerId: provider.id }}
      onConfirm={async (c) => {
        await remove.mutateAsync({ id: provider.id, ...c });
        toast.success(`${provider.name} removed`);
        onOpenChange(false);
      }}
      renderError={(err) => {
        const n = inUseFromError(err);
        return n ? (
          <p className="text-xs text-muted-foreground">
            Holds {n.objects.toLocaleString()} {n.objects === 1 ? "file" : "files"}; {n.pendingDeletion.toLocaleString()} waiting to be deleted.
          </p>
        ) : null;
      }}
    />
  );
}
