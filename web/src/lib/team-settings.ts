export interface TeamSettingsForm {
  name: string;
  description: string;
  attachments: string;
  maxTTL: string;
}

export interface TeamPatch {
  name?: string;
  description?: string;
  settings?: { attachments_enabled?: string; max_inbox_ttl?: string | null };
}

/**
 * The PATCH body for the team settings form: only changed fields. Clearing
 * the max inbox TTL sends `null`, which the API treats as "remove the
 * override and inherit the org's limit".
 */
export function teamSettingsPatch(before: TeamSettingsForm, after: TeamSettingsForm): TeamPatch | null {
  const body: TeamPatch = {};
  const settings: NonNullable<TeamPatch["settings"]> = {};
  if (after.name.trim() !== before.name.trim()) body.name = after.name.trim();
  if (after.description.trim() !== before.description.trim()) body.description = after.description.trim();
  if (after.attachments !== before.attachments) settings.attachments_enabled = after.attachments;
  const ttl = after.maxTTL.trim();
  if (ttl !== before.maxTTL.trim()) settings.max_inbox_ttl = ttl === "" ? null : ttl;
  if (Object.keys(settings).length > 0) body.settings = settings;
  return Object.keys(body).length > 0 ? body : null;
}
