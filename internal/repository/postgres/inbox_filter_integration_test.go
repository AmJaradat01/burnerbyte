package postgres

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Every combination of the inbox list's status, domain, team, unread and
// address filters, in every sort order, returns exactly the inboxes an
// in-memory model selects, in the model's order, and paging through any of
// them visits each inbox once.
func TestIntegration_InboxFilter_AllCombinations(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewInboxRepo(pool)
	orgID := seedOrg(t, pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	userID, otherUser := uuid.New(), uuid.New()
	for _, u := range []uuid.UUID{userID, otherUser} {
		exec(`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, u, "f-"+u.String()[:8]+"@corp.com")
	}
	type place struct{ team, domain, assignment uuid.UUID }
	var places []place
	for range 2 {
		p := place{uuid.New(), uuid.New(), uuid.New()}
		exec(`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, p.team, orgID, "t-"+p.team.String()[:8])
		exec(`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`, p.domain, orgID, "f-"+p.domain.String()[:8]+".com")
		exec(`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, p.assignment, p.team, p.domain)
		places = append(places, p)
	}

	type model struct {
		id        uuid.UUID
		place     int
		addr      string
		active    bool // is_active column
		expires   time.Time
		created   time.Time
		unread    bool
		lastEmail *time.Time
	}
	now := time.Now()
	uniq := userID.String()[:6]
	var inboxes []model
	// Inboxes past their expiry are inserted live and expired under a held
	// lock once inserted (expireInboxesHeld), so the expired-inbox cleanup
	// other packages run against the same database cannot delete them.
	pastExpiry := map[uuid.UUID]time.Time{}
	kinds := []struct {
		active bool
		ttl    time.Duration
	}{
		{true, 2 * time.Hour},     // active
		{true, 5 * time.Minute},   // expiring soon
		{true, -time.Minute},      // expired by time
		{false, time.Hour},        // deactivated
		{true, 30 * time.Minute},  // active
		{true, 9 * time.Minute},   // expiring soon
		{true, 11 * time.Minute},  // active, just outside the window
		{false, -2 * time.Minute}, // deactivated and past expiry
	}
	for p := range places {
		for k, kind := range kinds {
			m := model{id: uuid.New(), place: p, active: kind.active, expires: now.Add(kind.ttl),
				created: now.Add(-time.Duration(p*len(kinds)+k+1) * time.Minute)}
			m.addr = fmt.Sprintf("%s-%d-%d", uniq, p, k)
			if k%3 == 0 {
				m.addr = fmt.Sprintf("%s-zz%d-%d", uniq, p, k)
			}
			insertExpiry := m.expires
			if !m.expires.After(now) {
				pastExpiry[m.id] = m.expires
				insertExpiry = now.Add(time.Hour)
			}
			exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at, created_at)
			      VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
				m.id, places[p].assignment, places[p].domain, userID, m.addr, m.addr+"@f.example", m.active, insertExpiry, m.created)
			// Mail: none for k%4==0, read only for k%4==1, unread for the rest.
			if k%4 != 0 {
				last := now.Add(-time.Duration((k*7+p*3)%11+1) * time.Minute)
				m.lastEmail = &last
				m.unread = k%4 != 1
				exec(`INSERT INTO emails (id, inbox_id, from_address, to_address, is_read, received_at, expires_at)
				      VALUES ($1,$2,'a@b.c','x',TRUE,$3,$4)`, uuid.New(), m.id, last.Add(-time.Minute), now.Add(time.Hour))
				exec(`INSERT INTO emails (id, inbox_id, from_address, to_address, is_read, received_at, expires_at)
				      VALUES ($1,$2,'a@b.c','x',$3,$4,$5)`, uuid.New(), m.id, !m.unread, last, now.Add(time.Hour))
			}
			inboxes = append(inboxes, m)
		}
	}
	if len(pastExpiry) != 4 {
		t.Fatalf("seeded %d inboxes past expiry, want 4", len(pastExpiry))
	}
	expireInboxesHeld(t, pool, pastExpiry)
	// Another user's inbox on the same domain never shows up.
	exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
	      VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`, uuid.New(), places[0].assignment, places[0].domain, otherUser,
		uniq+"-zz-other", uniq+"-zz-other@f.example", now.Add(time.Hour))

	live := func(m model) bool { return m.active && m.expires.After(now) }
	statusOK := map[string]func(model) bool{
		domain.InboxStatusActive:   live,
		domain.InboxStatusExpiring: func(m model) bool { return live(m) && m.expires.Before(now.Add(domain.InboxExpiringSoon)) },
		domain.InboxStatusExpired:  func(m model) bool { return !live(m) },
		domain.InboxStatusAll:      func(model) bool { return true },
	}
	idAsc := func(a, b model) int { return bytes.Compare(a.id[:], b.id[:]) }
	idDesc := func(a, b model) int { return bytes.Compare(b.id[:], a.id[:]) }
	sorts := map[string]func(a, b model) int{
		domain.InboxSortCreatedDesc: func(a, b model) int { return cmp.Or(b.created.Compare(a.created), idDesc(a, b)) },
		domain.InboxSortCreatedAsc:  func(a, b model) int { return cmp.Or(a.created.Compare(b.created), idAsc(a, b)) },
		domain.InboxSortExpiresAsc:  func(a, b model) int { return cmp.Or(a.expires.Compare(b.expires), idAsc(a, b)) },
		domain.InboxSortExpiresDesc: func(a, b model) int { return cmp.Or(b.expires.Compare(a.expires), idDesc(a, b)) },
		domain.InboxSortLastMailDesc: func(a, b model) int {
			return cmp.Or(lastCmp(a.lastEmail, b.lastEmail, true), b.created.Compare(a.created), idDesc(a, b))
		},
		domain.InboxSortLastMailAsc: func(a, b model) int {
			return cmp.Or(lastCmp(a.lastEmail, b.lastEmail, false), b.created.Compare(a.created), idDesc(a, b))
		},
	}

	combos := 0
	for status, keep := range statusOK {
		for _, dom := range []int{-1, 0} {
			for _, team := range []int{-1, 1} {
				for _, unread := range []bool{false, true} {
					for _, search := range []string{"", "ZZ"} {
						for sortName, order := range sorts {
							f := domain.InboxFilter{Status: status, HasUnread: unread, Search: search, Sort: sortName}
							if dom >= 0 {
								f.DomainID = &places[dom].domain
							}
							if team >= 0 {
								f.TeamID = &places[team].team
							}
							var want []model
							for _, m := range inboxes {
								if !keep(m) || (dom >= 0 && m.place != dom) || (team >= 0 && m.place != team) ||
									(unread && !m.unread) || (search != "" && !containsFold(m.addr, search)) {
									continue
								}
								want = append(want, m)
							}
							slices.SortStableFunc(want, order)
							got, total, err := repo.ListForUser(ctx, userID, nil, f, 1, 100)
							if err != nil {
								t.Fatalf("%+v: %v", f, err)
							}
							if total != len(want) || len(got) != len(want) {
								t.Errorf("status=%s dom=%d team=%d unread=%v search=%q sort=%s: got %d (total %d), want %d",
									status, dom, team, unread, search, sortName, len(got), total, len(want))
								continue
							}
							for i := range want {
								if got[i].ID != want[i].id {
									t.Errorf("status=%s sort=%s: position %d is %s, want %s", status, sortName, i, got[i].Address, want[i].addr)
									break
								}
							}
							// Paging visits the same rows in the same order.
							var paged []uuid.UUID
							for page := 1; page <= 20; page++ {
								rows, _, err := repo.ListForUser(ctx, userID, nil, f, page, 3)
								if err != nil {
									t.Fatal(err)
								}
								if len(rows) == 0 {
									break
								}
								for _, r := range rows {
									paged = append(paged, r.ID)
								}
							}
							if len(paged) != len(got) {
								t.Errorf("paging %+v visited %d rows, want %d", f, len(paged), len(got))
							}
							for i := range paged {
								if i < len(got) && paged[i] != got[i].ID {
									t.Errorf("paging %+v: row %d differs", f, i)
									break
								}
							}
							combos++
						}
					}
				}
			}
		}
	}
	if combos != 4*2*2*2*2*6 {
		t.Fatalf("ran %d combinations", combos)
	}

	// Listing carries the counts and the newest mail time.
	got, _, err := repo.ListForUser(ctx, userID, nil, domain.InboxFilter{Status: domain.InboxStatusAll, Search: inboxes[1].addr}, 1, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("lookup: %v %v", got, err)
	}
	if got[0].EmailCount != 2 || got[0].UnreadCount != 0 || got[0].LastEmailAt == nil ||
		!got[0].LastEmailAt.Truncate(time.Millisecond).Equal(inboxes[1].lastEmail.Truncate(time.Millisecond)) || got[0].TeamID != places[0].team {
		t.Fatalf("row = %+v", got[0])
	}

	// A team allowlist restricts the listing; an empty one matches nothing.
	_, total, _ := repo.ListForUser(ctx, userID, []uuid.UUID{places[1].team}, domain.InboxFilter{Status: domain.InboxStatusAll}, 1, 100)
	if total != len(kinds) {
		t.Fatalf("allowlisted team: %d inboxes, want %d", total, len(kinds))
	}
	_, total, _ = repo.ListForUser(ctx, userID, []uuid.UUID{}, domain.InboxFilter{Status: domain.InboxStatusAll}, 1, 100)
	if total != 0 {
		t.Fatalf("empty allowlist: %d inboxes", total)
	}
	// LIKE wildcards in the address search are literal.
	_, total, _ = repo.ListForUser(ctx, userID, nil, domain.InboxFilter{Status: domain.InboxStatusAll, Search: "%"}, 1, 100)
	if total != 0 {
		t.Fatalf("search %%: %d inboxes, want 0", total)
	}
}

// lastCmp orders last-mail times, with inboxes that have none last in both
// directions.
func lastCmp(a, b *time.Time, desc bool) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	case desc:
		return b.Compare(*a)
	default:
		return a.Compare(*b)
	}
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
