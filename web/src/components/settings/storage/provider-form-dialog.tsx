"use client";

import { useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { ExternalLink, Info, LoaderCircle, Play, Save } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useUnsavedChanges, useOptionalUnsavedChangesGuard } from "@/components/settings/unsaved-changes";
import { ProviderFields } from "@/components/storage/provider-fields";
import { KindPicker } from "@/components/storage/kind-picker";
import { ProbeResultView } from "@/components/storage/probe-result";
import { focusFirstInvalid, useProviderForm } from "@/hooks/use-provider-form";
import { useCreateProvider, useStorageKinds, useTestSettings, useUpdateProvider } from "@/hooks/use-storage-providers";
import {
  KIND_LABELS,
  KIND_PERMISSIONS,
  PROVIDER_DOCS_URL,
  STORAGE_KINDS,
  buildProviderInput,
  emptyProviderForm,
  formFromProvider,
  probeFromError,
  settingsKey,
  storageErrorMessage,
  type ProbeResult,
  type StorageKind,
  type StorageProvider,
} from "@/lib/storage-providers";
import { ConfirmIdentityDialog } from "./confirm-identity-dialog";

export type ProviderFormMode = { type: "add" } | { type: "edit"; provider: StorageProvider };

/**
 * Adds a storage provider or edits one. The settings are tested for real
 * (bucket check, put, get, list, delete) before Save is offered; any change
 * after a test needs a new one. A rename alone needs no test. Saving asks
 * for the owner's password. Unsaved edits are protected by the settings
 * page's navigation guard, and closing the dialog with edits asks first.
 */
