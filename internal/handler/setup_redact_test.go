package handler

import "testing"

// redactDSN feeds the setup wizard's "which datastore am I about to write to?"
// display. It runs before any account exists, so it must never echo a password
// back — including when the DSN is malformed and url.Parse gives up.
func TestRedactDSN(t *testing.T) {
	tests := []struct {
		name, dsn, want string
	}{
		{"postgres with credentials", "postgres://burnerbyte:s3cret@postgres:5432/burnerbyte?sslmode=disable", "postgres:5432/burnerbyte"},
		{"redis with password", "redis://:s3cret@redis:6379", "redis:6379"},
		{"redis with db index", "redis://localhost:6379/0", "localhost:6379/0"},
		{"no credentials", "postgres://db.internal:5432/app", "db.internal:5432/app"},
		{"empty", "", "(not configured)"},
		{"whitespace only", "   ", "(not configured)"},
		{"no host", "postgres://", "(unparsable)"},
		{"garbage", "://:::", "(unparsable)"},
		{"keyword/value", "host=db port=5432 user=app password=s3cret dbname=mail sslmode=disable", "db:5432/mail"},
		{"keyword/value spaced and quoted", "host = 'pg.internal' dbname='my app' password='s 3 \\'cret'", "pg.internal/my app"},
		{"keyword/value no port or db", "host=db password=x", "db"},
		{"keyword/value multi-host", "host=a,b port=5432,5433 dbname=app", "a:5432/app"},
		{"keyword/value hostaddr", "hostaddr=10.0.0.5 dbname=app", "10.0.0.5/app"},
		{"keyword/value unix socket", "host=/var/run/postgresql dbname=app", "unix:/var/run/postgresql/app"},
		{"keyword/value no host", "dbname=app password=x", "(unparsable)"},
		{"keyword/value unterminated quote", "host='db password=x", "(unparsable)"},
		{"keyword/value missing equals", "host db=1", "(unparsable)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactDSN(tc.dsn); got != tc.want {
				t.Errorf("redactDSN(%q) = %q, want %q", tc.dsn, got, tc.want)
			}
		})
	}
}

// The property that actually matters: no output may contain the secret.
func TestRedactDSNNeverLeaksPassword(t *testing.T) {
	for _, dsn := range []string{
		"postgres://user:hunter2@host:5432/db",
		"redis://:hunter2@host:6379/0",
		"postgres://user:hunter2@host:5432/db?sslmode=verify-full&x=1",
		"not-a-url-hunter2",
		"://:hunter2",
		"host=db password=hunter2 dbname=app",
		"host=db password='hunter2' dbname=app",
		"password=hunter2 host=db",
		"host='db password=hunter2",
		"dbname=app password=hunter2",
	} {
		if got := redactDSN(dsn); contains(got, "hunter2") {
			t.Errorf("redactDSN(%q) = %q, leaks the password", dsn, got)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
