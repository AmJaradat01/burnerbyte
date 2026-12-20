package middleware

import (
	"net/url"
	"strings"
	"testing"
)

func TestRedactPath(t *testing.T) {
	cases := map[string]string{
		"/api/v1/auth/verify-email/abc123":          "/api/v1/auth/verify-email/" + Redacted,
		"/api/v1/invites/deadbeef/preview":          "/api/v1/invites/" + Redacted + "/preview",
		"/api/v1/invites/deadbeef/accept":           "/api/v1/invites/" + Redacted + "/accept",
		"/api/v1/auth/reset-password/tok":           "/api/v1/auth/reset-password/" + Redacted,
		"/api/v1/auth/reset-password":               "/api/v1/auth/reset-password",
		"/api/v1/orgs/1b2c/invites/9f8e":            "/api/v1/orgs/1b2c/invites/9f8e",
		"/api/v1/orgs/1b2c/invites/bulk":            "/api/v1/orgs/1b2c/invites/bulk",
		"/api/v1/inboxes/123/emails":                "/api/v1/inboxes/123/emails",
		"/api/v1/auth/verify-email/":                "/api/v1/auth/verify-email/",
		"/api/v1/Auth/Verify-Email/MixedCaseSecret": "/api/v1/Auth/Verify-Email/" + Redacted,
	}
	for in, want := range cases {
		if got := RedactPath(in); got != want {
			t.Errorf("RedactPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactQuery(t *testing.T) {
	for _, raw := range []string{
		"token=s3cret",
		"ticket=s3cret&x=1",
		"code=s3cret&state=s3cret",
		"pending_token=s3cret",
		"Token=s3cret",
	} {
		got := RedactQuery(raw)
		if strings.Contains(got, "s3cret") {
			t.Errorf("RedactQuery(%q) = %q leaks the secret", raw, got)
		}
		if !strings.Contains(got, Redacted) {
			t.Errorf("RedactQuery(%q) = %q has no marker", raw, got)
		}
	}
	if got := RedactQuery("page=2&per_page=50"); got != "page=2&per_page=50" {
		t.Errorf("harmless query changed: %q", got)
	}
	if got := RedactQuery("%zz=s3cret"); strings.Contains(got, "s3cret") {
		t.Errorf("unparseable query leaked: %q", got)
	}
}

func TestRedactURL(t *testing.T) {
	u, _ := url.Parse("/api/v1/auth/sso/okta/callback?code=s3cret&state=s3cret2")
	got := RedactURL(u)
	if strings.Contains(got, "s3cret") || !strings.HasPrefix(got, "/api/v1/auth/sso/okta/callback?") {
		t.Errorf("RedactURL = %q", got)
	}
}