export function ProviderFormDialog({ mode, onClose }: { mode: ProviderFormMode; onClose: () => void }) {
  const editing = mode.type === "edit" ? mode.provider : null;
  const initial = useMemo(() => (editing ? formFromProvider(editing) : emptyProviderForm("s3")), [editing]);
  const { form, patch, setSecret, setKind, touch, shownErrors, check, valid } = useProviderForm(initial, {
    secretSet: editing?.secret_set,
  });
  const kinds = useStorageKinds();
  const testMut = useTestSettings();
  const create = useCreateProvider();
  const update = useUpdateProvider();
  const guard = useOptionalUnsavedChangesGuard();
  const bodyRef = useRef<HTMLDivElement>(null);

  const [tested, setTested] = useState<{ key: string; result: ProbeResult } | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);

  const key = settingsKey(form);
  const initialKey = useMemo(() => settingsKey(initial), [initial]);
  const settingsDiffer = key !== initialKey;
  const nameChanged = form.name.trim() !== initial.name.trim();
  const dirty = settingsDiffer || nameChanged;
  useUnsavedChanges(dirty);

  const passedNow = tested?.key === key && tested.result.ok;
  const needsTest = !editing || settingsDiffer;
  const canSave = valid && dirty && (!needsTest || passedNow);

  const close = () => onClose();
  const requestClose = () => {
    if (!dirty) return close();
    if (guard) guard.confirmDiscard(close);
    else close();
  };

  const runTest = async () => {
    setTestError(null);
    if (!check()) {
      requestAnimationFrame(() => focusFirstInvalid(bodyRef.current));
      return;
    }
    const testedKey = key;
    try {
      const result = await testMut.mutateAsync({ input: buildProviderInput(form), providerId: editing?.id });
      setTested({ key: testedKey, result });
    } catch (err) {
      setTested(null);
      setTestError(storageErrorMessage(err, "The test could not be run."));
    }
  };

  const save = () => {
    if (!check()) {
      requestAnimationFrame(() => focusFirstInvalid(bodyRef.current));
      return;
    }
    if (canSave) setConfirming(true);
  };

  const confirmSave = async ({ password }: { password: string }) => {
    const input = buildProviderInput(form);
    try {
      if (!editing) {
        const res = await create.mutateAsync({ input, password });
        toast.success(`${res.provider.name} added`, { description: "It is not active yet. Activate it to store new files there." });
      } else {
        await update.mutateAsync({
          id: editing.id,
          password,
          update: settingsDiffer ? { name: input.name, kind: input.kind, config: input.config, secret: input.secret } : { name: input.name },
        });
        toast.success(`${input.name} saved`);
      }
      setConfirming(false);
      close();
    } catch (err) {
      const probe = probeFromError(err);
      if (probe) setTested({ key, result: probe });
      throw err;
    }
  };

  const kindInfo = kinds.data?.find((k) => k.kind === form.kind);
  const options = (kinds.data?.map((k) => k.kind) ?? [...STORAGE_KINDS]).map((k) => ({
    value: k,
    kind: k,
    label: kinds.data?.find((x) => x.kind === k)?.label ?? KIND_LABELS[k],
    description: kinds.data?.find((x) => x.kind === k)?.description ?? "",
  }));
  const pending = create.isPending || update.isPending;

  return (
    <>
      <Dialog open onOpenChange={(v) => { if (!v) requestClose(); }}>
        <DialogContent
          className="sm:max-w-2xl max-h-[92vh] overflow-y-auto"
          onInteractOutside={(e) => { if (dirty) e.preventDefault(); }}
        >
          <DialogHeader>
            <DialogTitle>{editing ? `Edit ${editing.name}` : "Add a storage provider"}</DialogTitle>
            <DialogDescription>
              {editing
                ? "Change the name or the settings. Leave a secret blank to keep the stored one. New settings are tested before they are saved."
                : "New providers are saved inactive. Test the connection, save, then activate it to store new files there."}
            </DialogDescription>
          </DialogHeader>

          <div ref={bodyRef} className="space-y-5">
            {!editing ? (
              <KindPicker legend="Provider" options={options} value={form.kind} onChange={(v) => { setKind(v as StorageKind); setTested(null); setTestError(null); }} />
            ) : (
              editing.managed_by_config && (
                <p className="flex gap-2 rounded-lg border bg-muted/40 p-3 text-xs text-muted-foreground">
                  <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span>
                    These settings come from the configuration file (minio: / BB_MINIO_*). Saving new settings here moves them into
                    the database, which wins from then on, and the endpoint becomes subject to the internal-address check.
                  </span>
                </p>
              )
            )}

            <ProviderFields
              form={form}
              onChange={(p) => patch(p)}
              onSecretChange={setSecret}
              errors={shownErrors}
              onBlurField={touch}
              secretSet={editing && editing.kind === form.kind ? editing.secret_set : []}
            />

            <div className="rounded-lg border bg-muted/30 p-3 text-xs text-muted-foreground">
              <p className="font-medium text-foreground">What {kindInfo?.label ?? KIND_LABELS[form.kind]} needs</p>
              <p className="mt-1">{KIND_PERMISSIONS[form.kind]}</p>
              <a href={PROVIDER_DOCS_URL} target="_blank" rel="noreferrer noopener" className="mt-1.5 inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline">
                Setting up each provider <ExternalLink className="h-3 w-3" aria-hidden="true" />
                <span className="sr-only">(opens in a new tab)</span>
              </a>
            </div>

            <div className="space-y-2" aria-live="polite">
              {testMut.isPending && (
                <p className="flex items-center gap-2 text-sm text-muted-foreground" role="status">
                  <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" /> Testing: writing, reading, listing and deleting a test object…
                </p>
              )}
              {testError && <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">{testError}</p>}
              {tested && !testMut.isPending && (
                <>
                  <ProbeResultView result={tested.result} />
                  {tested.key !== key && (
                    <p className="text-xs text-warning" role="status">The settings changed after this test. Test again before saving.</p>
                  )}
                </>
              )}
            </div>
          </div>

          <DialogFooter className="items-center gap-2 sm:justify-between">
            <p className="text-xs text-muted-foreground" id="provider-save-hint">
              {!dirty ? "Nothing has changed yet." : needsTest && !passedNow ? "Save is available after a passing connection test." : "Ready to save."}
            </p>
            <div className="flex flex-col-reverse gap-2 sm:flex-row">
              <Button type="button" variant="outline" onClick={requestClose}>Cancel</Button>
              {needsTest && (
                <Button type="button" variant="outline" onClick={runTest} disabled={testMut.isPending} className="gap-1.5">
                  {testMut.isPending ? <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" /> : <Play className="h-4 w-4" aria-hidden="true" />}
                  Test connection
                </Button>
              )}
              <Button type="button" onClick={save} disabled={!canSave || pending} aria-describedby="provider-save-hint" className="gap-1.5">
                <Save className="h-4 w-4" aria-hidden="true" /> {editing ? "Save changes" : "Save provider"}
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmIdentityDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={editing ? `Save ${form.name.trim() || editing.name}` : `Add ${form.name.trim()}`}
        description={
          <p>
            {editing && settingsDiffer
              ? "The new settings are tested again, then saved. Files already stored on this provider stay where they are."
              : editing
                ? "The provider is renamed; its settings do not change."
                : "The settings are tested again, then saved. The provider stays inactive until you activate it."}
          </p>
        }
        actionLabel="Confirm and save"
        pendingLabel="Saving…"
        pendingAction={{ action: "save" }}
        onConfirm={confirmSave}
        renderError={(err) => {
          const p = probeFromError(err);
          return p ? <ProbeResultView result={p} /> : null;
        }}
      />
    </>
  );
}

