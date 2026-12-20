package handler

import (
	"errors"
	"testing"
)

func TestSSOLoginErrorMessage_PassesThroughPolicyRefusals(t *testing.T) {
	actionable := []string{
		"an account with this email address already exists but its email address has not been verified, so okta can't be linked to it automatically.",
		"this email address is not verified by okta, so it can't be used to sign in or create an account.",
		"email domain evil.com is not allowed for SSO",
		"SSO provider okta is not available",
	}
	for _, msg := range actionable {
		if got := ssoLoginErrorMessage(errors.New(msg)); got != msg {
			t.Errorf("message hidden: %q -> %q", msg, got)
		}
	}
	if got := ssoLoginErrorMessage(errors.New("create SSO user: pq: connection refused")); got == "create SSO user: pq: connection refused" {
		t.Error("internal errors must not be passed through")
	}
}
