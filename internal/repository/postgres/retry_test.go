package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func stubRetrySleep(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	orig := retrySleep
	retrySleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	t.Cleanup(func() { retrySleep = orig })
	return &waits
}

func pgErr(code string) error {
	return fmt.Errorf("exec: %w", &pgconn.PgError{Code: code, Message: "conflict"})
}

func TestRetryPolicy_RetriesDeadlockAndSerializationFailures(t *testing.T) {
	for _, code := range []string{"40P01", "40001"} {
		t.Run(code, func(t *testing.T) {
			waits := stubRetrySleep(t)
			p := RetryPolicy{Attempts: 4, BaseDelay: 10 * time.Millisecond, MaxDelay: 25 * time.Millisecond}
			runs := 0
			err := p.Do(context.Background(), func(context.Context) error {
				runs++
				if runs < 3 {
					return pgErr(code)
				}
				return nil
			})
			if err != nil || runs != 3 {
				t.Fatalf("err=%v runs=%d, want success on the third run", err, runs)
			}
			if len(*waits) != 2 {
				t.Fatalf("waited %d times, want 2", len(*waits))
			}
			// Jittered in [d/2, d) with d doubling from BaseDelay.
			for i, d := range []time.Duration{10 * time.Millisecond, 20 * time.Millisecond} {
				if w := (*waits)[i]; w < d/2 || w >= d {
					t.Fatalf("wait %d = %s, want in [%s, %s)", i, w, d/2, d)
				}
			}
		})
	}
}

func TestRetryPolicy_GivesUpAfterAttempts(t *testing.T) {
	waits := stubRetrySleep(t)
	p := RetryPolicy{Attempts: 3, BaseDelay: 10 * time.Millisecond, MaxDelay: 15 * time.Millisecond}
	runs := 0
	err := p.Do(context.Background(), func(context.Context) error {
		runs++
		return pgErr("40P01")
	})
	if runs != 3 || len(*waits) != 2 {
		t.Fatalf("runs=%d waits=%d, want 3 and 2", runs, len(*waits))
	}
	if !IsRetryableConflict(err) {
		t.Fatalf("final error %v no longer reports the conflict", err)
	}
	for _, w := range *waits {
		if w >= 15*time.Millisecond {
			t.Fatalf("wait %s exceeds MaxDelay", w)
		}
	}
}

func TestRetryPolicy_DoesNotRetryOtherErrors(t *testing.T) {
	waits := stubRetrySleep(t)
	for _, want := range []error{errors.New("boom"), pgErr("23505"), pgErr("40P02"), context.Canceled} {
		runs := 0
		err := DefaultRetryPolicy.Do(context.Background(), func(context.Context) error {
			runs++
			return want
		})
		if !errors.Is(err, want) || runs != 1 {
			t.Fatalf("%v: err=%v runs=%d, want one run", want, err, runs)
		}
	}
	if len(*waits) != 0 {
		t.Fatalf("waited %d times", len(*waits))
	}
}

func TestRetryPolicy_StopsWhenContextEnds(t *testing.T) {
	orig := retrySleep
	t.Cleanup(func() { retrySleep = orig })
	retrySleep = func(context.Context, time.Duration) error { return context.Canceled }
	runs := 0
	err := DefaultRetryPolicy.Do(context.Background(), func(context.Context) error {
		runs++
		return pgErr("40001")
	})
	if runs != 1 || !errors.Is(err, context.Canceled) || !IsRetryableConflict(err) {
		t.Fatalf("runs=%d err=%v", runs, err)
	}
}

// InTx re-runs the whole transaction: every attempt begins a new one, and
// the failed one is rolled back, never continued.
func TestInTx_RetriesWholeTransaction(t *testing.T) {
	stubRetrySleep(t)
	pool := testPool(t)
	ctx := context.Background()
	runs := 0
	err := InTx(ctx, pool, func(tx pgx.Tx) error {
		runs++
		var fresh bool
		if err := tx.QueryRow(ctx, `SELECT pg_current_xact_id_if_assigned() IS NULL`).Scan(&fresh); err != nil {
			return err
		}
		if !fresh {
			t.Fatal("attempt continued a transaction that already did work")
		}
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE retry_probe (n int) ON COMMIT DROP`); err != nil {
			return err
		}
		if runs < 3 {
			return pgErr("40P01")
		}
		return nil
	})
	if err != nil || runs != 3 {
		t.Fatalf("err=%v runs=%d", err, runs)
	}
}
