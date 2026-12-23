package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// DB-backed tests for the writers that are not on the global lock order of
// account deletion: the expired-invite cleanup that runs while inviting, and
// the background deletes of the cleanup, invite-expiry and retention
// workers. Each runs concurrently with DeleteUser of a user whose rows it
// deletes, for many rounds; neither side may surface an error.

const writerRaceRounds = 25

// raceSubject is the user being deleted, with rows every writer below
// touches: expired invites they sent (to one address, in reverse expiry
// order so index and heap order differ), expired inboxes with
// notifications for them, expired sessions, reset and verification tokens,
// expired API keys and old audit entries.
type raceSubject struct {
	user, org, team uuid.UUID
	inviteEmail     string
}

func seedRaceSubject(t *testing.T, pool *pgxpool.Pool) raceSubject {
	t.Helper()
	fx := seedInboxFixture(t, pool)
	s := raceSubject{user: fx.user, org: fx.org, team: fx.team, inviteEmail: newEmail()}
	past := time.Now().Add(-time.Hour)
	for i := 0; i < 4; i++ {
		mustExec(t, pool,
			`INSERT INTO invites (id, org_id, email, org_role, token_hash, invited_by, expires_at, allowed_auth)
			 VALUES ($1,$2,$3,'member',$4,$5,$6,'["any"]'::jsonb)`,
			uuid.New(), s.org, s.inviteEmail, postgres.HashToken(uuid.NewString()), s.user, past.Add(-time.Duration(i)*time.Minute))
	}
	for i := 0; i < 4; i++ {
		id, _ := seedInbox(t, pool, fx.assignment, fx.domainID, s.user, fx.domainName)
		mustExec(t, pool, `UPDATE inboxes SET expires_at = $2 WHERE id = $1`, id, past.Add(-time.Duration(i)*time.Minute))
		for j := 0; j < 3; j++ {
			mustExec(t, pool, `INSERT INTO notifications (user_id, title, inbox_id) VALUES ($1,'n',$2)`, s.user, id)
		}
	}
	for i := 0; i < 8; i++ {
		at := past.Add(-time.Duration(i) * time.Minute)
		mustExec(t, pool, `INSERT INTO sessions (user_id, refresh_token_hash, token_family, expires_at) VALUES ($1,$2,$3,$4)`,
			s.user, uuid.NewString(), uuid.New(), at)
		mustExec(t, pool, `INSERT INTO password_reset_tokens (user_id, token_hash, expires_at) VALUES ($1,$2,$3)`,
			s.user, uuid.NewString(), at)
		mustExec(t, pool, `INSERT INTO email_verification_tokens (user_id, token_hash, expires_at) VALUES ($1,$2,$3)`,
			s.user, uuid.NewString(), at)
		mustExec(t, pool,
			`INSERT INTO api_keys (team_id, created_by, key_hash, key_prefix, name, scopes, expires_at, revoked_at)
			 VALUES ($1,$2,$3,'bb_test','k','[]'::jsonb,$4,$4)`, s.team, s.user, uuid.NewString(), at)
		mustExec(t, pool,
			`INSERT INTO audit_logs (org_id, actor_id, action, resource_type, resource_id, created_at)
			 VALUES ($1,$2,'test.race','user',$2,$3)`, s.org, s.user, time.Now().Add(-48*time.Hour-time.Duration(i)*time.Minute))
	}
	return s
}

