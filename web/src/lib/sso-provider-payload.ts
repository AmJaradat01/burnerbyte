/** The editable fields of an SSO provider in the settings form. */
export interface SSOProviderFormData {
  id?: string;
  name?: string;
  provider_type?: string;
  client_id?: string;
  client_secret?: string;
  redirect_url?: string;
  issuer_url?: string;
  tenant_id?: string;
  auto_provision?: boolean;
  default_org_role?: string;
  default_team_role?: string;
  default_team_id?: string;
  allowed_domains?: string;
  claim_mappings?: { claim_name: string; claim_value: string; org_role: string; team_id?: string; team_role?: string }[];
  custom_claims?: string[];
  enabled?: boolean;
}

/**
 * The body for POST/PUT /admin/sso/providers. Only writable fields are sent
 * (not id, counts or timestamps), and optional references are normalised:
 * no default team is an explicit null, never "", which the server could not
 * parse as a team ID; a claim mapping without a team carries no team role.
 */
export function buildSSOProviderPayload(form: SSOProviderFormData): Record<string, unknown> {
  const trim = (v?: string) => (v ?? "").trim();
  const teamId = trim(form.default_team_id);
  return {
    name: trim(form.name),
    provider_type: form.provider_type ?? "google",
    client_id: trim(form.client_id),
    client_secret: form.client_secret ?? "",
    redirect_url: trim(form.redirect_url),
    issuer_url: trim(form.issuer_url),
    tenant_id: trim(form.tenant_id),
    auto_provision: !!form.auto_provision,
    default_org_role: form.default_org_role || "member",
    default_team_role: form.default_team_role || "member",
    default_team_id: teamId === "" ? null : teamId,
    allowed_domains: trim(form.allowed_domains),
    claim_mappings: (form.claim_mappings ?? []).map((m) => {
      const mappingTeam = trim(m.team_id);
      return {
        claim_name: trim(m.claim_name),
        claim_value: trim(m.claim_value),
        org_role: m.org_role || "member",
        team_id: mappingTeam,
        team_role: mappingTeam === "" ? "" : m.team_role || "member",
      };
    }),
    custom_claims: form.custom_claims ?? [],
    enabled: form.enabled ?? true,
  };
}
