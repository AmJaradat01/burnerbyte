"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { useUnsavedChangesGuard } from "@/components/settings/unsaved-changes";
import {
  SECTION_PARAM,
  SETTINGS_SECTIONS,
  resolveSection,
  sectionHref,
  type SettingsSection,
  type SettingsSectionKey,
} from "@/components/settings/settings-sections";

/**
 * The active settings section, kept in the URL as `?section=<key>` so it can
 * be linked to, survives a reload and follows browser back/forward.
 *
 * `select` switches section through the router (one history entry per
 * switch). Before it does, and before a back/forward step is applied, the
 * unsaved-changes guard asks the user when a form on the current section is
 * dirty; if they keep editing after a back/forward step, the URL is put back.
 *
 * A `#<key>` fragment (e.g. /settings#sso) is accepted as an alias and turned
 * into the query form.
 */
export function useSettingsSection(visible: SettingsSection[]) {
  const router = useRouter();
  const searchParams = useSearchParams();
  const guard = useUnsavedChangesGuard();
  const search = searchParams.toString();
  const urlSection = resolveSection(searchParams.get(SECTION_PARAM), visible);

  const [shown, setShown] = useState(urlSection);
  const [seenUrl, setSeenUrl] = useState(urlSection);
  // A section the URL moved to (back/forward) while a form was dirty; it is
  // applied only once the user agrees to discard.
  const [heldUrl, setHeldUrl] = useState<SettingsSectionKey | null>(null);

  // Render-time adjustment, so the current section never unmounts (losing its
  // edits) before the user has answered.
  if (urlSection !== seenUrl) {
    setSeenUrl(urlSection);
    if (urlSection !== shown && guard.hasUnsavedChanges()) setHeldUrl(urlSection);
    else setShown(urlSection);
  }

  useEffect(() => {
    if (!heldUrl) return;
    guard.confirmDiscard(
      () => { setHeldUrl(null); setShown(heldUrl); },
      () => { setHeldUrl(null); if (shown) router.replace(sectionHref(shown, search), { scroll: false }); },
    );
  }, [heldUrl]); // eslint-disable-line react-hooks/exhaustive-deps

  // /settings#sso → /settings?section=sso
  useEffect(() => {
    if (searchParams.get(SECTION_PARAM)) return;
    const hash = window.location.hash.slice(1);
    if (!hash) return;
    const key = hash === "overview" ? "system" : hash;
    const known = SETTINGS_SECTIONS.find((s) => s.key === key);
    if (known) router.replace(sectionHref(known.key, search), { scroll: false });
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const select = useCallback((key: SettingsSectionKey) => {
    if (key === shown) return;
    guard.confirmDiscard(() => {
      setShown(key);
      router.push(sectionHref(key, search), { scroll: false });
    });
  }, [guard, router, search, shown]);

  // A section can stop being visible (e.g. the org was left); fall back to
  // what the URL resolves to.
  const active = shown && visible.some((s) => s.key === shown) ? shown : urlSection;
  return { active, select };
}
