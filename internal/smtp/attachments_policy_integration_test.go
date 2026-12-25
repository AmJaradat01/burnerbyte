package smtp

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// Ingest applies the team's attachments_enabled through the same resolver
// smtpd is built with: a team that turned attachments off stores the email
// without them, and the assignment (this team on this domain) still beats
// the team.
func TestIntegration_TeamAttachmentsPolicyAppliesAtIngest(t *testing.T) {
	rig := newDeliveryRig(t)
	pool := rig.pool
	rig.handler.settingsChecker = service.NewSettingsResolver(postgres.NewDomainAssignmentRepo(pool),
		postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool),
		config.DefaultsConfig{AttachmentsEnabled: true, MaxAttachmentSizeMB: 10})

	addrs, ids := seedInboxes(t, pool, 2)
	var team, asg uuid.UUID
	if err := pool.QueryRow(context.Background(),
		`SELECT a.team_id, a.id FROM inboxes i JOIN domain_assignments a ON a.id = i.domain_assignment_id WHERE i.id = $1`,
		ids[0]).Scan(&team, &asg); err != nil {
		t.Fatal(err)
	}
	mustExecT(t, pool, `UPDATE teams SET settings = '{"attachments_enabled":"disabled"}'::jsonb WHERE id = $1`, team)
	mustExecT(t, pool, `UPDATE domains SET settings = '{"attachments_enabled":"enabled"}'::jsonb
		WHERE id = (SELECT domain_id FROM domain_assignments WHERE id = $1)`, asg)

	deliver := func(addr, key string) {
		t.Helper()
		err := rig.handler.Process(context.Background(), &InboundEmail{
			From: "a@sender.test", To: addr, Subject: "s", BodyText: "b", Headers: map[string]string{},
			SizeBytes: 10, ReceivedAt: time.Now(), DeliveryKey: key,
			Attachments: []InboundAttachment{{Filename: "a.txt", ContentType: "text/plain", Data: []byte("a")}},
		})
		if err != nil {
			t.Fatalf("deliver to %s: %v", addr, err)
		}
	}
	attachments := func(inbox uuid.UUID) int {
		t.Helper()
		return countT(t, pool, `SELECT COUNT(*) FROM attachments a JOIN emails e ON e.id = a.email_id WHERE e.inbox_id = $1`, inbox)
	}

	deliver(addrs[0], "1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a")
	if n := countT(t, pool, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, ids[0]); n != 1 {
		t.Fatalf("%d emails stored, want 1", n)
	}
	if n := attachments(ids[0]); n != 0 {
		t.Fatalf("team disabled attachments, but %d were stored", n)
	}

	mustExecT(t, pool, `UPDATE domain_assignments SET settings = '{"attachments_enabled":"enabled"}'::jsonb WHERE id = $1`, asg)
	deliver(addrs[1], "2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b")
	if n := attachments(ids[1]); n != 1 {
		t.Fatalf("assignment enabled attachments, but %d were stored, want 1", n)
	}
}
