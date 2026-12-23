package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// seedInviteAuth creates a pending invite with the given allowed_auth JSON
// and createdAgo, so tests can control which invite is "newest".
func seedInviteAuth(t *testing.T, pool *pgxpool.Pool, orgID uuid.UUID, email, allowedAuth string, createdAgo time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.New()
	mustExec(t, pool,
		`INSERT INTO invites (id, org_id, email, org_role, token_hash, expires_at, allowed_auth, created_at)
		 VALUES ($1,$2,$3,'member',$4,$5,$6::jsonb,$7)`,
		id, orgID, email, postgres.HashToken("tok-"+id.String()), time.Now().Add(48*time.Hour), allowedAuth, time.Now().Add(-createdAgo))
	return id
}

// A bulk invite in org B for an address whose newest invite is to org A
// must report the address as already invited and keep B's invite with its
// team assignments; it used to replace it silently.
func TestIntegration_BulkInvite_KeepsPendingInviteWhenAnotherOrgIsNewer(t *testing.T) {
	pool := svcTestPool(t)
	bypassDNS(t)
	svc := newInviteSvcDB(t, pool)
	orgA, orgB := seedOrg2(t, pool), seedOrg2(t, pool)
	teamB := seedTeam(t, pool, orgB, false)
	email := newEmail()

	inviteB := seedInviteAuth(t, pool, orgB, email, `["any"]`, time.Hour)
	seedInviteTeam(t, pool, inviteB, teamB, "lead")
	seedInviteAuth(t, pool, orgA, email, `["any"]`, time.Minute) // newer, other org

	admin := newUser(t, pool)
	fresh := newEmail()
	res, err := svc.BulkInviteMembers(asSystemAdmin(admin), orgB, domain.BulkInviteMemberInput{
		Emails: []string{email, fresh}, OrgRole: "member",
	}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 1 || len(res.Skipped) != 1 || res.Skipped[0].Email != email || res.Skipped[0].Reason != BulkReasonAlreadyInvited {
		t.Fatalf("result = %+v", res)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invites WHERE id = $1`, inviteB); n != 1 {
		t.Fatal("org B's pending invite was replaced")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invite_team_assignments WHERE invite_id = $1`, inviteB); n != 1 {
		t.Fatal("org B's invite lost its team assignment")
	}
}

// An expired invite does not block a new one and is removed with it; the
// other rows are created alongside (each in its own savepoint).
func TestIntegration_BulkInvite_ExpiredInviteIsReplaced(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	bypassDNS(t)
	svc := newInviteSvcDB(t, pool)
	org := seedOrg2(t, pool)
	email := newEmail()
	expired := uuid.New()
	mustExec(t, pool,
		`INSERT INTO invites (id, org_id, email, org_role, token_hash, expires_at, allowed_auth)
		 VALUES ($1,$2,$3,'member',$4,NOW() - interval '1 hour','["any"]'::jsonb)`,
		expired, org, email, postgres.HashToken("exp-"+expired.String()))

	admin := newUser(t, pool)
	others := []string{newEmail(), newEmail()}
	res, err := svc.BulkInviteMembers(asSystemAdmin(admin), org, domain.BulkInviteMemberInput{
		Emails: append([]string{email}, others...), OrgRole: "member",
	}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 3 || len(res.Skipped) != 0 || len(res.Failed) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invites WHERE id = $1`, expired); n != 0 {
		t.Fatal("expired invite was kept next to the new one")
	}
}

// A single invite to an address that already has a pending invite to the
// org is refused (409) instead of silently replacing it.
func TestIntegration_InviteMember_RefusesToReplacePendingInvite(t *testing.T) {
	pool := svcTestPool(t)
	bypassDNS(t)
	svc := newInviteSvcDB(t, pool)
	org, other := seedOrg2(t, pool), seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	admin := newUser(t, pool)
	email := newEmail()

	existing := seedInviteAuth(t, pool, org, email, `["any"]`, time.Hour)
	seedInviteTeam(t, pool, existing, team, "member")
	_, err := svc.InviteMember(asSystemAdmin(admin), org, domain.InviteMemberInput{Email: strings.ToUpper(email), OrgRole: "member"}, admin)
	if !errors.Is(err, ErrInviteAlreadyPending) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want ErrInviteAlreadyPending", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invite_team_assignments WHERE invite_id = $1`, existing); n != 1 {
		t.Fatal("existing invite changed")
	}
	// The same address may still be invited to another org.
	if _, err := svc.InviteMember(asSystemAdmin(admin), other, domain.InviteMemberInput{Email: email, OrgRole: "member"}, admin); err != nil {
		t.Fatalf("invite to another org: %v", err)
	}
}

// Accepting an invite checks that invite's own allowed sign-in methods
// against the methods the account actually has.
func TestIntegration_AcceptInvite_EnforcesThatInvitesSignInMethods(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInviteSvcDB(t, pool)
	org := seedOrg2(t, pool)
	email := newEmail()
	userID := seedUser(t, pool, email) // no password, no SSO identity
	mustExec(t, pool, `INSERT INTO user_sso_identities (id, user_id, provider, subject, email, display_name) VALUES ($1,$2,'github',$3,$4,'')`,
		uuid.New(), userID, "sub-"+userID.String(), email)

	restricted := seedInviteAuth(t, pool, org, email, `["sso:okta"]`, time.Minute)
	_, err := svc.AcceptInvite(context.Background(), "tok-"+restricted.String(), userID, email)
	if err == nil || !strings.Contains(err.Error(), "requires signing in with sso:okta") {
		t.Fatalf("accept with the wrong method: %v", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE user_id = $1 AND org_id = $2`, userID, org); n != 0 {
		t.Fatal("membership created despite the method restriction")
	}

	// Linking okta satisfies it.
	mustExec(t, pool, `INSERT INTO user_sso_identities (id, user_id, provider, subject, email, display_name) VALUES ($1,$2,'okta',$3,$4,'')`,
		uuid.New(), userID, "okta-"+userID.String(), email)
	if _, err := svc.AcceptInvite(context.Background(), "tok-"+restricted.String(), userID, email); err != nil {
		t.Fatalf("accept after linking okta: %v", err)
	}

	// "any" never restricts; "password" needs a password.
	org2, org3 := seedOrg2(t, pool), seedOrg2(t, pool)
	anyInv := seedInviteAuth(t, pool, org2, email, `["any"]`, time.Minute)
	if _, err := svc.AcceptInvite(context.Background(), "tok-"+anyInv.String(), userID, email); err != nil {
		t.Fatalf("accept any: %v", err)
	}
	pwInv := seedInviteAuth(t, pool, org3, email, `["password"]`, time.Minute)
	if _, err := svc.AcceptInvite(context.Background(), "tok-"+pwInv.String(), userID, email); err == nil {
		t.Fatal("password-only invite accepted by an account without a password")
	}
	mustExec(t, pool, `UPDATE users SET password_hash = 'x' WHERE id = $1`, userID)
	if _, err := svc.AcceptInvite(context.Background(), "tok-"+pwInv.String(), userID, email); err != nil {
		t.Fatalf("accept password invite with a password: %v", err)
	}
}

// Invite-only SSO sign-up considers every pending invite for the address,
// not only the newest one.
func TestIntegration_SSOInviteOnly_ConsidersEveryPendingInvite(t *testing.T) {
	pool := svcTestPool(t)
	cfg := testJWTConfig()
	cfg.Defaults.AllowRegistration = false
	svc := NewAuthService(pool, postgres.NewUserRepo(pool), postgres.NewSessionRepo(pool),
		nil, nil, postgres.NewOrgRepo(pool), postgres.NewSSOIdentityRepo(pool), nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	orgA, orgB := seedOrg2(t, pool), seedOrg2(t, pool)
	email := newEmail()
	// Older invite allows okta; the newest one only allows password.
	seedInviteAuth(t, pool, orgA, email, `["sso:okta"]`, time.Hour)
	seedInviteAuth(t, pool, orgB, email, `["password"]`, time.Minute)

	result := &domain.SSOCallbackResult{Provider: "okta", Subject: "s-" + uuid.NewString(), Email: email, DisplayName: "X"}
	user, _, err := svc.provisionSSOUser(context.Background(), result, &domain.SSOProvider{}, email, "corp.com")
	if err != nil {
		t.Fatalf("sign-up refused although org A's invite allows okta: %v", err)
	}
	if user == nil || user.Email != email {
		t.Fatalf("user = %+v", user)
	}

	// No invite allows github: refused, naming every allowed method.
	other := newEmail()
	seedInviteAuth(t, pool, orgA, other, `["sso:okta"]`, time.Hour)
	seedInviteAuth(t, pool, orgB, other, `["password"]`, time.Minute)
	gh := &domain.SSOCallbackResult{Provider: "github", Subject: "g-" + uuid.NewString(), Email: other}
	_, _, err = svc.provisionSSOUser(context.Background(), gh, &domain.SSOProvider{}, other, "corp.com")
	if err == nil || !strings.Contains(err.Error(), "sso:okta") || !strings.Contains(err.Error(), "password") {
		t.Fatalf("err = %v", err)
	}
}
