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
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// newInviteSvcDB is the org service with a no-op mailer and the production
// RBAC checker deciding team role grants.
func newInviteSvcDB(t *testing.T, pool *pgxpool.Pool) *OrgService {
	t.Helper()
	ml, err := mailer.New(config.MailerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewOrgService(pool, postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool),
		postgres.NewUserRepo(pool), nil, ml, "http://test.local", 0)
	checker, _ := dbChecker(pool)
	svc.SetTeamRoleGrantChecker(checker)
	return svc
}

func newEmail() string { return "inv-" + uuid.New().String()[:10] + "@corp.com" }

func asSystemAdmin(userID uuid.UUID) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey,
		&auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodJWT, IsSystemAdmin: true})
}

// seedCustomOrgRole creates an org role holding exactly perms.
func seedCustomOrgRole(t *testing.T, pool *pgxpool.Pool, rank int, perms ...string) string {
	t.Helper()
	value := "orgrole-" + uuid.New().String()[:8]
	var roleID uuid.UUID
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO roles (scope, value, label, rank) VALUES ('org', $1, 'Custom', $2) RETURNING id`, value, rank).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_memberships WHERE role=$1`, value)
		_, _ = pool.Exec(context.Background(), `DELETE FROM roles WHERE scope='org' AND value=$1`, value)
	})
	for _, p := range perms {
		mustExec(t, pool, `INSERT INTO role_permissions (role_id, permission_id) SELECT $1, id FROM permissions WHERE key=$2`, roleID, p)
	}
	return value
}

// The reported escalation: a custom org role holding org.members.invite but
// not org.teams.manage invited a second address as lead of any team.
func TestIntegration_Invite_TeamRoleGrantCheck(t *testing.T) {
	pool := svcTestPool(t)
	bypassDNS(t)
	svc := newInviteSvcDB(t, pool)
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	inviterRole := seedCustomOrgRole(t, pool, 1, "org.members.invite")
	inviter := newUser(t, pool)
	seedOrgMember(t, pool, org, inviter, inviterRole)
	// The checker's permission cache must see the custom role.
	checker, _ := dbChecker(pool)
	svc.SetTeamRoleGrantChecker(checker)
	ctx := asUser(inviter)

	lead := domain.InviteTeamAssign{TeamID: team, TeamRole: "lead"}
	_, err := svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{lead}}, inviter)
	if err == nil || !strings.Contains(err.Error(), "cannot grant") {
		t.Fatalf("invite as lead of a team the inviter cannot manage: %v", err)
	}
	tid, role := team.String(), "lead"
	_, err = svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member", TeamID: &tid, TeamRole: &role}, inviter)
	if err == nil || !strings.Contains(err.Error(), "cannot grant") {
		t.Fatalf("legacy team_id/team_role path: %v", err)
	}
	res, err := svc.BulkInviteMembers(ctx, org, domain.BulkInviteMemberInput{Emails: []string{newEmail()}, OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{lead}}, inviter)
	if err == nil || !strings.Contains(err.Error(), "cannot grant") || res != nil {
		t.Fatalf("bulk invite as lead: %v", err)
	}
	// Even a plain member assignment needs a team rank the inviter lacks.
	_, err = svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{{TeamID: team, TeamRole: "member"}}}, inviter)
	if err == nil || !strings.Contains(err.Error(), "cannot grant") {
		t.Fatalf("member assignment by a non-member inviter: %v", err)
	}
	// An invite without teams is still fine.
	if _, err := svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member"}, inviter); err != nil {
		t.Fatalf("plain invite: %v", err)
	}

	// The inviter's own team rank is the ceiling: a team member may invite
	// members of their team, but not leads.
	seedTeamMember(t, pool, team, inviter, "member")
	if _, err := svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{{TeamID: team, TeamRole: "member"}}}, inviter); err != nil {
		t.Fatalf("member invites at own rank: %v", err)
	}
	_, err = svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{lead}}, inviter)
	if err == nil || !strings.Contains(err.Error(), "cannot grant") {
		t.Fatalf("member invites a lead: %v", err)
	}

	// org.teams.manage (org admins) may grant any team role.
	admin := newUser(t, pool)
	seedOrgMember(t, pool, org, admin, "admin")
	if _, err := svc.InviteMember(asUser(admin), org, domain.InviteMemberInput{Email: newEmail(), OrgRole: "member",
		TeamAssignments: []domain.InviteTeamAssign{lead}}, admin); err != nil {
		t.Fatalf("org admin invites a lead: %v", err)
	}
}

