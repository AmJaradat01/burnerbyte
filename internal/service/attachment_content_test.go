package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// OpenAttachment streams through the storage manager after the same
// ownership and permission checks as the download URL, and only for the
// email the attachment belongs to.
func TestOpenAttachment(t *testing.T) {
	now := time.Now()
	owner, emailID, inboxID, attID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	const key = "attachments/e/report.csv"
	db := &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "FROM attachments WHERE id = $1"):
				if args[0].(uuid.UUID) != attID {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return &mockRow{values: []any{attID, emailID, "report.csv", "text/csv", int64(9), key, now}}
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
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "burnerbyte", "attachments", "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "burnerbyte", key), []byte("id,name\n1"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err := storage.NewLocalFS(dir, "http://api.test/api/v1/files")
	if err != nil {
		t.Fatal(err)
	}
	mgr := storage.NewManager(fs)
	mgr.SetBucket("burnerbyte")
	svc := NewAttachmentService(postgres.NewAttachmentRepo(db), postgres.NewEmailRepo(db), postgres.NewInboxRepo(db),
		mgr, config.MinIOConfig{Bucket: "burnerbyte"}, 25, time.Minute)
	svc.SetTeamPermissionChecker(allowAllPerms())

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