func TestDeletionWriters_NoErrorAgainstDeleteUserIntegration(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Exclusive(t, pool)
	bypassDNS(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newInviteSvcDB(t, pool)
	inboxes := postgres.NewInboxRepo(pool)
	orgs := postgres.NewOrgRepo(pool)

	writers := map[string]func(ctx context.Context, s raceSubject) error{
		"invite (subject sent the expired invites)": func(ctx context.Context, s raceSubject) error {
			admin := newUser(t, pool)
			_, err := orgSvc.InviteMember(asSystemAdmin(admin), s.org,
				domain.InviteMemberInput{Email: s.inviteEmail, OrgRole: "member"}, admin)
			return err
		},
		"bulk invite (subject sent the expired invites)": func(ctx context.Context, s raceSubject) error {
			admin := newUser(t, pool)
			res, err := orgSvc.BulkInviteMembers(asSystemAdmin(admin), s.org,
				domain.BulkInviteMemberInput{Emails: []string{newEmail(), s.inviteEmail, newEmail()}, OrgRole: "member"}, admin)
			if err == nil && (res.Created != 3 || len(res.Failed) != 0) {
				err = fmt.Errorf("bulk invite result %+v", res)
			}
			return err
		},
		"inbox expiry": func(ctx context.Context, _ raceSubject) error {
			for {
				batch, err := inboxes.DeleteExpiredBatch(ctx, 2)
				if err != nil || len(batch) < 2 {
					return err
				}
			}
		},
		"session cleanup": func(ctx context.Context, _ raceSubject) error {
			_, err := postgres.NewSessionRepo(pool).DeleteExpired(ctx)
			return err
		},
		"password reset cleanup": func(ctx context.Context, _ raceSubject) error {
			_, err := postgres.NewPasswordResetRepo(pool).DeleteExpired(ctx)
			return err
		},
		"email verification cleanup": func(ctx context.Context, _ raceSubject) error {
			_, err := postgres.NewEmailVerificationRepo(pool).DeleteExpired(ctx)
			return err
		},
		"api key cleanup": func(ctx context.Context, _ raceSubject) error {
			_, err := postgres.NewAPIKeyRepo(pool).DeleteExpiredKeys(ctx)
			return err
		},
		"invite expiry": func(ctx context.Context, _ raceSubject) error {
			_, err := orgs.DeleteExpiredInvites(ctx)
			return err
		},
		"audit retention": func(ctx context.Context, _ raceSubject) error {
			_, err := postgres.NewAuditRepo(pool).PurgeOlderThan(ctx, time.Now().Add(-24*time.Hour))
			return err
		},
	}

	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			for i := 0; i < writerRaceRounds; i++ {
				s := seedRaceSubject(t, pool)
				start := make(chan struct{})
				var wg sync.WaitGroup
				var delErr, writeErr error
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					delErr = f.svc.DeleteUser(ctx, s.user)
				}()
				go func() {
					defer wg.Done()
					<-start
					writeErr = write(ctx, s)
				}()
				close(start)
				wg.Wait()

				if delErr != nil || writeErr != nil {
					t.Fatalf("round %d: delete=%v writer=%v", i, delErr, writeErr)
				}
				if userExists(t, pool, s.user) {
					t.Fatalf("round %d: account still exists", i)
				}
			}
		})
	}
}

// The account being deleted may itself be inviting. Either the invite
// commits first (and loses its sender to SET NULL), or the deletion does
// and the invite is refused as coming from an account that no longer
// exists; never a deadlock or a raw foreign-key error.
func TestInvite_ByAccountBeingDeletedIntegration(t *testing.T) {
	pool := svcTestPool(t)
	// seedRaceSubject writes expired rows that a sweep elsewhere would take
	// while they are being seeded.
	sweeplock.Shared(t, pool)
	bypassDNS(t)
	f := newDeletionFixture(t, pool)
	orgSvc := newInviteSvcDB(t, pool)
	ctx := context.Background()

	for i := 0; i < writerRaceRounds; i++ {
		s := seedRaceSubject(t, pool)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var delErr, invErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			delErr = f.svc.DeleteUser(ctx, s.user)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, invErr = orgSvc.InviteMember(asSystemAdmin(s.user), s.org,
				domain.InviteMemberInput{Email: s.inviteEmail, OrgRole: "member"}, s.user)
		}()
		close(start)
		wg.Wait()

		if delErr != nil {
			t.Fatalf("round %d: delete: %v", i, delErr)
		}
		if invErr != nil && !errors.Is(invErr, ErrInviterGone) {
			t.Fatalf("round %d: invite: %v", i, invErr)
		}
	}
}
