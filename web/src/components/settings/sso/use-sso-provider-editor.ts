"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { validateSSOProviderForm } from "@/lib/sso";
import { buildSSOProviderPayload } from "@/lib/sso-provider-payload";
import { toast } from "sonner";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import type { SSOProviderData } from "./types";

/**
 * State of the SSO provider create/edit card: the provider being edited,
 * field validation (errors shown once a field is touched) and saving. The
 * card counts as having unsaved changes once any value differs from what it
 * was opened with.
 */
export function useSSOProviderEditor() {
  const qc = useQueryClient();
  const [editing, setEditingState] = useState<Partial<SSOProviderData> | null>(null);
  const [opened, setOpened] = useState<Partial<SSOProviderData> | null>(null);
  const [saving, setSaving] = useState(false);
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});

  const validateForm = validateSSOProviderForm;

  /** Opens the card for a provider (or a new one), or closes it with null. */
  const setEditing = (p: Partial<SSOProviderData> | null) => {
    setEditingState(p);
    setOpened(p);
  };

  const handleFieldChange = (key: string, val: unknown) => {
    setEditingState((prev) => {
      if (!prev) return prev;
      const updated = { ...prev, [key]: val };
      const newErrors = validateForm(updated);
      setErrors(newErrors);
      return updated;
    });
  };

  const handleFieldBlur = (key: string) => {
    setTouched((prev) => ({ ...prev, [key]: true }));
    if (editing) {
      const newErrors = validateForm(editing);
      setErrors(newErrors);
    }
  };

  const isFormValid = editing ? Object.keys(validateForm(editing)).length === 0 : false;

  // Reset validation state when editing changes
  const editingId = editing?.id ?? (editing ? "__new__" : null);
  const [lastEditingId, setLastEditingId] = useState<string | null>(null);
  if (editingId !== lastEditingId) {
    setLastEditingId(editingId);
    if (editing) {
      setTouched({});
      setErrors({});
    }
  }

  const dirty = editing !== null && JSON.stringify(editing) !== JSON.stringify(opened);
  useUnsavedChanges(dirty);

  const save = async () => {
    if (!editing) return;
    setSaving(true);
    try {
      const payload = buildSSOProviderPayload(editing);
      if (editing.id) {
        await api.put(`/admin/sso/providers/${encodeURIComponent(editing.id)}`, payload);
      } else {
        await api.post("/admin/sso/providers", payload);
      }
      qc.invalidateQueries({ queryKey: ["admin-sso-providers"] });
      setEditing(null);
      toast.success(editing.id ? "Provider updated" : "Provider created");
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : "Failed");
    } finally {
      setSaving(false);
    }
  };

  const set = (key: string, val: unknown) => setEditingState((f) => f ? { ...f, [key]: val } : f);

  return {
    editing, setEditing, cancel: () => setEditing(null),
    touched, errors, handleFieldChange, handleFieldBlur, set,
    isFormValid, save, saving, dirty,
  };
}

export type SSOProviderEditor = ReturnType<typeof useSSOProviderEditor>;
