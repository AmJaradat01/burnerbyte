import { useCallback, useMemo, useState } from "react";
import {
  changeKind,
  validateProviderForm,
  type FormField,
  type ProviderForm,
  type SecretField,
  type StorageKind,
  type ValidateOptions,
} from "@/lib/storage-providers";

/**
 * State of a storage provider settings form, with the server's checks run
 * on every change. A field shows its message once it has been left (blur)
 * or once the user tried to test or save (`showAll`), so typing into an
 * empty form is not met with a wall of errors.
 */
export function useProviderForm(initial: ProviderForm, opts: ValidateOptions = {}) {
  const [form, setForm] = useState(initial);
  const [touched, setTouched] = useState<ReadonlySet<FormField>>(new Set());
  const [showAll, setShowAll] = useState(false);

  const secretSetKey = (opts.secretSet ?? []).join(",");
  const errors = useMemo(
    () => validateProviderForm(form, { secretSet: secretSetKey ? secretSetKey.split(",") : [], nameOptional: opts.nameOptional }),
    [form, secretSetKey, opts.nameOptional],
  );
  const shownErrors = useMemo(() => {
    if (showAll) return errors;
    const out: Partial<Record<FormField, string>> = {};
    for (const [k, v] of Object.entries(errors) as [FormField, string][]) if (touched.has(k)) out[k] = v;
    return out;
  }, [errors, touched, showAll]);

  const patch = useCallback((p: Partial<ProviderForm>) => setForm((f) => ({ ...f, ...p })), []);
  const setSecret = useCallback((field: SecretField, value: string) => setForm((f) => ({ ...f, secrets: { ...f.secrets, [field]: value } })), []);
  const setKind = useCallback((kind: StorageKind) => {
    setForm((f) => changeKind(f, kind));
    setTouched(new Set());
    setShowAll(false);
  }, []);
  const touch = useCallback((field: FormField) => setTouched((t) => (t.has(field) ? t : new Set(t).add(field))), []);
  const reset = useCallback((next: ProviderForm) => {
    setForm(next);
    setTouched(new Set());
    setShowAll(false);
  }, []);

  /** Shows every message; returns whether the form is valid. */
  const check = useCallback(() => {
    setShowAll(true);
    return Object.keys(errors).length === 0;
  }, [errors]);

  return { form, patch, setSecret, setKind, touch, reset, errors, shownErrors, check, valid: Object.keys(errors).length === 0 };
}

/** Moves focus to the first field with a message, after a refused test or save. */
export function focusFirstInvalid(container: HTMLElement | null) {
  const el = container?.querySelector<HTMLElement>('[aria-invalid="true"]');
  el?.focus();
}
