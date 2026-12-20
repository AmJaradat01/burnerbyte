// Package bgtask tracks work a request starts but does not wait for — mail
// sends, webhook deliveries, DNS checks — so that shutdown can let it finish
// instead of exiting under it.
//
// Before this package such work ran in bare goroutines. On SIGTERM the process
// returned from main as soon as the HTTP server drained, closing the database
// pool and Redis client underneath anything still running: an invite email
// could be dropped after its row was committed, and a webhook delivery could
// lose its log entry or its failure count.
package bgtask

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// abortGrace is how long Shutdown waits, after its deadline, for tasks to
// notice that their context was cancelled and return.
const abortGrace = 2 * time.Second

// Group runs and tracks background tasks. The zero value is not usable; call
// New.
type Group struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	running int
	idle    chan struct{} // closed whenever running drops to 0
}

// New returns an empty Group.
func New() *Group {
	ctx, cancel := context.WithCancel(context.Background())
	idle := make(chan struct{})
	close(idle)
	return &Group{ctx: ctx, cancel: cancel, idle: idle}
}

// Go runs fn in a new goroutine and tracks it until it returns. fn receives a
// context that is not tied to any request and is cancelled only when Shutdown
// gives up waiting, so a task should pass it to the I/O it performs and treat
// its cancellation as "stop now". A panic in fn is logged with its stack and
// does not crash the process. name labels the task in logs.
func (g *Group) Go(name string, fn func(ctx context.Context)) {
	g.mu.Lock()
	if g.running == 0 {
		g.idle = make(chan struct{})
	}
	g.running++
	g.mu.Unlock()

	go func() {
		defer g.done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("background task panicked", "task", name, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		fn(g.ctx)
	}()
}

func (g *Group) done() {
	g.mu.Lock()
	g.running--
	if g.running == 0 {
		close(g.idle)
	}
	g.mu.Unlock()
}

// Running reports how many tasks have not returned yet.
func (g *Group) Running() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.running
}

// Shutdown waits for every task, including ones started while it waits, to
// return. If ctx ends first, it cancels the tasks' context, waits a short grace
// period for them to stop, and returns an error naming how many were still
// running. Tasks started after Shutdown returns still run, with a cancelled
// context.
func (g *Group) Shutdown(ctx context.Context) error {
	if g.wait(ctx.Done()) {
		return nil
	}
	g.cancel()
	graceCtx, cancel := context.WithTimeout(context.Background(), abortGrace)
	defer cancel()
	if g.wait(graceCtx.Done()) {
		return nil
	}
	return fmt.Errorf("bgtask: %d background task(s) still running at shutdown", g.Running())
}

// wait blocks until no task is running or stop fires, re-checking after each
// idle signal because a new task may have started in between.
func (g *Group) wait(stop <-chan struct{}) bool {
	for {
		g.mu.Lock()
		if g.running == 0 {
			g.mu.Unlock()
			return true
		}
		idle := g.idle
		g.mu.Unlock()
		select {
		case <-idle:
		case <-stop:
			return g.Running() == 0
		}
	}
}

// Default is the process-wide group used by the package-level helpers.
var Default = New()

// Go runs fn on the Default group.
func Go(name string, fn func(ctx context.Context)) { Default.Go(name, fn) }

// Shutdown waits for the Default group.
func Shutdown(ctx context.Context) error { return Default.Shutdown(ctx) }
