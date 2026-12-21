package service

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
)

// Invite email-domain DNS check modes (defaults.invite_mx_check).
const (
	InviteMXCheckOn     = "on"
	InviteMXCheckOff    = "off"
	InviteMXCheckStrict = "strict"
)

// NormalizeInviteMXCheck maps a configured value to one of the modes. Empty
// and unrecognised values mean "on", the default; boolean spellings are
// accepted because YAML 1.1 tooling turns a bare on/off into true/false.
func NormalizeInviteMXCheck(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "false", "0", "no", "disabled":
		return InviteMXCheckOff
	case "strict":
		return InviteMXCheckStrict
	default:
		return InviteMXCheckOn
	}
}

// errEmailDomainNoMail is the definitive answer: the domain does not exist,
// or has neither an MX nor an address record.
func errEmailDomainNoMail(d string) error {
	return fmt.Errorf("email domain %q does not exist or has no mail server", d)
}

// errEmailDomainUnverifiable is returned in strict mode when the resolver
// could not answer.
func errEmailDomainUnverifiable(d string) error {
	return fmt.Errorf("could not verify email domain %q: DNS lookup failed", d)
}

// isDefinitiveDNSMiss reports whether err is an authoritative "no such
// name / no such record" answer, as opposed to a resolver failure, timeout or
// refused query, which say nothing about the domain.
func isDefinitiveDNSMiss(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// checkEmailDomain verifies that an invitee's email domain can receive mail.
// Only a definitive answer (NXDOMAIN, or no MX and no A/AAAA record) rejects
// the invite. A resolver error or timeout used to be reported as "domain does
// not exist", which made every invite fail on servers with restricted DNS; it
// now lets the invite through with a warning, unless mode is strict.
func checkEmailDomain(mode, emailDomain string) error {
	if mode == InviteMXCheckOff {
		return nil
	}
	mx, mxErr := lookupMX(emailDomain)
	if mxErr == nil && len(mx) > 0 {
		return nil
	}
	// No MX (or the MX lookup failed): fall back to an address record, as
	// mail is delivered to the A/AAAA host when there is no MX.
	hosts, hostErr := lookupHost(emailDomain)
	if hostErr == nil && len(hosts) > 0 {
		return nil
	}
	mxMissing := mxErr == nil || isDefinitiveDNSMiss(mxErr)
	hostMissing := hostErr == nil || isDefinitiveDNSMiss(hostErr)
	if mxMissing && hostMissing {
		return errEmailDomainNoMail(emailDomain)
	}
	if mode == InviteMXCheckStrict {
		return errEmailDomainUnverifiable(emailDomain)
	}
	slog.Warn("invite email domain could not be verified; accepting the invite",
		"domain", emailDomain, "mx_error", mxErr, "host_error", hostErr)
	return nil
}
