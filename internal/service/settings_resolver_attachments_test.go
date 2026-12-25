package service

import (
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func boolp(b bool) *bool { return &b }

// attachments_enabled resolves most specific first: assignment, team, domain,
// org, then the system default. "inherit" or unset defers to the next level.
func TestAttachmentsEnabled_Cascade(t *testing.T) {
	cases := []struct {
		name                      string
		assignment, team, domainV *string
		org                       *bool
		def                       bool
		want                      bool
	}{
		{name: "all unset uses the default (on)", def: true, want: true},
		{name: "all unset uses the default (off)", def: false, want: false},
		{name: "org decides when nothing narrower is set", org: boolp(false), def: true, want: false},
		{name: "domain beats org", domainV: strp("enabled"), org: boolp(false), want: true},
		{name: "team beats domain", team: strp("disabled"), domainV: strp("enabled"), org: boolp(true), def: true, want: false},
		{name: "team enabled beats domain and org", team: strp("enabled"), domainV: strp("disabled"), org: boolp(false), want: true},
		{name: "team disabled beats org and default", team: strp("disabled"), org: boolp(true), def: true, want: false},
		{name: "team inherit defers to domain", team: strp("inherit"), domainV: strp("disabled"), def: true, want: false},
		{name: "assignment beats team", assignment: strp("enabled"), team: strp("disabled"), want: true},
		{name: "assignment disabled beats team enabled", assignment: strp("disabled"), team: strp("enabled"), def: true, want: false},
		{name: "assignment inherit defers to team", assignment: strp("inherit"), team: strp("disabled"), def: true, want: false},
		{name: "unknown value defers", team: strp("bogus"), org: boolp(false), def: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := attachmentsEnabled(
				&domain.AssignmentSettings{AttachmentsEnabled: tc.assignment},
				&domain.TeamSettings{AttachmentsEnabled: tc.team},
				&domain.DomainSettings{AttachmentsEnabled: tc.domainV},
				&domain.OrgSettings{AttachmentsEnabled: tc.org},
				tc.def,
			)
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAttachmentsEnabled_NilLevelsSkipped(t *testing.T) {
	if got := attachmentsEnabled(nil, nil, nil, nil, true); !got {
		t.Fatal("nil levels should fall back to the default")
	}
	if got := attachmentsEnabled(nil, &domain.TeamSettings{AttachmentsEnabled: strp("disabled")}, nil, nil, true); got {
		t.Fatal("team disabled should win over the default")
	}
}

func TestChangesTeamAttachments(t *testing.T) {
	cur := &domain.TeamSettings{}
	if changesTeamAttachments(&domain.TeamSettings{}, cur) {
		t.Fatal("absent field is not a change")
	}
	if changesTeamAttachments(&domain.TeamSettings{AttachmentsEnabled: strp("inherit")}, cur) {
		t.Fatal("inherit over unset is not a change")
	}
	if !changesTeamAttachments(&domain.TeamSettings{AttachmentsEnabled: strp("disabled")}, cur) {
		t.Fatal("disabled over unset is a change")
	}
	if changesTeamAttachments(&domain.TeamSettings{AttachmentsEnabled: strp("disabled")}, &domain.TeamSettings{AttachmentsEnabled: strp("disabled")}) {
		t.Fatal("the same value is not a change")
	}
	if changesTeamAttachments(&domain.TeamSettings{AttachmentsEnabled: strp("yes")}, cur) {
		t.Fatal("an invalid value is left to validation")
	}
}
