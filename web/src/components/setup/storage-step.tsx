"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { Crown, ExternalLink, LoaderCircle, RefreshCw } from "lucide-react";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { KindPicker, type KindOption } from "@/components/storage/kind-picker";
import { ProviderFields } from "@/components/storage/provider-fields";
import { ProbeResultView } from "@/components/storage/probe-result";
import { focusFirstInvalid, useProviderForm } from "@/hooks/use-provider-form";
import {
  KIND_LABELS,
  KIND_PERMISSIONS,
  PROVIDER_DOCS_URL,
  STORAGE_KINDS,
  buildProviderInput,
  emptyProviderForm,
  kindLabel,
  providerLocation,
  settingsKey,
  storageErrorMessage,
  type ProbeResult,
  type StorageKind,
  type StorageKindInfo,
  type StorageProviderInput,
} from "@/lib/storage-providers";

export const BUNDLED = "bundled";

/** GET /setup/storage/kinds. */
export interface SetupStorageKinds {
  bundled: { kind: string; endpoint_configured: boolean };
  kinds: StorageKindInfo[];
}

/** POST /setup/test-storage. */
interface SetupTestResponse {
  success: boolean;
  message: string;
  kind: string;
  steps: ProbeResult["steps"] | null;
  response_time: string;
}

/** The storage step of /setup/complete: the bundled storage, or a provider. */
export type SetupStoragePayload = { kind: typeof BUNDLED } | StorageProviderInput;

/**
 * State of the setup wizard's storage step. The bundled storage (the MinIO
 * of the one-command install, or the local directory when none is
 * configured) is preselected and needs nothing more; any other provider
 * must pass a real connection test with exactly the settings that will be
 * saved before the wizard moves on.
 */
export function useSetupStorage() {
  const [kinds, setKinds] = useState<SetupStorageKinds | null>(null);
  const [kindsError, setKindsError] = useState(false);
  const [choice, setChoiceState] = useState<string>(BUNDLED);
  const provider = useProviderForm(emptyProviderForm("s3"), { nameOptional: true });
  const [tested, setTested] = useState<{ key: string; result: ProbeResult } | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [testing, setTesting] = useState(false);

  useEffect(() => {
    api.get<SetupStorageKinds>("/setup/storage/kinds").then(setKinds, () => setKindsError(true));
  }, []);

  const isBundled = choice === BUNDLED;
  const key = isBundled ? BUNDLED : settingsKey(provider.form);
  const { setKind } = provider;

  const setChoice = useCallback((v: string) => {
    setChoiceState(v);
    setTestError(null);
    setTested(null);
    if (v !== BUNDLED) setKind(v as StorageKind);
  }, [setKind]);

  const passed = tested?.key === key && tested.result.ok;
  /** The bundled storage can be used untested, as /setup/complete allows. */
  const ready = isBundled || (provider.valid && passed);

  const runTest = async (container: HTMLElement | null) => {
    setTestError(null);
    if (!isBundled && !provider.check()) {
      requestAnimationFrame(() => focusFirstInvalid(container));
      return;
    }
    const testedKey = key;
    setTesting(true);
    try {
      const body = isBundled ? { kind: BUNDLED } : buildProviderInput(provider.form);
      const res = await api.post<SetupTestResponse>("/setup/test-storage", body);
      setTested({ key: testedKey, result: { ok: res.success, message: res.message, steps: res.steps ?? [] } });
    } catch (err) {
      setTested(null);
      setTestError(storageErrorMessage(err, "The test could not be run."));
    } finally {
      setTesting(false);
    }
  };

  const bundledLabel = kinds?.bundled.kind === "local" ? "Bundled local disk" : "Bundled MinIO";
  const payload = (): SetupStoragePayload => (isBundled ? { kind: BUNDLED } : buildProviderInput(provider.form));
  const summary = isBundled
    ? bundledLabel
    : `${kindLabel(provider.form.kind)}${providerLocation({ kind: provider.form.kind, config: buildProviderInput(provider.form).config }) ? ` — ${providerLocation({ kind: provider.form.kind, config: buildProviderInput(provider.form).config })}` : ""}`;

  return { kinds, kindsError, choice, setChoice, isBundled, provider, tested, testError, testing, passed, ready, runTest, payload, summary, bundledLabel, key };
}

