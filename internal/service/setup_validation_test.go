package service

import "testing"

func TestNormalizeDomainName(t *testing.T) {
	if got, err := NormalizeDomainName("  Mail.Example.COM "); err != nil || got != "mail.example.com" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"", " ", "localhost", "printer.local", "db.internal", "not a domain", "-x.com", "example"} {
		if _, err := NormalizeDomainName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNormalizeInviteEmail(t *testing.T) {
	if got, err := NormalizeInviteEmail(" Bob@Example.COM "); err != nil || got != "bob@example.com" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"", "bob", "bob@", "bob@localhost", "bob@exa..mple.com", "Bob <bob@example.com>x"} {
		if _, err := NormalizeInviteEmail(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestValidateInviteOrgRole(t *testing.T) {
	if r, err := ValidateInviteOrgRole(""); err != nil || r != "member" {
		t.Fatalf("default: %q %v", r, err)
	}
	if _, err := ValidateInviteOrgRole("superuser"); err == nil {
		t.Fatal("unknown role accepted")
	}
}

func TestValidateOrgName(t *testing.T) {
	if n, err := ValidateOrgName("  Acme "); err != nil || n != "Acme" {
		t.Fatalf("got %q %v", n, err)
	}
	if _, err := ValidateOrgName("  "); err == nil {
		t.Fatal("blank name accepted")
	}
}
