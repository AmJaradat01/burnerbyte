package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// seedSearchInbox creates a user, team, domain, assignment and one inbox, and
// returns the inbox id.
func seedSearchInbox(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	userID, teamID, domainID, daID, inboxID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, []any{userID, "s-" + userID.String()[:8] + "@corp.com"}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, []any{teamID, orgID, "t-" + teamID.String()[:8]}},
		{`INSERT INTO domains (id, org_id, domain_name) VALUES ($1,$2,$3)`, []any{domainID, orgID, "s-" + domainID.String()[:8] + ".com"}},
		{`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, []any{daID, teamID, domainID}},
		{`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		  VALUES ($1,$2,$3,$4,$5,$6,true,NOW() + interval '1 hour')`, []any{inboxID, daID, domainID, userID, "box", "box-" + inboxID.String()[:8] + "@ex.com"}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	return inboxID
}

type seedEmail struct {
	from, fromHeader, subject, body string
	read, attachments               bool
	received                        time.Time
}

func insertEmail(t *testing.T, pool *pgxpool.Pool, inboxID uuid.UUID, e seedEmail) uuid.UUID {
	t.Helper()
	id := uuid.New()
	headers := map[string]string{}
	if e.fromHeader != "" {
		headers["From"] = e.fromHeader
	}
	if e.received.IsZero() {
		e.received = time.Now()
	}
	_, err := pool.Exec(context.Background(),
		`INSERT INTO emails (id, inbox_id, from_address, to_address, subject, body_text, body_html, has_attachments,
		                     raw_headers, size_bytes, is_read, received_at, expires_at)
		 VALUES ($1,$2,$3,'box@ex.com',$4,$5,'',$6,$7,100,$8,$9,NOW() + interval '1 hour')`,
		id, inboxID, e.from, e.subject, e.body, e.attachments, headers, e.read, e.received)
	if err != nil {
		t.Fatalf("insert email: %v", err)
	}
	return id
}

func ids(list []domain.EmailSummary) []uuid.UUID {
	out := make([]uuid.UUID, len(list))
	for i, e := range list {
		out[i] = e.ID
	}
	return out
}

// Search is a literal, case-insensitive substring match over the sender, the
// From header, the subject and the body, in any script, and user input never
// becomes SQL or a LIKE pattern.
func TestIntegration_EmailSearch_Matching(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)
	inbox := seedSearchInbox(t, pool)
	base := time.Now().Add(-time.Hour)

	verify := insertEmail(t, pool, inbox, seedEmail{from: "noreply@github.com", fromHeader: "GitHub <noreply@github.com>",
		subject: "Your VERIFICATION code", body: "Use code 482913 to sign in.", received: base})
	arabic := insertEmail(t, pool, inbox, seedEmail{from: "otp@bank.example", fromHeader: "البنك الأهلي <otp@bank.example>",
		subject: "رمز التحقق", body: "رمز التحقق الخاص بك هو 7731. لا تشاركه مع أحد.", received: base.Add(time.Minute)})
	percent := insertEmail(t, pool, inbox, seedEmail{from: "deals@shop.example", subject: "Save 100% today",
		body: "Everything is 100% off_now, no catch.", received: base.Add(2 * time.Minute)})
	thousand := insertEmail(t, pool, inbox, seedEmail{from: "news@shop.example", subject: "We reached 1000 users",
		body: "Thanks to all 1000 of you offXnow.", received: base.Add(3 * time.Minute)})
	path := insertEmail(t, pool, inbox, seedEmail{from: "ci@build.example", subject: `Artifact at C:\builds\app.zip`,
		body: `Download it from C:\builds\app.zip before it expires. O'Brien approved.`, received: base.Add(4 * time.Minute)})
	ada := insertEmail(t, pool, inbox, seedEmail{from: "ada@analytical.example", fromHeader: `"Lovelace, Ada" <ada@analytical.example>`,
		subject: "Notes on the engine", body: "See attached.", received: base.Add(5 * time.Minute)})
	deep := insertEmail(t, pool, inbox, seedEmail{from: "long@news.example", subject: "Weekly digest",
		body: strings.Repeat("lorem ipsum ", 1000) + "needle-in-the-middle " + strings.Repeat("dolor sit ", 100), received: base.Add(6 * time.Minute)})
	beyond := insertEmail(t, pool, inbox, seedEmail{from: "huge@news.example", subject: "Archive",
		body: strings.Repeat("x", emailSearchBodyChars+100) + " unreachable-term", received: base.Add(7 * time.Minute)})
	_ = beyond

	cases := []struct {
		q    string
		want []uuid.UUID // newest first
	}{
		{"verification", []uuid.UUID{verify}},
		{"VERIFICATION", []uuid.UUID{verify}},
		{"VeRiFiCaTiOn CoDe", []uuid.UUID{verify}},
		{"4829", []uuid.UUID{verify}},        // part of a word / code
		{"noreply@git", []uuid.UUID{verify}}, // part of the sender
		{"GitHub", []uuid.UUID{verify}},      // From display name (and sender)
		{"Lovelace", []uuid.UUID{ada}},       // display name only
		{"رمز التحقق", []uuid.UUID{arabic}},  // Arabic phrase
		{"التحقق", []uuid.UUID{arabic}},      // Arabic word
		{"الأهلي", []uuid.UUID{arabic}},      // Arabic display name
		{"100%", []uuid.UUID{percent}},       // % is literal: must not match "1000"
		{"%", []uuid.UUID{percent}},          // a lone % is not "match everything"
		{"_now", []uuid.UUID{percent}},       // _ is literal: must not match "Xnow"
		{"_", []uuid.UUID{percent}},          // a lone _ is not "any character"
		{`C:\builds`, []uuid.UUID{path}},     // backslash is literal
		{`\`, []uuid.UUID{path}},             // a lone backslash
		{"O'Brien", []uuid.UUID{path}},       // quote
		{"needle-in-the-middle", []uuid.UUID{deep}},
		{"unreachable-term", nil}, // past the indexed body prefix
		{"no such text anywhere", nil},
		// Injection attempts are plain text that matches nothing.
		{"' OR '1'='1", nil},
		{"%' OR 1=1 --", nil},
		{"'; DROP TABLE emails; --", nil},
		{"\") UNION SELECT id FROM users --", nil},
		{"$1", nil},
	}
	for _, tc := range cases {
		got, total, err := repo.List(ctx, inbox, domain.EmailFilter{Query: tc.q}, 1, 50)
		if err != nil {
			t.Fatalf("q=%q: %v", tc.q, err)
		}
		if total != len(tc.want) || !slices.Equal(ids(got), tc.want) {
			t.Errorf("q=%q: got %v (total %d), want %v", tc.q, ids(got), total, tc.want)
		}
	}
	_ = thousand

	// The table is intact after the injection attempts.
	if _, total, err := repo.List(ctx, inbox, domain.EmailFilter{}, 1, 50); err != nil || total != 8 {
		t.Fatalf("after injection attempts: total %d err %v, want 8", total, err)
	}

	// The display name is parsed from the From header.
	got, _, _ := repo.List(ctx, inbox, domain.EmailFilter{Query: "Lovelace"}, 1, 10)
	if len(got) != 1 || got[0].FromName != "Lovelace, Ada" {
		t.Fatalf("from_name = %+v, want Lovelace, Ada", got)
	}

	// A body match deep in the text puts the snippet around it.
	got, _, _ = repo.List(ctx, inbox, domain.EmailFilter{Query: "needle-in-the-middle"}, 1, 10)
	if len(got) != 1 || !strings.Contains(got[0].Snippet, "needle-in-the-middle") || !strings.HasPrefix(got[0].Snippet, "…") {
		t.Fatalf("snippet = %q, want the match with leading ellipsis", got[0].Snippet)
	}
	// Without a body match the snippet is the start of the body.
	got, _, _ = repo.List(ctx, inbox, domain.EmailFilter{Query: "weekly digest"}, 1, 10)
	if len(got) != 1 || !strings.HasPrefix(got[0].Snippet, "lorem ipsum") {
		t.Fatalf("subject-only match snippet = %+v", got)
	}
}

// Case folding of non-ASCII letters follows the database's collation; with
// any UTF-8 collation that knows the letters, accented Latin text matches
// regardless of case.
func TestIntegration_EmailSearch_UnicodeCaseFolding(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)
	inbox := seedSearchInbox(t, pool)
	var folds bool
	if err := pool.QueryRow(ctx, `SELECT 'CAFÉ' ILIKE 'café'`).Scan(&folds); err != nil {
		t.Fatal(err)
	}
	if !folds {
		t.Skip("the database collation does not fold non-ASCII case")
	}
	id := insertEmail(t, pool, inbox, seedEmail{from: "a@b.example", subject: "Réunion au Café Société", body: "ÉTÉ"})
	for _, q := range []string{"café", "CAFÉ", "société", "été", "réunion"} {
		got, _, err := repo.List(ctx, inbox, domain.EmailFilter{Query: q}, 1, 10)
		if err != nil || len(got) != 1 || got[0].ID != id {
			t.Errorf("q=%q: got %v err %v", q, ids(got), err)
		}
	}
}

// Every combination of the read, attachment, date and text filters returns
// exactly the emails a straightforward in-memory filter selects, in both sort
// orders.
func TestIntegration_EmailFilter_AllCombinations(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)
	inbox := seedSearchInbox(t, pool)
	day := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

	type row struct {
		id       uuid.UUID
		read     bool
		att      bool
		received time.Time
		match    bool
	}
	var rows []row
	for i := range 24 {
		r := row{read: i%2 == 0, att: i%3 == 0, received: day.Add(time.Duration(i) * 6 * time.Hour), match: i%4 == 1}
		subject := fmt.Sprintf("Message %d", i)
		if r.match {
			subject += " invoice"
		}
		r.id = insertEmail(t, pool, inbox, seedEmail{from: fmt.Sprintf("s%d@x.example", i), subject: subject,
			body: "body", read: r.read, attachments: r.att, received: r.received})
		rows = append(rows, r)
	}

	t1, t2 := day.Add(24*time.Hour), day.Add(96*time.Hour)
	bools := []*bool{nil, new(true), new(false)}
	ranges := []struct{ from, before *time.Time }{{nil, nil}, {&t1, nil}, {nil, &t2}, {&t1, &t2}}
	combos := 0
	for _, rd := range bools {
		for _, att := range bools {
			for _, rg := range ranges {
				for _, q := range []string{"", "INVOICE"} {
					for _, sort := range []string{domain.EmailSortNewest, domain.EmailSortOldest} {
						f := domain.EmailFilter{Query: q, Read: rd, HasAttachments: att, ReceivedFrom: rg.from, ReceivedBefore: rg.before, Sort: sort}
						var want []uuid.UUID
						for _, r := range rows {
							if (rd != nil && r.read != *rd) || (att != nil && r.att != *att) ||
								(rg.from != nil && r.received.Before(*rg.from)) || (rg.before != nil && !r.received.Before(*rg.before)) ||
								(q != "" && !r.match) {
								continue
							}
							want = append(want, r.id)
						}
						if sort == domain.EmailSortNewest {
							slices.Reverse(want)
						}
						got, total, err := repo.List(ctx, inbox, f, 1, 100)
						if err != nil {
							t.Fatalf("%+v: %v", f, err)
						}
						if total != len(want) || !slices.Equal(ids(got), want) {
							t.Errorf("filter read=%v att=%v from=%v before=%v q=%q sort=%s: got %d rows (total %d), want %d",
								deref(rd), deref(att), rg.from, rg.before, q, sort, len(got), total, len(want))
						}
						combos++
					}
				}
			}
		}
	}
	if combos != 3*3*4*2*2 {
		t.Fatalf("ran %d combinations", combos)
	}
}

func deref(b *bool) any {
	if b == nil {
		return "any"
	}
	return *b
}

// Paging through a filtered list visits every row exactly once, in order,
// even when many rows share a received time.
func TestIntegration_EmailList_PaginationStable(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)
	inbox := seedSearchInbox(t, pool)
	same := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i := range 23 {
		received := same
		if i%3 == 0 {
			received = same.Add(time.Duration(i) * time.Second)
		}
		insertEmail(t, pool, inbox, seedEmail{from: "p@x.example", subject: fmt.Sprintf("page test %d", i), body: "b", received: received})
	}
	for _, sort := range []string{domain.EmailSortNewest, domain.EmailSortOldest} {
		f := domain.EmailFilter{Query: "page test", Sort: sort}
		all, total, err := repo.List(ctx, inbox, f, 1, 100)
		if err != nil || total != 23 {
			t.Fatalf("full list: total %d err %v", total, err)
		}
		var paged []uuid.UUID
		for page := 1; ; page++ {
			got, total, err := repo.List(ctx, inbox, f, page, 5)
			if err != nil || total != 23 {
				t.Fatalf("page %d: total %d err %v", page, total, err)
			}
			if len(got) == 0 {
				break
			}
			paged = append(paged, ids(got)...)
		}
		if !slices.Equal(paged, ids(all)) {
			t.Fatalf("sort %s: paging visited %v, want %v", sort, paged, ids(all))
		}
		// Repeating the walk gives the same order.
		again, _, _ := repo.List(ctx, inbox, f, 3, 5)
		if !slices.Equal(ids(again), paged[10:15]) {
			t.Fatalf("sort %s: page 3 changed between reads", sort)
		}
	}
}

// Bulk read changes and deletes act only on the named emails of the named
// inbox and report exactly the rows they changed.
func TestIntegration_EmailBulkRepo(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)
	inbox := seedSearchInbox(t, pool)
	other := seedSearchInbox(t, pool)
	a := insertEmail(t, pool, inbox, seedEmail{from: "a@x.example", subject: "a"})
	b := insertEmail(t, pool, inbox, seedEmail{from: "b@x.example", subject: "b", attachments: true})
	c := insertEmail(t, pool, other, seedEmail{from: "c@x.example", subject: "c"})

	refs, err := repo.Refs(ctx, []uuid.UUID{a, b, c, uuid.New()})
	if err != nil || len(refs) != 3 {
		t.Fatalf("refs: %v %v", refs, err)
	}
	done, err := repo.SetReadMany(ctx, inbox, []uuid.UUID{a, b, c}, true)
	if err != nil || len(done) != 2 || !slices.Contains(done, a) || !slices.Contains(done, b) {
		t.Fatalf("SetReadMany: %v %v, want a and b only", done, err)
	}
	unread := false
	got, _, _ := repo.List(ctx, other, domain.EmailFilter{Read: &unread}, 1, 10)
	if len(got) != 1 || got[0].ID != c {
		t.Fatal("the email in the other inbox was changed")
	}
	done, err = repo.DeleteMany(ctx, inbox, []uuid.UUID{b, c})
	if err != nil || !slices.Equal(done, []uuid.UUID{b}) {
		t.Fatalf("DeleteMany: %v %v, want b only", done, err)
	}
	if _, err := repo.GetByID(ctx, c); err != nil {
		t.Fatal("the email in the other inbox was deleted")
	}
	// Deleting again changes nothing.
	if done, _ := repo.DeleteMany(ctx, inbox, []uuid.UUID{b}); len(done) != 0 {
		t.Fatalf("second delete reported %v", done)
	}
}
