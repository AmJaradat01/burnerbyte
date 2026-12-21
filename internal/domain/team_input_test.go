package domain

import (
	"encoding/json"
	"testing"
)

func TestUpdateTeamInput_NullClearsSettings(t *testing.T) {
	var in UpdateTeamInput
	body := `{"settings":{"max_inbox_ttl":null,"default_inbox_ttl":null,"attachments_enabled":null,"max_inboxes_per_domain":null}}`
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	s := in.Settings
	if s == nil || s.MaxInboxTTL == nil || *s.MaxInboxTTL != "" || s.DefaultInboxTTL == nil || *s.DefaultInboxTTL != "" {
		t.Fatalf("null TTLs must decode to the clear value \"\": %+v", s)
	}
	if s.AttachmentsEnabled == nil || *s.AttachmentsEnabled != "inherit" {
		t.Fatalf("null attachments_enabled must decode to inherit: %+v", s)
	}
	if !in.ClearMaxInboxesPerDomain || s.MaxInboxesPerDomain != nil {
		t.Fatalf("null max_inboxes_per_domain must request a clear: %+v", in)
	}
}

func TestUpdateTeamInput_AbsentAndValues(t *testing.T) {
	var in UpdateTeamInput
	if err := json.Unmarshal([]byte(`{"name":"Ops","settings":{"max_inbox_ttl":"2h","max_inboxes_per_domain":5}}`), &in); err != nil {
		t.Fatal(err)
	}
	if in.Name == nil || *in.Name != "Ops" || *in.Settings.MaxInboxTTL != "2h" || *in.Settings.MaxInboxesPerDomain != 5 {
		t.Fatalf("values not decoded: %+v", in)
	}
	if in.Settings.DefaultInboxTTL != nil || in.Settings.AttachmentsEnabled != nil || in.ClearMaxInboxesPerDomain {
		t.Fatalf("absent fields must stay untouched: %+v", in.Settings)
	}

	var none UpdateTeamInput
	if err := json.Unmarshal([]byte(`{"name":"X","settings":null}`), &none); err != nil {
		t.Fatal(err)
	}
	if none.Settings != nil || none.ClearMaxInboxesPerDomain {
		t.Fatalf("settings:null must be a no-op: %+v", none)
	}

	var bad UpdateTeamInput
	if err := json.Unmarshal([]byte(`{"settings":"x"}`), &bad); err == nil {
		t.Fatal("non-object settings accepted")
	}
}
