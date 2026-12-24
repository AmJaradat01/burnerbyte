package service

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// The email list validates its filter before touching the inbox, and the
// permission check still applies to every filtered read.
func TestIntegration_EmailList_FilterValidation(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)
	now := time.Now()
	earlier := now.Add(-time.Hour)

	bad := []domain.EmailFilter{
		{Query: strings.Repeat("a", domain.MaxEmailQueryRunes+1)},
		{Query: "a\x00b"},
		{Sort: "random"},
		{ReceivedFrom: &now, ReceivedBefore: &earlier},
		{ReceivedFrom: &now, ReceivedBefore: &now},
	}
	for _, flt := range bad {
		if _, _, err := f.emailSvc.List(ctx, f.inboxA, f.user, flt, 1, 20); err == nil {
			t.Errorf("filter %+v accepted", flt)
		}
	}
	// 200 Arabic letters are 200 characters, not 400 bytes: accepted.
	if _, _, err := f.emailSvc.List(ctx, f.inboxA, f.user, domain.EmailFilter{Query: strings.Repeat("ب", domain.MaxEmailQueryRunes)}, 1, 20); err != nil {
		t.Fatalf("200 Arabic characters: %v", err)
	}
	// Surrounding whitespace is ignored.
	list, total, err := f.emailSvc.List(ctx, f.inboxA, f.user, domain.EmailFilter{Query: "  subject 1  "}, 1, 20)
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("trimmed query: %d %v", total, err)
	}
	// Someone else's inbox stays not found whatever the filter.
	if _, _, err := f.emailSvc.List(ctx, f.inboxOther, f.user, domain.EmailFilter{Query: "subject"}, 1, 20); !isNotFound(err) {
		t.Fatalf("other's inbox: %v", err)
	}
}

func isNotFound(err error) bool { return err != nil && strings.Contains(err.Error(), "not found") }

// The inbox list's team and domain filters cannot widen what the caller may
// list: a team whose role withholds team.inboxes.view stays hidden even when
// named, and bad filter values are refused.
func TestIntegration_ListMine_Filters(t *testing.T) {
	pool := svcTestPool(t)
	f := newBulkFixture(t, pool)
	ctx := asUser(f.user)

	all, total, err := f.inboxSvc.ListMine(ctx, f.user, domain.InboxFilter{}, 1, 20)
	if err != nil || total != 2 {
		t.Fatalf("all: %d %v", total, err)
	}
	for _, ib := range all {
		if ib.EmailCount == 0 || ib.LastEmailAt == nil || ib.TeamID == uuid.Nil {
			t.Fatalf("row lacks counts or team: %+v", ib)
		}
	}
	_, total, _ = f.inboxSvc.ListMine(ctx, f.user, domain.InboxFilter{TeamID: &f.teamB}, 1, 20)
	if total != 1 {
		t.Fatalf("team B: %d", total)
	}
	_, total, _ = f.inboxSvc.ListMine(ctx, f.user, domain.InboxFilter{DomainID: &f.domainA, HasUnread: true}, 1, 20)
	if total != 1 {
		t.Fatalf("domain A unread: %d", total)
	}

	// Without view in team B, naming it lists nothing.
	noView := seedCustomTeamRole(t, pool, "team.domains.view")
	mustExec(t, pool, `UPDATE team_memberships SET role = $1 WHERE team_id = $2 AND user_id = $3`, noView, f.teamB, f.user)
	checker, _ := dbChecker(pool)
	f.inboxSvc.SetTeamPermissionChecker(checker)
	_, total, err = f.inboxSvc.ListMine(ctx, f.user, domain.InboxFilter{TeamID: &f.teamB}, 1, 20)
	if err != nil || total != 0 {
		t.Fatalf("team B without view: %d %v", total, err)
	}

	for _, flt := range []domain.InboxFilter{{Status: "deleted"}, {Sort: "name"}, {Search: strings.Repeat("x", 201)}} {
		if _, _, err := f.inboxSvc.ListMine(ctx, f.user, flt, 1, 20); err == nil {
			t.Errorf("filter %+v accepted", flt)
		}
	}
}
