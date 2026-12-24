package storage

// KindInfo describes one provider kind for clients that build a settings
// form (the setup wizard, the admin settings): which settings it takes and,
// per sign-in method, which secret fields.
type KindInfo struct {
	Kind        string     `json:"kind"`
	Label       string     `json:"label"`
	Description string     `json:"description"`
	Required    []string   `json:"required"`
	Optional    []string   `json:"optional"`
	AuthModes   []AuthInfo `json:"auth_modes"`
	SignedLinks bool       `json:"signed_links"`
}

// AuthInfo is one sign-in method of a kind.
type AuthInfo struct {
	Mode        string   `json:"mode"`
	Label       string   `json:"label"`
	Secrets     []string `json:"secrets"`
	Description string   `json:"description,omitempty"`
}

// KindCatalog lists every provider kind in display order.
func KindCatalog() []KindInfo {
	return []KindInfo{
		{
			Kind: KindMinIO, Label: "MinIO", Description: "A MinIO server, such as the bundled one, or another S3-compatible server.",
			Required: []string{"endpoint", "bucket", "access_key_id"}, Optional: []string{"use_ssl", "region", "addressing", "create_bucket"},
			AuthModes:   []AuthInfo{{Mode: AuthAccessKey, Label: "Access key", Secrets: []string{"secret_access_key", "session_token"}}},
			SignedLinks: true,
		},
		{
			Kind: KindLocal, Label: "Local disk", Description: "A directory on the server's disk. Downloads stream through the API.",
			Required: []string{"path"}, Optional: []string{},
			AuthModes: []AuthInfo{{Mode: "", Label: "None", Secrets: []string{}}},
		},
		{
			Kind: KindS3, Label: "Amazon S3", Description: "An AWS S3 bucket.",
			Required: []string{"bucket", "region"}, Optional: []string{"endpoint", "addressing", "create_bucket"},
			AuthModes: []AuthInfo{
				{Mode: AuthAccessKey, Label: "Access key", Secrets: []string{"secret_access_key", "session_token"}},
				{Mode: AuthDefaultChain, Label: "Default credential chain", Secrets: []string{},
					Description: "Environment variables, the shared credentials file, or the IAM role of the instance, task or pod."},
			},
			SignedLinks: true,
		},
		{
			Kind: KindR2, Label: "Cloudflare R2", Description: "A Cloudflare R2 bucket, through its S3 API with an R2 API token.",
			Required: []string{"account_id", "bucket", "access_key_id"}, Optional: []string{"jurisdiction", "create_bucket"},
			AuthModes:   []AuthInfo{{Mode: AuthAccessKey, Label: "R2 API token (access key ID and secret)", Secrets: []string{"secret_access_key"}}},
			SignedLinks: true,
		},
		{
			Kind: KindAzure, Label: "Azure Blob Storage", Description: "A container in an Azure storage account.",
			Required: []string{"bucket"}, Optional: []string{"account_name", "endpoint", "create_bucket"},
			AuthModes: []AuthInfo{
				{Mode: AuthSharedKey, Label: "Account key", Secrets: []string{"account_key"}},
				{Mode: AuthSAS, Label: "SAS token", Secrets: []string{"sas_token"},
					Description: "Downloads stream through the API: a SAS token cannot sign new links."},
				{Mode: AuthConnectionString, Label: "Connection string", Secrets: []string{"connection_string"}},
				{Mode: AuthDefaultCredential, Label: "Managed identity / default credential", Secrets: []string{},
					Description: "Managed identity, workload identity or environment credentials; links are signed with a user delegation key."},
			},
			SignedLinks: true,
		},
		{
			Kind: KindGCS, Label: "Google Cloud Storage", Description: "A Google Cloud Storage bucket.",
			Required: []string{"bucket"}, Optional: []string{"project_id", "endpoint", "create_bucket"},
			AuthModes: []AuthInfo{
				{Mode: AuthServiceAccount, Label: "Service-account JSON key", Secrets: []string{"service_account_json"}},
				{Mode: AuthADC, Label: "Application Default Credentials", Secrets: []string{},
					Description: "Workload identity, the instance's service account, or GOOGLE_APPLICATION_CREDENTIALS."},
			},
			SignedLinks: true,
		},
	}
}
