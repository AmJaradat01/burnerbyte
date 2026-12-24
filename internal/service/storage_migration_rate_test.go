package service

import (
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

func TestMoveRate(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *postgres.MigrationJob {
		s := now.Add(-d)
		return &postgres.MigrationJob{StartedAt: &s}
	}
	cases := []struct {
		name  string
		job   *postgres.MigrationJob
		bytes int64
		want  int64
	}{
		{"running for minutes: the last minute", at(10 * time.Minute), 6000, 100},
		{"started 10s ago: those 10 seconds", at(10 * time.Second), 1000, 100},
		{"just started: at least one second", at(100 * time.Millisecond), 500, 500},
		{"not started", &postgres.MigrationJob{}, 600, 10},
	}
	for _, c := range cases {
		if got := moveRate(c.job, c.bytes, now); got != c.want {
			t.Errorf("%s: moveRate = %d, want %d", c.name, got, c.want)
		}
	}
}