// After a team moves to another org, a pending invite from the old org can no
// longer put anyone into it.
func TestIntegration_Invite_TeamTransfer(t *testing.T) {
	pool := svcTestPool(t)
	orgSvc := newInviteSvcDB(t, pool)
	teamSvc := newTeamSvcDB(pool, newFakeRedisInbox())
	teamSvc.SetOrgService(orgSvc)

	orgA, orgB := seedOrg2(t, pool), seedOrg2(t, pool)
	moved, kept := seedTeam(t, pool, orgA, false), seedTeam(t, pool, orgA, false)

	onlyMoved := newEmail()
	inv1 := seedInvite(t, pool, orgA, onlyMoved, "tok-"+uuid.New().String())
	seedInviteTeam(t, pool, inv1, moved, "lead")
	both := newEmail()
	inv2 := seedInvite(t, pool, orgA, both, "tok-"+uuid.New().String())
	seedInviteTeam(t, pool, inv2, moved, "lead")
	seedInviteTeam(t, pool, inv2, kept, "member")

	if _, err := teamSvc.TransferTeam(context.Background(), orgA, moved, orgB); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invites WHERE id=$1`, inv1); n != 0 {
		t.Fatal("invite assigning only the moved team survived the transfer")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invite_team_assignments WHERE invite_id=$1 AND team_id=$2`, inv2, moved); n != 0 {
		t.Fatal("moved team still assigned by a pending invite")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invite_team_assignments WHERE invite_id=$1 AND team_id=$2`, inv2, kept); n != 1 {
		t.Fatal("the other team's assignment was lost")
	}
}

// AcceptInvite itself refuses a team outside the invite's org, whatever
// state the invite rows are in.
func TestIntegration_AcceptInvite_SkipsTeamOutsideOrg(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInviteSvcDB(t, pool)
	orgA, orgB := seedOrg2(t, pool), seedOrg2(t, pool)
	foreign := seedTeam(t, pool, orgB, false)
	email := newEmail()
	token := "tok-" + uuid.New().String()
	inv := seedInvite(t, pool, orgA, email, token)
	seedInviteTeam(t, pool, inv, foreign, "lead")
	user := seedUser(t, pool, email)

	res, err := svc.AcceptInvite(asUser(user), token, user, email)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.TeamAssignments) != 0 {
		t.Fatalf("assignments: %v", res.TeamAssignments)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id=$1 AND user_id=$2`, foreign, user); n != 0 {
		t.Fatal("invitee joined a team of another org")
	}

	// The legacy single-team column is held to the same rule.
	email2 := newEmail()
	token2 := "tok-" + uuid.New().String()
	inv2 := seedInvite(t, pool, orgA, email2, token2)
	mustExec(t, pool, `UPDATE invites SET team_id=$1, team_role='lead' WHERE id=$2`, foreign, inv2)
	user2 := seedUser(t, pool, email2)
	if _, err := svc.AcceptInvite(asUser(user2), token2, user2, email2); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id=$1 AND user_id=$2`, foreign, user2); n != 0 {
		t.Fatal("legacy invite joined a team of another org")
	}
}

// Direct add only reaches users related to the actor, and answers the same
// for a stranger and for a user who does not exist.
func TestIntegration_DirectAdd_RequiresRelationship(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInviteSvcDB(t, pool)
	org, other := seedOrg2(t, pool), seedOrg2(t, pool)
	admin := newUser(t, pool)
	seedOrgMember(t, pool, org, admin, "admin")

	stranger := newUser(t, pool)
	errStranger := svc.DirectAddMember(asUser(admin), org, admin, false, stranger, "member")
	errMissing := svc.DirectAddMember(asUser(admin), org, admin, false, uuid.New(), "member")
	if errStranger == nil || errMissing == nil || errStranger.Error() != errMissing.Error() {
		t.Fatalf("stranger and unknown user must be indistinguishable: %v / %v", errStranger, errMissing)
	}
	if !errors.Is(errStranger, postgres.ErrNotFound) {
		t.Fatalf("want a not-found error, got %v", errStranger)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE user_id=$1`, stranger); n != 0 {
		t.Fatal("stranger was enrolled")
	}

	// Someone who shares another org with the actor can be added.
	colleague := newUser(t, pool)
	seedOrgMember(t, pool, other, admin, "member")
	seedOrgMember(t, pool, other, colleague, "member")
	if err := svc.DirectAddMember(asUser(admin), org, admin, false, colleague, "member"); err != nil {
		t.Fatalf("colleague: %v", err)
	}

	// A system admin can add anyone.
	sysadmin := newUser(t, pool)
	if err := svc.DirectAddMember(asSystemAdmin(sysadmin), org, sysadmin, true, stranger, "member"); err != nil {
		t.Fatalf("system admin: %v", err)
	}
	if err := svc.DirectAddMember(asSystemAdmin(sysadmin), org, sysadmin, true, uuid.New(), "member"); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("system admin, unknown user: %v", err)
	}
}

