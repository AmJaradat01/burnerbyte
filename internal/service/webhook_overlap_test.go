package service

import (
	"testing"
	"time"
)

func TestParseSecretOverlap(t *testing.T) {
	ok := map[string]time.Duration{"": 0, "0": 0, "0s": 0, " 24h ": 24 * time.Hour, "1m": time.Minute, "168h": MaxSecretOverlap}
	for in, want := range ok {
		got, err := ParseSecretOverlap(in)
		if err != nil || got != want {
			t.Errorf("ParseSecretOverlap(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"1d", "-1h", "59s", "169h", "abc"} {
		if _, err := ParseSecretOverlap(in); err == nil {
			t.Errorf("ParseSecretOverlap(%q) accepted", in)
		}
	}
}
