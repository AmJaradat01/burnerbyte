package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRefreshGraceStore_RoundTripAndIsolation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	s := NewRefreshGraceStore(rdb)
	ctx := context.Background()

	if err := s.Put(ctx, "old-token", "new-token", 20*time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "old-token")
	if err != nil || got != "new-token" {
		t.Fatalf("Get = %q, %v", got, err)
	}

	// The stored value must not reveal the successor to someone reading Redis.
	for _, k := range mr.Keys() {
		v, _ := mr.Get(k)
		if strings.Contains(v, "new-token") {
			t.Fatalf("successor stored in clear under %s", k)
		}
		if strings.Contains(k, "old-token") {
			t.Fatalf("presented token used verbatim in key %s", k)
		}
	}

	if _, err := s.Get(ctx, "other-token"); err == nil {
		t.Fatal("a different token must not find a successor")
	}

	mr.FastForward(21 * time.Second)
	if _, err := s.Get(ctx, "old-token"); err == nil {
		t.Fatal("successor must expire with the grace window")
	}
}

func TestRefreshGraceStore_ZeroTTLStoresNothing(t *testing.T) {
	mr := miniredis.RunT(t)
	s := NewRefreshGraceStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	if err := s.Put(context.Background(), "a", "b", 0); err != nil {
		t.Fatal(err)
	}
	if len(mr.Keys()) != 0 {
		t.Fatal("grace disabled must store nothing")
	}
}