// Resending keeps every field, replaces the token and expiry, and is held to
// the same team-role grant check as creating the invite.
func TestIntegration_ResendInvite(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	bypassDNS(t)
	svc := newInviteSvcDB(t, pool)
	org := seedOrg2(t, pool)
	teamA, teamB := seedTeam(t, pool, org, false), seedTeam(t, pool, org, false)
	admin := newUser(t, pool)
	seedOrgMember(t, pool, org, admin, "admin")

	email := newEmail()
	inv, err := svc.InviteMember(asUser(admin), org, domain.InviteMemberInput{
		Email: email, OrgRole: "member", AllowedAuth: []string{"password"},
		TeamAssignments: []domain.InviteTeamAssign{{TeamID: teamA, TeamRole: "lead"}, {TeamID: teamB, TeamRole: "member"}},
	}, admin)
	if err != nil {
		t.Fatal(err)
	}
	var oldHash string
	if err := pool.QueryRow(context.Background(), `SELECT token_hash FROM invites WHERE id=$1`, inv.ID).Scan(&oldHash); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `UPDATE invites SET expires_at = NOW() - INTERVAL '1 hour' WHERE id=$1`, inv.ID)

	resent, err := svc.ResendInvite(asUser(admin), org, inv.ID, admin)
	if err != nil {
		t.Fatal(err)
	}
	if resent.ID != inv.ID || resent.OrgRole != "member" || len(resent.TeamAssignments) != 2 ||
		len(resent.AllowedAuth) != 1 || resent.AllowedAuth[0] != "password" {
		t.Fatalf("fields lost: %+v", resent)
	}
	var newHash string
	var exp time.Time
	if err := pool.QueryRow(context.Background(), `SELECT token_hash, expires_at FROM invites WHERE id=$1`, inv.ID).Scan(&newHash, &exp); err != nil {
		t.Fatal(err)
	}
	if newHash == oldHash || !exp.After(time.Now()) {
		t.Fatal("token and expiry not refreshed")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invite_team_assignments WHERE invite_id=$1`, inv.ID); n != 2 {
		t.Fatalf("team assignments after resend: %d", n)
	}

	// A member of team A only may not resend an invite that makes a lead.
	member := newUser(t, pool)
	seedOrgMember(t, pool, org, member, "member")
	seedTeamMember(t, pool, teamA, member, "member")
	if _, err := svc.ResendInvite(asUser(member), org, inv.ID, member); err == nil || !strings.Contains(err.Error(), "cannot grant") {
		t.Fatalf("resend beyond the actor's grant: %v", err)
	}

	// An invite of another org is not found.
	if _, err := svc.ResendInvite(asUser(admin), seedOrg2(t, pool), inv.ID, admin); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("other org: %v", err)
	}
	// Nor is an accepted one.
	mustExec(t, pool, `UPDATE invites SET accepted_at = NOW() WHERE id=$1`, inv.ID)
	if _, err := svc.ResendInvite(asUser(admin), org, inv.ID, admin); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("accepted invite: %v", err)
	}
}
