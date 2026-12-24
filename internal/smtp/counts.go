package smtp

import (
	"context"
	"log/slog"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// foldBatch is how many recorded email counts one fold statement applies.
const foldBatch = 1000

// foldDelay is how long the folder waits after an email is stored before
// folding, so the emails stored meanwhile are folded in the same statement.
// The analytics views lag the mail by about this much.
const foldDelay = 250 * time.Millisecond

// kickCountFolder wakes the count folder after an email's counts were
// committed. It never blocks: a folder that is already due to run picks up
// this email's counts too.
func (h *Handler) kickCountFolder() {
	select {
	case h.countKick <- struct{}{}:
	default:
	}
}

// RunCountFolder applies stored emails' analytics counts (recorded in each
// email's transaction, see postgres.CounterRepo.QueueEmailReceived) to the
// counters and rollups until ctx is done: shortly after each commit
// (foldDelay), batching the emails stored meanwhile, and every interval, which picks up counts a
// crash left behind. Folding outside the email's transaction keeps the
// shared counter rows from serializing the mail stored for one organization.
func (h *Handler) RunCountFolder(ctx context.Context, counters *postgres.CounterRepo, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.countKick:
			// Let the emails stored in the next moment join this fold: one
			// statement then applies many, instead of one per email.
			select {
			case <-ctx.Done():
				return
			case <-time.After(foldDelay):
			}
		case <-ticker.C:
		}
		for {
			n, err := counters.FoldEmailCounts(ctx, foldBatch)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("smtp: failed to apply email counts; retrying on the next run", "error", err)
				}
				break
			}
			if n < foldBatch {
				break
			}
		}
	}
}
