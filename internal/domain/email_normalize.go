package domain

import "strings"

// NormalizeEmail returns the canonical form in which email addresses are
// stored and compared: surrounding whitespace removed and lower-cased.
// users.email is matched exactly, so every path that writes or looks up an
// address must go through this.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
