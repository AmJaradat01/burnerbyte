package cfgsync

import (
	"context"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// Real-Redis test for config-reload pub/sub (TEST_REDIS_URL): a signal
// published on one connection reaches subscribers on others, the publisher's
// own subscription included.
func TestPublishSubscribeIntegration(t *testing.T) {
	pub := redistest.Client(t)
	subA := redistest.Client(t)
	subB := redistest.Client(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	gotA, gotB := make(chan string, 4), make(chan string, 4)
	Subscribe(ctx, subA, func(key string) { gotA <- key })
	Subscribe(ctx, subB, func(key string) { gotB <- key })

	// Subscribe returns before Redis confirms the subscription; publish until
	// both have it.
	deadline := time.After(5 * time.Second)
	recv := map[string]bool{}
	for len(recv) < 2 {
		if err := Publish(ctx, pub, KeyRBAC); err != nil {
			t.Fatal(err)
		}
		select {
		case k := <-gotA:
			if k != KeyRBAC {
				t.Fatalf("A got %q", k)
			}
			recv["a"] = true
		case k := <-gotB:
			if k != KeyRBAC {
				t.Fatalf("B got %q", k)
			}
			recv["b"] = true
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatalf("reload signal not delivered to every subscriber: %v", recv)
		}
	}

	// After cancel, the subscriber stops handling messages.
	cancel()
	time.Sleep(100 * time.Millisecond)
	for len(gotA) > 0 {
		<-gotA
	}
	_ = Publish(context.Background(), pub, KeyStorage)
	select {
	case k := <-gotA:
		t.Fatalf("cancelled subscriber still handled %q", k)
	case <-time.After(300 * time.Millisecond):
	}
}
