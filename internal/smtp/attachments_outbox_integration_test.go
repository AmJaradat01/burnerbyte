package smtp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// smtpd stores a received email's attachments on the active storage
// provider, which need not be the bootstrap one, and writes the email, its
// attachment rows (naming that provider) and its outbox event, notification
// and analytics counts in one transaction: every row carries the same
// transaction id.
func TestIntegration_AttachmentsOnActiveProviderCommitWithOutbox(t *testing.T) {
	rig := newDeliveryRig(t)
	ctx := context.Background()

	// A second provider, made the active one for this handler. The
	// bootstrap provider stays registered but takes no new files.
	var pid uuid.UUID
	if err := rig.pool.QueryRow(ctx, `INSERT INTO storage_providers (kind, name, config) VALUES ('local', $1, '{}') RETURNING id`,
		"smtpd active "+uuid.NewString()[:8]).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	activeDir := t.TempDir()
	active, err := storage.NewLocal(filepath.Join(activeDir, testBucket))
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := storage.NewLocal(filepath.Join(rig.storDir, testBucket))
	if err != nil {
		t.Fatal(err)
	}
	reg := storage.NewManager(nil, nil)
	reg.Register(postgres.BootstrapStorageProviderID, bootstrap, false)
	reg.Register(pid, active, true)
	rig.handler.attachmentStorer = service.NewAttachmentService(postgres.NewAttachmentRepo(rig.pool), postgres.NewEmailRepo(rig.pool),
		postgres.NewInboxRepo(rig.pool), reg, 10, time.Minute)

	addrs, ids := seedInboxes(t, rig.pool, 1)
	t.Cleanup(func() {
		_, _ = rig.pool.Exec(ctx, `DELETE FROM event_outbox WHERE aggregate_id IN (SELECT id FROM emails WHERE inbox_id = $1)`, ids[0])
		_, _ = rig.pool.Exec(ctx, `DELETE FROM attachments WHERE email_id IN (SELECT id FROM emails WHERE inbox_id = $1)`, ids[0])
		_, _ = rig.pool.Exec(ctx, `DELETE FROM emails WHERE inbox_id = $1`, ids[0])
		_, _ = rig.pool.Exec(ctx, `DELETE FROM storage_providers WHERE id = $1`, pid)
	})

	sp, err := OpenSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The rows' transaction ids are read right after the commit, before the
	// outbox row is marked done (an UPDATE, which gives it a new one).
	var emailID uuid.UUID
	var emailXmin string
	sideXmin := map[string]string{}
	rig.handler.afterEmailCommit = func() error {
		if err := rig.pool.QueryRow(ctx, `SELECT id, xmin::text FROM emails WHERE inbox_id = $1`, ids[0]).Scan(&emailID, &emailXmin); err != nil {
			return err
		}
		for _, c := range []struct {
			what, q string
			arg     uuid.UUID
		}{
			{"outbox event", `SELECT xmin::text FROM event_outbox WHERE aggregate_id = $1`, emailID},
			{"notification", `SELECT xmin::text FROM notifications WHERE inbox_id = $1`, ids[0]},
			{"count delta", `SELECT xmin::text FROM email_count_deltas
			  WHERE org_id = (SELECT d.org_id FROM inboxes i JOIN domains d ON d.id = i.domain_id WHERE i.id = $1)`, ids[0]},
		} {
			var xmin string
			if err := rig.pool.QueryRow(ctx, c.q, c.arg).Scan(&xmin); err != nil {
				return fmt.Errorf("%s: %w", c.what, err)
			}
			sideXmin[c.what] = xmin
		}
		return nil
	}
	s := newServer(configForTest(), LimitsFromConfig(configForTest()), rig.handler, sp)
	if _, err := s.Accept("a@sender.test", addrs, messageWithAttachments(), "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
	s.processJob(0, <-s.queue)
	if emailXmin == "" || len(sideXmin) != 3 {
		t.Fatalf("the rows were not all there right after the commit: email %q, others %v", emailXmin, sideXmin)
	}

	// Every attachment row names the active provider, and its object is
	// there, not on the bootstrap provider.
	rows, err := rig.pool.Query(ctx, `SELECT provider_id, storage_key, xmin::text FROM attachments WHERE email_id = $1`, emailID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var prov uuid.UUID
		var key, xmin string
		if err := rows.Scan(&prov, &key, &xmin); err != nil {
			t.Fatal(err)
		}
		n++
		if prov != pid {
			t.Errorf("attachment %s stored on provider %s, want the active %s", key, prov, pid)
		}
		if xmin != emailXmin {
			t.Errorf("attachment %s committed in transaction %s, the email in %s", key, xmin, emailXmin)
		}
		if _, err := active.Stat(ctx, key); err != nil {
			t.Errorf("attachment %s is not on the active provider: %v", key, err)
		}
		if _, err := bootstrap.Stat(ctx, key); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("attachment %s on the bootstrap provider too (stat: %v)", key, err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(testAttachments) {
		t.Fatalf("%d attachment rows, want %d", n, len(testAttachments))
	}

	// The outbox event, the notification and the counts committed with them.
	for what, xmin := range sideXmin {
		if xmin != emailXmin {
			t.Errorf("%s committed in transaction %s, the email in %s", what, xmin, emailXmin)
		}
	}
}
