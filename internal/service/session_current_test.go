package service

import (
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func TestMarkCurrentSession(t *testing.T) {
	famA, famB := uuid.New(), uuid.New()
	mk := func() []domain.Session {
		// Ordered by last use: another device was used most recently, which
		// is what the page used to take for "current".
		return []domain.Session{
			{ID: uuid.New(), TokenFamily: famB},
			{ID: uuid.New(), TokenFamily: famA},
			{ID: uuid.New(), TokenFamily: uuid.New()},
		}
	}
	currentOf := func(ss []domain.Session) []int {
		var out []int
		for i, s := range ss {
			if s.Current {
				out = append(out, i)
			}
		}
		return out
	}

	t.Run("by the access token's sid", func(t *testing.T) {
		ss := mk()
		MarkCurrentSession(ss, ss[1].ID, famA)
		if got := currentOf(ss); len(got) != 1 || got[0] != 1 {
			t.Fatalf("current = %v, want [1]", got)
		}
	})

	t.Run("by token family once the sid's row was rotated out", func(t *testing.T) {
		ss := mk()
		MarkCurrentSession(ss, uuid.New(), famA)
		if got := currentOf(ss); len(got) != 1 || got[0] != 1 {
			t.Fatalf("current = %v, want [1]", got)
		}
	})

	t.Run("nothing when the caller's session is unknown", func(t *testing.T) {
		ss := mk()
		ss[0].Current = true
		MarkCurrentSession(ss, uuid.Nil, uuid.Nil)
		if got := currentOf(ss); len(got) != 0 {
			t.Fatalf("current = %v, want none", got)
		}
	})
}

func TestIsCurrentSession(t *testing.T) {
	sess := &domain.Session{ID: uuid.New(), TokenFamily: uuid.New()}
	if !IsCurrentSession(sess, sess.ID, uuid.Nil) || !IsCurrentSession(sess, uuid.New(), sess.TokenFamily) {
		t.Fatal("same id or same family is the current session")
	}
	if IsCurrentSession(sess, uuid.New(), uuid.New()) || IsCurrentSession(sess, uuid.Nil, uuid.Nil) || IsCurrentSession(nil, sess.ID, sess.TokenFamily) {
		t.Fatal("another session is not current")
	}
}