export type SetupStorageState = ReturnType<typeof useSetupStorage>;

export function SetupStorageStep({ s }: { s: SetupStorageState }) {
  const bodyRef = useRef<HTMLDivElement>(null);
  const kindList: StorageKind[] = s.kinds?.kinds.map((k) => k.kind) ?? [...STORAGE_KINDS];
  const options: KindOption[] = [
    {
      value: BUNDLED,
      kind: s.kinds?.bundled.kind ?? "minio",
      label: s.bundledLabel,
      description:
        s.kinds?.bundled.kind === "local"
          ? "The attachments directory this server was started with. Nothing to configure."
          : "The MinIO server the one-command install runs beside BurnerByte. Nothing to configure.",
      badge: "Recommended",
    },
    ...kindList.map((k) => ({
      value: k,
      kind: k,
      label: s.kinds?.kinds.find((x) => x.kind === k)?.label ?? KIND_LABELS[k],
      description: s.kinds?.kinds.find((x) => x.kind === k)?.description ?? "",
    })),
  ];
  const form = s.provider.form;
  const stale = s.tested && s.tested.key !== s.key;

  return (
    <div ref={bodyRef} className="space-y-5">
      <p className="flex gap-2 rounded-lg border border-primary/20 bg-primary/5 p-3 text-xs text-muted-foreground">
        <Crown className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        <span>
          The account you are creating becomes the <strong className="text-foreground">platform owner</strong>: the only account that can
          change storage later, in Settings → Storage, until it hands the role to another system admin.
        </span>
      </p>
      {s.kindsError && (
        <p role="alert" className="text-xs text-destructive">The list of providers could not be loaded; the built-in list is shown.</p>
      )}
      <KindPicker legend="Where should email attachments be stored?" options={options} value={s.choice} onChange={s.setChoice} />

      {!s.isBundled && (
        <>
          <ProviderFields
            form={form}
            onChange={s.provider.patch}
            onSecretChange={s.provider.setSecret}
            errors={s.provider.shownErrors}
            onBlurField={s.provider.touch}
          />
          <div className="rounded-lg border bg-muted/30 p-3 text-xs text-muted-foreground">
            <p className="font-medium text-foreground">What {KIND_LABELS[form.kind]} needs</p>
            <p className="mt-1">{KIND_PERMISSIONS[form.kind]}</p>
            <a href={PROVIDER_DOCS_URL} target="_blank" rel="noreferrer noopener" className="mt-1.5 inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline">
              Setting up each provider <ExternalLink className="h-3 w-3" aria-hidden="true" />
              <span className="sr-only">(opens in a new tab)</span>
            </a>
          </div>
        </>
      )}

      <div className="space-y-2" aria-live="polite">
        <Button type="button" variant="outline" size="sm" className="gap-1.5" onClick={() => void s.runTest(bodyRef.current)} disabled={s.testing}>
          {s.testing ? <><LoaderCircle className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> Testing…</> : <><RefreshCw className="h-3.5 w-3.5" aria-hidden="true" /> Test connection</>}
        </Button>
        {s.testError && <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">{s.testError}</p>}
        {s.tested && !s.testing && !stale && <ProbeResultView result={s.tested.result} />}
        {stale && !s.testing && <p className="text-xs text-warning" role="status">The settings changed since the last test. Test again to continue.</p>}
        {!s.isBundled && !s.passed && !s.testing && (
          <p className="text-xs text-muted-foreground">Next is available once the connection test passes with these settings.</p>
        )}
        {s.isBundled && !s.tested && (
          <p className="text-xs text-muted-foreground">Optional: test that the bundled storage accepts writes before you continue.</p>
        )}
      </div>
    </div>
  );
}
