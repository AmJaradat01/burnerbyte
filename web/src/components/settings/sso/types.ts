/** Shapes of the admin SSO endpoints (/admin/sso/...). */

export interface SSOProviderData {
  id: string;
  name: string;
  provider_type: string;
  client_id: string;
  client_secret: string;
  redirect_url: string;
  issuer_url?: string;
  tenant_id?: string;
  auto_provision: boolean;
  default_org_role: string;
  default_team_role: string;
  default_team_id?: string;
  allowed_domains?: string;
  claim_mappings?: { claim_name: string; claim_value: string; org_role: string; team_id?: string; team_role?: string }[];
  custom_claims?: string[];
  enabled: boolean;
  linked_user_count?: number;
  created_at: string;
  updated_at: string;
}

export interface SSOTestResultData {
  success: boolean;
  endpoint: string;
  status_code?: number;
  message: string;
  response_time: string;
}

export interface SSODomainMapping {
  id: string;
  provider_id: string;
  domain: string;
  org_role: string;
  team_id: string;
  team_role: string;
  team_name?: string;
  created_at: string;
  updated_at: string;
}

export interface DomainMappingPreviewResult {
  email: string;
  email_domain: string;
  provider: string;
  matching_rules: SSODomainMapping[];
  would_bypass_invite: boolean;
  team_assignments: { team_id: string; team_name: string; team_role: string }[];
  org_role?: string;
}

export const emptyProvider: Partial<SSOProviderData> = {
  name: "", provider_type: "google", client_id: "", client_secret: "", redirect_url: "",
  issuer_url: "", tenant_id: "", auto_provision: false, default_org_role: "member",
  default_team_role: "member", default_team_id: undefined, allowed_domains: "", claim_mappings: [], custom_claims: [], enabled: true,
};
