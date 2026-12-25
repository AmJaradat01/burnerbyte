package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// listUsersFixture seeds n users whose addresses all hold a token unique to
// the test, so the search scopes every assertion to them while other tests
// add users to the same database. Users are created a minute apart, the
// first newest; every third is unverified, every fifth a system admin, and
// the even ones members of org.
type listUsersFixture struct {
	token string
	org   uuid.UUID
	ids   []uuid.UUID // newest first, the list's order
}

func seedListUsers(t *testing.T, ctx context.Context, pool *pgxpool.Pool, n int) listUsersFixture {
	t.Helper()
	f := listUsersFixture{token: "ul" + uuid.NewString()[:8], org: seedOrg(t, pool)}
	now := time.Now()
	for i := range n {
		id := uuid.New()
		if _, err := pool.Exec(ctx,
			`INSERT INTO users (id, email, display_name, email_verified, is_system_admin, created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
			id, fmt.Sprintf("%s-%02d@corp.test", f.token, i), fmt.Sprintf("Name %s No%02d", f.token, i),
			i%3 != 0, i%5 == 0, now.Add(-time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		if i%2 == 0 {
			if _, err := pool.Exec(ctx,
				`INSERT INTO org_memberships (user_id, org_id, role) VALUES ($1,$2,'member')`, id, f.org); err != nil {
				t.Fatalf("seed membership: %v", err)
			}
		}
		f.ids = append(f.ids, id)
	}
	return f
}

func userIDs(rows []AdminUser) []uuid.UUID {
	ids := make([]uuid.UUID, len(rows))
	for i, u := range rows {
		ids[i] = u.ID
	}
	return ids
}

// The platform user list searches, filters and counts on the server: total
// and the filter counts cover every matching user, not one page, and paging
// through a search visits each match once in the list's order.
func TestIntegration_UserList_SearchFilterAndCounts(t *testing.T) {
	pool := testPool(t)
	// The fixture holds system admins. The last-admin tests demote every
	// system admin and count them across the database (sweeplock.Exclusive),
	// so they would take these and see them: hold the lock shared until the
	// counts are checked.
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewUserRepo(pool)
	f := seedListUsers(t, ctx, pool, 60)

	t.Run("search pages through every match", func(t *testing.T) {
		var seen []uuid.UUID
		for page := 1; page <= 3; page++ {
			rows, total, counts, err := repo.List(ctx, UserListOpts{Search: f.token, Page: page, PerPage: 25})
			if err != nil {
				t.Fatal(err)
			}
			if total != 60 {
				t.Fatalf("page %d: total = %d, want 60", page, total)
			}
			if counts.Unverified != 20 || counts.SystemAdmins != 12 {
				t.Fatalf("counts = %+v, want 20 unverified, 12 system admins", counts)
			}
			if counts.Members != nil || counts.NonMembers != nil {
				t.Fatalf("member counts without an org: %+v", counts)
			}
			seen = append(seen, userIDs(rows)...)
		}
		if !slices.Equal(seen, f.ids) {
			t.Fatalf("paged search did not return every match once, newest first")
		}
	})

	t.Run("search is case-insensitive and matches the name", func(t *testing.T) {
		rows, total, _, err := repo.List(ctx, UserListOpts{Search: strings.ToUpper(f.token) + "-4", PerPage: 100})
		if err != nil {
			t.Fatal(err)
		}
		// Addresses -40 to -49: ten users.
		if total != 10 || len(rows) != 10 {
			t.Fatalf("address search: total = %d, rows = %d, want 10", total, len(rows))
		}
		// Only the display name holds "No57"; the user is on the third page
		// of 25 of the plain search.
		rows, total, _, err = repo.List(ctx, UserListOpts{Search: "name " + f.token + " no57", PerPage: 25})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(rows) != 1 || rows[0].ID != f.ids[57] {
			t.Fatalf("name search: total = %d, rows = %v", total, userIDs(rows))
		}
	})

	t.Run("the whole user id finds the user", func(t *testing.T) {
		target := f.ids[57]
		rows, total, _, err := repo.List(ctx, UserListOpts{Search: target.String(), PerPage: 20})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(rows) != 1 || rows[0].ID != target {
			t.Fatalf("id search: total %d, rows %v", total, userIDs(rows))
		}
	})

	t.Run("filters narrow the total, counts stay per search", func(t *testing.T) {
		org := f.org
		cases := []struct {
			filter string
			want   int
		}{
			{"", 60}, {UserFilterMembers, 30}, {UserFilterNonMembers, 30},
			{UserFilterUnverified, 20}, {UserFilterSystemAdmins, 12},
		}
		for _, c := range cases {
			rows, total, counts, err := repo.List(ctx, UserListOpts{Search: f.token, Filter: c.filter, OrgID: &org, PerPage: 100})
			if err != nil {
				t.Fatalf("%q: %v", c.filter, err)
			}
			if total != c.want || len(rows) != c.want {
				t.Fatalf("%q: total %d, rows %d, want %d", c.filter, total, len(rows), c.want)
			}
			if counts.Members == nil || *counts.Members != 30 || counts.NonMembers == nil || *counts.NonMembers != 30 ||
				counts.Unverified != 20 || counts.SystemAdmins != 12 {
				t.Fatalf("%q: counts = %+v", c.filter, counts)
			}
			for _, u := range rows {
				member := u.OrgRole != nil
				if member != (u.MembershipID != nil) || member != (u.MemberCreatedAt != nil) {
					t.Fatalf("%q: partial membership on %s", c.filter, u.Email)
				}
				switch c.filter {
				case UserFilterMembers:
					if !member || *u.OrgRole != "member" {
						t.Fatalf("members filter returned %s", u.Email)
					}
				case UserFilterNonMembers:
					if member {
						t.Fatalf("non-members filter returned %s", u.Email)
					}
				case UserFilterUnverified:
					if u.EmailVerified {
						t.Fatalf("unverified filter returned %s", u.Email)
					}
				case UserFilterSystemAdmins:
					if !u.IsSystemAdmin {
						t.Fatalf("system admins filter returned %s", u.Email)
					}
				}
			}
		}
	})

	t.Run("a filtered page beyond the first", func(t *testing.T) {
		org := f.org
		rows, total, _, err := repo.List(ctx, UserListOpts{Search: f.token, Filter: UserFilterMembers, OrgID: &org, Page: 2, PerPage: 20})
		if err != nil {
			t.Fatal(err)
		}
		var want []uuid.UUID
		for i := 0; i < 60; i += 2 {
			want = append(want, f.ids[i])
		}
		if total != 30 || !slices.Equal(userIDs(rows), want[20:]) {
			t.Fatalf("page 2 of members: total %d, %d rows", total, len(rows))
		}
	})

	t.Run("unknown filter is an error", func(t *testing.T) {
		if _, _, _, err := repo.List(ctx, UserListOpts{Filter: "everyone"}); err == nil {
			t.Fatal("unknown filter accepted")
		}
	})
}

// LIKE wildcards in the search are matched literally.
func TestIntegration_UserList_SearchEscapesWildcards(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewUserRepo(pool)
	token := "uw" + uuid.NewString()[:8]
	for _, local := range []string{token + "_x", token + "yx", token + "%z", token + "abz"} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (email, display_name) VALUES ($1, 'W')`, local+"@corp.test"); err != nil {
			t.Fatal(err)
		}
	}
	for search, want := range map[string]string{token + "_x": token + "_x@corp.test", token + "%z": token + "%z@corp.test"} {
		rows, total, _, err := repo.List(ctx, UserListOpts{Search: search, PerPage: 20})
		if err != nil {
			t.Fatal(err)
		}
		if total != 1 || len(rows) != 1 || rows[0].Email != want {
			t.Fatalf("search %q: total %d, rows %d", search, total, len(rows))
		}
	}
}

