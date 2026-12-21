package postgres

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// A saved notification keeps the inbox it is about, and the list returns it
// (as inbox_id), so the client can open the inbox from it.
func TestIntegration_NotificationKeepsInboxID(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewNotificationRepo(pool)
	orgID := seedOrg(t, pool)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed exec: %v", err)
		}
	}
	userID := uuid.New()
	exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,true)`,
		userID, "ntf-"+userID.String()[:8]+"@corp.com", "U")
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })
	teamID := uuid.New()
	exec(`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,$3,$4,'{}'::jsonb)`,
		teamID, orgID, "T", "t-"+teamID.String()[:8])
	domainID := uuid.New()
	exec(`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`,
		domainID, orgID, "ntf-"+domainID.String()[:8]+".com")
	daID := uuid.New()
	exec(`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`,
		daID, teamID, domainID)
	inboxID := uuid.New()
	addr := "n-" + inboxID.String()[:8]
	exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	      VALUES ($1,$2,$3,$4,$5,$6,true, NOW() + interval '1 hour')`,
		inboxID, daID, domainID, userID, addr, addr+"@example.com")

	if err := repo.Create(ctx, userID, "email.received", "New email received", "From: a@b.c — Hi", &inboxID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, userID, "system", "Without inbox", "", nil); err != nil {
		t.Fatal(err)
	}

	list, err := repo.ListByUser(ctx, userID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d notifications, want 2", len(list))
	}
	byType := map[string]Notification{}
	for _, n := range list {
		byType[n.Type] = n
	}
	withInbox := byType["email.received"]
	if withInbox.InboxID == nil || *withInbox.InboxID != inboxID {
		t.Fatalf("inbox_id = %v, want %s", withInbox.InboxID, inboxID)
	}
	if byType["system"].InboxID != nil {
		t.Fatalf("a notification without an inbox must have none, got %v", byType["system"].InboxID)
	}

	raw, err := json.Marshal(withInbox)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	_ = json.Unmarshal(raw, &wire)
	if wire["inbox_id"] != inboxID.String() {
		t.Fatalf("JSON inbox_id = %v, want %s", wire["inbox_id"], inboxID)
	}
}
