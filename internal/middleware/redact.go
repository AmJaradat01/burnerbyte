package middleware

import (
	"net/url"
	"strings"
)

// Request logs used to record the raw path, which put live secrets in the
// log stream: email-verification tokens (/auth/verify-email/{token}), invite
// tokens (/invites/{token}/preview, /invites/{token}/accept) and, once a
// query is logged, SSO codes and state, WebSocket tickets and pending-login
// tokens. Anyone with log access could redeem them. These helpers replace
// those values before they are logged.

// Redacted replaces a secret value in logs.
const Redacted = "[REDACTED]"

// secretAfterSegment lists path segments whose following segment is a
// bearer secret.
var secretAfterSegment = map[string]bool{
	"verify-email":   true,
	"reset-password": true,
	"invites":        true,
}

// secretQueryKeys lists query parameters that carry bearer secrets.
var secretQueryKeys = map[string]bool{
	"token":         true,
	"ticket":        true,
	"code":          true,
	"state":         true,
	"pending_token": true,
	"access_token":  true,
	"refresh_token": true,
	"invite_token":  true,
	"sso_code":      true,
}

// RedactPath returns path with secret path segments replaced.
//
// /orgs/{orgId}/invites/{inviteId} is left alone: there the segment is an
// invite's database ID, which grants nothing, and is useful when debugging.
func RedactPath(path string) string {
	segs := strings.Split(path, "/")
	changed := false
	for i := 0; i+1 < len(segs); i++ {
		if !secretAfterSegment[strings.ToLower(segs[i])] || segs[i+1] == "" {
			continue
		}
		if strings.EqualFold(segs[i], "invites") && i >= 2 && strings.EqualFold(segs[i-2], "orgs") {
			continue
		}
		segs[i+1] = Redacted
		changed = true
		i++
	}
	if !changed {
		return path
	}
	return strings.Join(segs, "/")
}

// RedactQuery returns rawQuery with the values of secret parameters
// replaced. A query that cannot be parsed is dropped entirely rather than
// logged as-is.
func RedactQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return Redacted
	}
	changed := false
	for k := range values {
		if secretQueryKeys[strings.ToLower(k)] {
			for i := range values[k] {
				values[k][i] = Redacted
			}
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	// Encode escapes the brackets; keep the marker readable.
	return strings.ReplaceAll(values.Encode(), url.QueryEscape(Redacted), Redacted)
}

// RedactURL returns the path and query of u, safe to log.
func RedactURL(u *url.URL) string {
	p := RedactPath(u.Path)
	if q := RedactQuery(u.RawQuery); q != "" {
		return p + "?" + q
	}
	return p
}
