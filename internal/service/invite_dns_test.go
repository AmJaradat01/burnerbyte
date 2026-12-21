package service

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func stubDNS(t *testing.T, mx func(string) ([]*net.MX, error), host func(string) ([]string, error)) {
	t.Helper()
	origMX, origHost := lookupMX, lookupHost
	lookupMX, lookupHost = mx, host
	t.Cleanup(func() { lookupMX, lookupHost = origMX, origHost })
}

var (
	nxdomain   = &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}
	timeoutErr = &net.DNSError{Err: "i/o timeout", Name: "x", IsTimeout: true}
	servfail   = &net.DNSError{Err: "server misbehaving", Name: "x", IsTemporary: true}
	mxRecords  = func(string) ([]*net.MX, error) { return []*net.MX{{Host: "mx.example.", Pref: 10}}, nil }
	noMX       = func(string) ([]*net.MX, error) { return nil, nxdomain }
	aRecords   = func(string) ([]string, error) { return []string{"192.0.2.1"}, nil }
	noA        = func(string) ([]string, error) { return nil, nxdomain }
)

func errMX(err error) func(string) ([]*net.MX, error) {
	return func(string) ([]*net.MX, error) { return nil, err }
}

func errHost(err error) func(string) ([]string, error) {
	return func(string) ([]string, error) { return nil, err }
}

func TestCheckEmailDomain(t *testing.T) {
	cases := []struct {
		name string
		mx   func(string) ([]*net.MX, error)
		host func(string) ([]string, error)
		// want per mode: "" accepted, otherwise a substring of the error
		on, strict string
	}{
		{"mx present", mxRecords, noA, "", ""},
		{"no mx, a record", noMX, aRecords, "", ""},
		{"nxdomain", noMX, noA, "does not exist", "does not exist"},
		{"empty mx answer, no a", func(string) ([]*net.MX, error) { return nil, nil }, noA, "does not exist", "does not exist"},
		{"resolver timeout", errMX(timeoutErr), errHost(timeoutErr), "", "could not verify"},
		{"server failure", errMX(servfail), errHost(servfail), "", "could not verify"},
		{"non-dns error", errMX(errors.New("dial udp: refused")), errHost(errors.New("dial udp: refused")), "", "could not verify"},
		{"mx timeout, a nxdomain", errMX(timeoutErr), noA, "", "could not verify"},
		{"mx timeout, a present", errMX(timeoutErr), aRecords, "", ""},
	}
	for _, tc := range cases {
		stubDNS(t, tc.mx, tc.host)
		for mode, want := range map[string]string{InviteMXCheckOn: tc.on, InviteMXCheckStrict: tc.strict} {
			err := checkEmailDomain(mode, "example.com")
			switch {
			case want == "" && err != nil:
				t.Errorf("%s/%s: rejected: %v", tc.name, mode, err)
			case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
				t.Errorf("%s/%s: got %v, want %q", tc.name, mode, err, want)
			}
		}
	}
}

func TestCheckEmailDomain_OffSkipsLookup(t *testing.T) {
	called := false
	stubDNS(t, func(string) ([]*net.MX, error) { called = true; return nil, nxdomain }, noA)
	if err := checkEmailDomain(InviteMXCheckOff, "example.com"); err != nil || called {
		t.Fatalf("off: err=%v lookup=%v", err, called)
	}
}

func TestNormalizeInviteMXCheck(t *testing.T) {
	for in, want := range map[string]string{
		"": InviteMXCheckOn, "on": InviteMXCheckOn, "true": InviteMXCheckOn, "bogus": InviteMXCheckOn,
		"off": InviteMXCheckOff, "OFF": InviteMXCheckOff, "false": InviteMXCheckOff,
		"strict": InviteMXCheckStrict, " Strict ": InviteMXCheckStrict,
	} {
		if got := NormalizeInviteMXCheck(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// InviteMember follows the configured mode instead of rejecting on a
// resolver failure. An invalid org role makes the call stop right after the
// DNS step, so "invalid org_role" shows the DNS check let it through.
func TestInviteMember_ResolverFailureFollowsMode(t *testing.T) {
	stubDNS(t, errMX(timeoutErr), errHost(timeoutErr))
	svc := NewOrgService(nil, nil, nil, nil, nil, nil, "", 0)
	input := domain.InviteMemberInput{Email: "a@example.com", OrgRole: "no-such-role"}
	for mode, want := range map[string]string{"on": "invalid org_role", "": "invalid org_role", "strict": "could not verify"} {
		svc.SetInviteMXCheck(func() string { return mode })
		_, err := svc.InviteMember(context.Background(), uuid.New(), input, uuid.New())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("mode %q: got %v, want %q", mode, err, want)
		}
	}
	stubDNS(t, noMX, noA)
	svc.SetInviteMXCheck(func() string { return "on" })
	if _, err := svc.InviteMember(context.Background(), uuid.New(), input, uuid.New()); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("nxdomain must still be rejected: %v", err)
	}
}
