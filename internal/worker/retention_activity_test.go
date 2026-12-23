package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeActivityPurger struct {
	cutoff time.Time
	calls  int
	err    error
}

func (f *fakeActivityPurger) PurgeActivityOlderThan(_ context.Context, cutoff time.Time) (int64, error) {
	f.calls++
	f.cutoff = cutoff
	return 3, f.err
}

func TestRetentionJobPurgesActivityBuckets(t *testing.T) {
	p := &fakeActivityPurger{}
	window := 731 * 24 * time.Hour
	job := RetentionJob(nil, nil, nil, nil, func() RetentionSettings {
		return RetentionSettings{ActivityBuckets: window}
	}, WithActivityPurge(p))
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	if p.calls != 1 {
		t.Fatalf("purge called %d times, want 1", p.calls)
	}
	if d := after.Sub(p.cutoff); d < window || d > window+time.Minute {
		t.Fatalf("cutoff %v is %v before now, want %v", p.cutoff, d, window)
	}

	// A zero window keeps the buckets; an error is reported.
	p = &fakeActivityPurger{}
	_ = RetentionJob(nil, nil, nil, nil, func() RetentionSettings { return RetentionSettings{} }, WithActivityPurge(p))(context.Background())
	if p.calls != 0 {
		t.Fatal("a zero window must not purge")
	}
	p = &fakeActivityPurger{err: errors.New("boom")}
	err := RetentionJob(nil, nil, nil, nil, func() RetentionSettings { return RetentionSettings{ActivityBuckets: window} }, WithActivityPurge(p))(context.Background())
	if err == nil {
		t.Fatal("purge error was swallowed")
	}
}
