package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

type Job struct {
	Name     string
	Interval time.Duration
	Fn       func(ctx context.Context) error
}

type Manager struct {
	jobs []Job
}

func NewManager() *Manager {
	return &Manager{}
}

func (m *Manager) Add(name string, interval time.Duration, fn func(ctx context.Context) error) {
	m.jobs = append(m.jobs, Job{Name: name, Interval: interval, Fn: fn})
}

// runJob runs one pass of j and logs how it ended. Its statements are
// attributed to the job (database.WithJob), so a statement that runs out of
// time is logged with the job's name.
//
// A pass stopped by database.worker_statement_timeout is not an error of
// the job: PostgreSQL cancelled the statement and its transaction is rolled
// back, so nothing it held (row locks, leases it was taking,
// transaction-scoped advisory locks) outlives it, and every job picks up
// what is left on its next pass. It is logged at warning level with the
// job's name; any other failure at error level. A panic is recovered and
// logged, and the job runs again on its next tick.
func runJob(ctx context.Context, j Job, initial bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("worker panic recovered", "name", j.Name, "panic", r)
		}
	}()
	err := j.Fn(database.WithJob(ctx, j.Name))
	if err == nil {
		return
	}
	switch {
	case ctx.Err() != nil:
		// Stopping: a statement cancelled by the shutdown is not a failure.
		slog.Info("worker run interrupted by shutdown", "name", j.Name, "error", err)
	case database.IsTimeout(err):
		slog.Warn("worker run stopped: a query ran out of time; the rest is left for the next run",
			"name", j.Name, "initial", initial, "error", err)
	case initial:
		slog.Error("worker initial run error", "name", j.Name, "error", err)
	default:
		slog.Error("worker error", "name", j.Name, "error", err)
	}
}

// errorLevel is the level a failed database step inside a job is logged
// at: warning when its statement ran out of time (the step is retried on a
// later pass), error otherwise.
func errorLevel(err error) slog.Level {
	if database.IsTimeout(err) {
		return slog.LevelWarn
	}
	return slog.LevelError
}

func (m *Manager) Start(ctx context.Context) {
	var wg sync.WaitGroup
	for _, job := range m.jobs {
		if job.Interval <= 0 {
			slog.Error("worker has invalid interval, skipping", "name", job.Name)
			continue
		}
		wg.Add(1)
		go func(j Job) {
			defer wg.Done()
			slog.Info("worker started", "name", j.Name, "interval", j.Interval)

			// Run immediately on start
			runJob(ctx, j, true)

			ticker := time.NewTicker(j.Interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					slog.Info("worker stopped", "name", j.Name)
					return
				case <-ticker.C:
					runJob(ctx, j, false)
				}
			}
		}(job)
	}
	wg.Wait()
}
