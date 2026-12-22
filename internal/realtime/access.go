package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

// ChannelAccess carries auth.AccessChange announcements between API
// instances, so a revocation made on one replica closes the sockets held by
// every replica.
const ChannelAccess = "bb:access"

// allSpread is how widely the re-checks set off by a change that selects
// every socket (a role's permissions were edited) are spread out, so they do
// not all reach the database in the same instant.
const allSpread = 2 * time.Second

// SocketSubject is what a live socket was admitted as and what it streams:
// the account, the sign-in (token family) or API key it authenticated with,
// and, for an inbox stream, the inbox and the team and organization holding
// it. Zero fields are unknown or not applicable.
type SocketSubject struct {
	UserID   uuid.UUID
	Family   uuid.UUID
	APIKeyID uuid.UUID
	InboxID  uuid.UUID
	TeamID   uuid.UUID
	OrgID    uuid.UUID
}

// Matches reports whether the change selects this socket.
func (s SocketSubject) Matches(c auth.AccessChange) bool {
	eq := func(a, b uuid.UUID) bool { return a != uuid.Nil && a == b }
	return c.All ||
		eq(c.UserID, s.UserID) || eq(c.Family, s.Family) || eq(c.APIKeyID, s.APIKeyID) ||
		eq(c.InboxID, s.InboxID) || eq(c.TeamID, s.TeamID) || eq(c.OrgID, s.OrgID)
}

type accessWatch struct {
	subject SocketSubject
	kick    chan struct{}
}

// AccessRegistry tracks this instance's live sockets and wakes the ones an
// AccessChange selects, so they re-validate at once.
type AccessRegistry struct {
	mu      sync.Mutex
	watches map[*accessWatch]struct{}
}

// NewAccessRegistry returns an empty registry.
func NewAccessRegistry() *AccessRegistry {
	return &AccessRegistry{watches: make(map[*accessWatch]struct{})}
}

// Watch registers a socket. The returned channel receives a value whenever a
// change selects the socket (several changes before the socket gets to it
// coalesce into one); stop removes the registration.
func (r *AccessRegistry) Watch(s SocketSubject) (kick <-chan struct{}, stop func()) {
	w := &accessWatch{subject: s, kick: make(chan struct{}, 1)}
	r.mu.Lock()
	r.watches[w] = struct{}{}
	r.mu.Unlock()
	var once sync.Once
	return w.kick, func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.watches, w)
			r.mu.Unlock()
		})
	}
}

// Len returns the number of registered sockets.
func (r *AccessRegistry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.watches)
}

// Count returns how many registered sockets the change selects.
func (r *AccessRegistry) Count(c auth.AccessChange) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for w := range r.watches {
		if w.subject.Matches(c) {
			n++
		}
	}
	return n
}

// Notify wakes every socket the change selects. It never blocks.
func (r *AccessRegistry) Notify(c auth.AccessChange) {
	if c.IsZero() {
		return
	}
	r.mu.Lock()
	var hit []*accessWatch
	for w := range r.watches {
		if w.subject.Matches(c) {
			hit = append(hit, w)
		}
	}
	r.mu.Unlock()
	for _, w := range hit {
		if c.All {
			time.AfterFunc(time.Duration(rand.Int64N(int64(allSpread))), func() { poke(w.kick) })
			continue
		}
		poke(w.kick)
	}
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // a wake-up is already pending
	}
}

// accessMessage is the wire form on ChannelAccess. Origin lets an instance
// skip its own announcements, which it has already applied locally.
type accessMessage struct {
	Origin uuid.UUID         `json:"origin"`
	Change auth.AccessChange `json:"change"`
}

// AccessPublisher announces access changes: to this instance's registry
// directly, and to every other instance over Redis. It satisfies
// auth.AccessNotifier.
type AccessPublisher struct {
	rdb      *redis.Client
	registry *AccessRegistry
	origin   uuid.UUID
}

// NewAccessPublisher returns a publisher for the registry. rdb may be nil (a
// single instance without Redis): changes then reach the local registry only.
func NewAccessPublisher(rdb *redis.Client, registry *AccessRegistry) *AccessPublisher {
	return &AccessPublisher{rdb: rdb, registry: registry, origin: uuid.New()}
}

// AccessChanged applies the change locally and publishes it to the other
// instances. A failure to publish is logged: the other instances' sockets
// still close at their next periodic re-validation.
func (p *AccessPublisher) AccessChanged(ctx context.Context, c auth.AccessChange) {
	if c.IsZero() {
		return
	}
	if p.registry != nil {
		p.registry.Notify(c)
	}
	if p.rdb == nil {
		return
	}
	data, err := json.Marshal(accessMessage{Origin: p.origin, Change: c})
	if err != nil {
		slog.Error("access change: marshal failed", "error", err)
		return
	}
	// The revocation itself has already happened; announcing it must not
	// fail or stall the request that made it.
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := p.rdb.Publish(pubCtx, ChannelAccess, data).Err(); err != nil {
		slog.Error("access change: publish failed", "error", err)
	}
}

// Subscribe applies the changes other instances publish to this instance's
// registry until ctx is cancelled.
func (p *AccessPublisher) Subscribe(ctx context.Context) {
	if p.rdb == nil || p.registry == nil {
		return
	}
	sub := p.rdb.Subscribe(ctx, ChannelAccess)
	ch := sub.Channel()
	go func() {
		defer func() { _ = sub.Close() }()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var m accessMessage
				if err := json.Unmarshal([]byte(msg.Payload), &m); err != nil {
					slog.Error("access change: unmarshal failed", "error", err)
					continue
				}
				if m.Origin == p.origin {
					continue
				}
				p.registry.Notify(m.Change)
			}
		}
	}()
}