// The member list's search is scoped to the organization: a matching user of
// another organization is not returned, and total counts every match.
func TestIntegration_OrgMembers_Search(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewOrgRepo(pool)
	org, other := seedOrg(t, pool), seedOrg(t, pool)
	token := "om" + uuid.NewString()[:8]
	var ids []uuid.UUID
	for i := range 30 {
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1,$2,$3)`,
			id, fmt.Sprintf("%s-m%02d@corp.test", token, i), fmt.Sprintf("%s member %02d", token, i)); err != nil {
			t.Fatal(err)
		}
		target := org
		if i%10 == 9 {
			target = other
		}
		if _, err := pool.Exec(ctx, `INSERT INTO org_memberships (user_id, org_id, role, created_at) VALUES ($1,$2,'member',$3)`,
			id, target, time.Now().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
		if target == org {
			ids = append(ids, id)
		}
	}

	members, total, err := repo.ListMembers(ctx, org, token, 2, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 27 || len(members) != 7 {
		t.Fatalf("page 2: total %d, %d members; want 27 and 7", total, len(members))
	}
	for i, m := range members {
		if m.OrgID != org || m.UserID != ids[20+i] {
			t.Fatalf("page 2 row %d is %s of org %s", i, m.UserID, m.OrgID)
		}
	}

	members, total, err = repo.ListMembers(ctx, org, ids[25].String(), 1, 20)
	if err != nil || total != 1 || len(members) != 1 || members[0].UserID != ids[25] {
		t.Fatalf("id search: total %d, err %v", total, err)
	}

	_, total, err = repo.ListMembers(ctx, org, strings.ToUpper(token)+" MEMBER 09", 1, 20)
	if err != nil || total != 0 {
		t.Fatalf("a member of another organization matched: total %d, err %v", total, err)
	}

	_, total, err = repo.ListMembers(ctx, org, "", 1, 20)
	if err != nil || total != 27 {
		t.Fatalf("no search: total %d, err %v", total, err)
	}
}

// A list row is written like a user (has_password included) plus the
// membership fields, which are left out for a non-member.
func TestAdminUser_MarshalJSON(t *testing.T) {
	hash, role, mid, joined := "x", "admin", uuid.New(), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	member := AdminUser{OrgRole: &role, MembershipID: &mid, MemberCreatedAt: &joined}
	member.ID, member.Email, member.PasswordHash = uuid.New(), "a@corp.test", &hash
	raw, err := json.Marshal(member)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid JSON %s: %v", raw, err)
	}
	if got["email"] != "a@corp.test" || got["has_password"] != true || got["org_role"] != "admin" ||
		got["membership_id"] != mid.String() || got["member_created_at"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("member row: %s", raw)
	}
	if _, ok := got["password_hash"]; ok {
		t.Fatalf("password hash written: %s", raw)
	}

	raw, err = json.Marshal(AdminUser{User: member.User})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid JSON %s: %v", raw, err)
	}
	for _, k := range []string{"org_role", "membership_id", "member_created_at"} {
		if _, ok := got[k]; ok {
			t.Fatalf("non-member row has %s: %s", k, raw)
		}
	}
}
