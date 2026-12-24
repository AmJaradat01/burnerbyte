package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// signingProvider is a local provider that can also issue signed links, as
// the cloud providers do.
type signingProvider struct{ *storage.Local }

func (p signingProvider) SignedURL(_ context.Context, key string, expiry time.Duration, filename string) (string, error) {
	return "https://signed.example/" + key + "?expires=" + expiry.String() + "&name=" + filename, nil
}

// OpenAttachment streams from the provider that holds the attachment, after
// the same ownership and permission checks as the download URL, and only for
// the email the attachment belongs to.
func TestOpenAttachment(t *testing.T) {
	now := time.Now()
	owner, emailID, inboxID, attID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	holder, other := uuid.New(), uuid.New()
	const key = "attachments/e/report.csv"
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM attachments WHERE id = $1"):
				if args[0].(uuid.UUID) != attID {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return &mockRow{values: []any{attID, emailID, "report.csv", "text/csv", int64(9), key, holder, now}}
			case strings.Contains(sql, "FROM emails"):
				return &mockRow{values: []any{
					emailID, inboxID, nil, "from@a.com", "to@b.com", nil, nil, nil,
					true, any(nil), int64(9), float32(0), false, now, now,
				}}
			case strings.Contains(sql, "JOIN team_memberships tm"):
				if args[1].(uuid.UUID) != owner {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return &mockRow{values: []any{
					inboxID, uuid.New(), uuid.New(), owner, "addr", "addr@b.com",
					true, now, now, (*string)(nil), "b.com", uuid.New(), uuid.New(),
				}}
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
	}
	// The attachment lives on "holder", which is not the active provider:
	// reads go to the object's own provider.
	held, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := held.Put(context.Background(), key, strings.NewReader("id,name\n1"), 9, "text/csv"); err != nil {
		t.Fatal(err)
	}
	active, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := storage.NewManager(nil, nil)
	mgr.Register(holder, held, false)
	mgr.Register(other, active, true)
	svc := NewAttachmentService(postgres.NewAttachmentRepo(db), postgres.NewEmailRepo(db), postgres.NewInboxRepo(db),
		mgr, 25, 15*time.Minute)
	svc.SetDownloadLinks("https://api.test/", true)
	svc.SetTeamPermissionChecker(allowAllPerms())

	// Local disk cannot sign links: the download link is the API's
	// streaming endpoint.
	link, err := svc.GetDownloadURL(asUser(owner), attID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://api.test/api/v1/emails/" + emailID.String() + "/attachments/" + attID.String() + "/content"; link != want {
		t.Fatalf("download link = %s, want %s", link, want)
	}
	// A provider that signs links issues one, with the configured expiry
	// and the file's name.
	mgr.Register(holder, signingProvider{held}, false)
	if link, err = svc.GetDownloadURL(asUser(owner), attID, owner); err != nil || link != "https://signed.example/"+key+"?expires=15m0s&name=report.csv" {
		t.Fatalf("signed link = %s, %v", link, err)
	}
	// Signed links turned off (storage.signed_links: false): streaming.
	svc.SetDownloadLinks("https://api.test", false)
	if link, _ = svc.GetDownloadURL(asUser(owner), attID, owner); !strings.HasSuffix(link, "/content") {
		t.Fatalf("with signed links off the link is %s", link)
	}
	if _, err := svc.GetDownloadURL(context.Background(), attID, uuid.New()); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("another user's download link: %v", err)
	}

	a, body, size, err := svc.OpenAttachment(asUser(owner), emailID, attID, owner)
	if err != nil {
		t.Fatalf("owner: %v", err)
	}
	data, _ := io.ReadAll(body)
	_ = body.Close()
	if a.Filename != "report.csv" || size != 9 || string(data) != "id,name\n1" {
		t.Fatalf("got %q, %d bytes, %q", a.Filename, size, data)
	}

	for name, call := range map[string]func() error{
		"another user": func() error {
			_, _, _, err := svc.OpenAttachment(context.Background(), emailID, attID, uuid.New())
			return err
		},
		"another email": func() error {
			_, _, _, err := svc.OpenAttachment(asUser(owner), uuid.New(), attID, owner)
			return err
		},
		"unknown attachment": func() error {
			_, _, _, err := svc.OpenAttachment(asUser(owner), emailID, uuid.New(), owner)
			return err
		},
	} {
		if err := call(); !errors.Is(err, postgres.ErrNotFound) {
			t.Errorf("%s: got %v, want not found", name, err)
		}
	}

	svc.SetTeamPermissionChecker(denyPerms("team.emails.view"))
	if _, _, _, err := svc.OpenAttachment(asUser(owner), emailID, attID, owner); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("role without team.emails.view: got %v", err)
	}
}
