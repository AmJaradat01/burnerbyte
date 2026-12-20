package bgtask

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestShutdownWaitsForTasks(t *testing.T) {
	g := New()
	var finished atomic.Bool
	release := make(chan struct{})
	g.Go("slow", func(context.Context) {
		<-release
		finished.Store(true)
	})
	go func() { time.Sleep(50 * time.Millisecond); close(release) }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := g.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if !finished.Load() {
		t.Fatal("Shutdown returned before the task finished")
	}
}

func TestShutdownWaitsForTasksStartedByTasks(t *testing.T) {
	g := New()
	var finished atomic.Bool
	g.Go("parent", func(context.Context) {
		time.Sleep(20 * time.Millisecond)
		g.Go("child", func(context.Context) {
			time.Sleep(30 * time.Millisecond)
			finished.Store(true)
		})
	})
	if err := g.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !finished.Load() {
		t.Fatal("Shutdown returned before the child task finished")
	}
}

func TestShutdownWithNothingRunning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // even an expired context succeeds when there is nothing to wait for
	if err := New().Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDeadlineCancelsTasks(t *testing.T) {
	g := New()
	var sawCancel atomic.Bool
	g.Go("cooperative", func(ctx context.Context) {
		<-ctx.Done()
		sawCancel.Store(true)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := g.Shutdown(ctx); err != nil {
		t.Fatalf("a task that honours cancellation should let Shutdown succeed: %v", err)
	}
	if !sawCancel.Load() {
		t.Fatal("task context was not cancelled at the deadline")
	}
}

func TestShutdownReportsStragglers(t *testing.T) {
	g := New()
	block := make(chan struct{})
	defer close(block)
	g.Go("stuck", func(context.Context) { <-block })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := g.Shutdown(ctx)
	if err == nil || !strings.Contains(err.Error(), "1 background task") {
		t.Fatalf("err = %v, want a straggler count", err)
	}
	if d := time.Since(start); d > abortGrace+time.Second {
		t.Fatalf("Shutdown took %v, longer than deadline plus grace", d)
	}
}

func TestPanicIsContained(t *testing.T) {
	g := New()
	g.Go("boom", func(context.Context) { panic("boom") })
	if err := g.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := g.Running(); n != 0 {
		t.Fatalf("Running = %d after a panicking task", n)
	}
}

func TestTaskContextNotCancelledBeforeShutdown(t *testing.T) {
	g := New()
	errc := make(chan error, 1)
	g.Go("check", func(ctx context.Context) { errc <- ctx.Err() })
	if err := <-errc; err != nil {
		t.Fatalf("task context already done: %v", err)
	}
	_ = g.Shutdown(context.Background())
}
