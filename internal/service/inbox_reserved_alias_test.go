package service

import (
	"strings"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// Every spelling of a reserved local part that reaches the same mailbox is
// refused, with a message that says why. smtpd lowercases recipients, so case
// and surrounding space are the only variations; the product does not fold
// plus-addressing or dots.
func TestInboxLocalPart_RefusesReservedAliases(t *testing.T) {
	reserved := config.DefaultReservedInboxAliases
	for _, alias := range []string{
		"admin", "Admin", "ADMINISTRATOR", " postmaster ", "hostmaster", "webmaster",
		"abuse", "security", "root", "noreply", "no-reply", "mailer-daemon", "ssl-admin", "noc",
	} {
		_, err := inboxLocalPart(strp(alias), reserved)
		if err == nil {
			t.Errorf("alias %q was accepted", alias)
			continue
		}
		if !strings.Contains(err.Error(), "is reserved") {
			t.Errorf("alias %q: unclear error %q", alias, err)
		}
	}
}

func TestInboxLocalPart_AcceptsOtherAliases(t *testing.T) {
	reserved := config.DefaultReservedInboxAliases
	for alias, want := range map[string]string{
		"info": "info", "admin2": "admin2", "my-admin": "my-admin", "post.master": "post.master",
		"Signup-Test": "signup-test", " qa ": "qa",
	} {
		got, err := inboxLocalPart(strp(alias), reserved)
		if err != nil || got != want {
			t.Errorf("alias %q: got %q, %v; want %q", alias, got, err, want)
		}
	}
	// Invalid aliases are still refused for what they are.
	if _, err := inboxLocalPart(strp("a b"), reserved); err == nil || !strings.Contains(err.Error(), "invalid alias") {
		t.Errorf("invalid alias: %v", err)
	}
}

// The list is configuration: entries match case-insensitively, and an empty
// list reserves nothing.
func TestInboxLocalPart_ConfiguredList(t *testing.T) {
	if _, err := inboxLocalPart(strp("billing"), []string{" Billing "}); err == nil {
		t.Error("configured entry not applied")
	}
	if got, err := inboxLocalPart(strp("admin"), nil); err != nil || got != "admin" {
		t.Errorf("empty list: got %q, %v", got, err)
	}
}

// A random local part that happens to be reserved is drawn again, and a
// generator that only ever yields reserved words fails instead of handing
// one out.
func TestInboxLocalPart_RandomNeverReserved(t *testing.T) {
	prev := generateLocalPart
	t.Cleanup(func() { generateLocalPart = prev })

	draws := []string{"security", "admin", "x7k2m9qa"}
	generateLocalPart = func() (string, error) {
		next := draws[0]
		draws = draws[1:]
		return next, nil
	}
	got, err := inboxLocalPart(nil, config.DefaultReservedInboxAliases)
	if err != nil || got != "x7k2m9qa" {
		t.Fatalf("got %q, %v; want the first unreserved draw", got, err)
	}

	calls := 0
	generateLocalPart = func() (string, error) { calls++; return "security", nil }
	if _, err := inboxLocalPart(strp("  "), config.DefaultReservedInboxAliases); err == nil {
		t.Fatal("handed out a reserved random local part")
	}
	if calls != randomLocalPartAttempts {
		t.Fatalf("drew %d times, want %d", calls, randomLocalPartAttempts)
	}
}
