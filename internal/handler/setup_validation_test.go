package handler

import (
	"strings"
	"testing"
)

type setupInviteRow = struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func TestValidateSetupInvites(t *testing.T) {
	got, err := validateSetupInvites("owner@example.com", []setupInviteRow{
		{Email: " Alice@Example.COM ", Role: ""},
		{Email: "", Role: "admin"},
		{Email: "bob@example.com", Role: "admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Email != "alice@example.com" || got[0].Role != "member" || got[1].Role != "admin" {
		t.Fatalf("unexpected invites: %+v", got)
	}

	bad := map[string][]setupInviteRow{
		"format":    {{Email: "not-an-address", Role: "member"}},
		"no tld":    {{Email: "a@localhost", Role: "member"}},
		"role":      {{Email: "a@example.com", Role: "root"}},
		"admin":     {{Email: "OWNER@example.com", Role: "member"}},
		"duplicate": {{Email: "a@example.com"}, {Email: "A@Example.com"}},
	}
	for name, rows := range bad {
		if _, err := validateSetupInvites("owner@example.com", rows); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestSetupLogoURL(t *testing.T) {
	s := func(v string) *string { return &v }
	if v, err := setupLogoURL(nil); err != nil || v != nil {
		t.Fatalf("nil: %v %v", v, err)
	}
	if v, err := setupLogoURL(s("  ")); err != nil || v != nil {
		t.Fatalf("blank must mean no logo: %v %v", v, err)
	}
	if v, err := setupLogoURL(s(" https://cdn.example.com/l.png ")); err != nil || *v != "https://cdn.example.com/l.png" {
		t.Fatalf("valid: %v %v", v, err)
	}
	for _, bad := range []string{"http://cdn.example.com/l.png", "javascript:alert(1)", "https://user:pw@cdn.example.com/l.png", "data:image/png;base64,AA"} {
		if _, err := setupLogoURL(s(bad)); err == nil || !strings.Contains(strings.ToLower(err.Error()), "logo") {
			t.Errorf("%q accepted (%v)", bad, err)
		}
	}
}
