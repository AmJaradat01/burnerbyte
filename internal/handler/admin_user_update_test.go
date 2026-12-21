package handler

import (
	"encoding/json"
	"testing"
)

func TestParseNullableInt(t *testing.T) {
	if n, err := parseNullableInt(nil, "max_sessions"); err != nil || n.Set {
		t.Fatalf("absent: %+v %v", n, err)
	}
	if n, err := parseNullableInt(json.RawMessage(`null`), "max_sessions"); err != nil || !n.Set || n.Value != nil {
		t.Fatalf("null must clear: %+v %v", n, err)
	}
	if n, err := parseNullableInt(json.RawMessage(`12`), "max_sessions"); err != nil || !n.Set || *n.Value != 12 {
		t.Fatalf("number: %+v %v", n, err)
	}
	if _, err := parseNullableInt(json.RawMessage(`"12"`), "max_sessions"); err == nil {
		t.Fatal("string accepted for an integer field")
	}
}

func TestParseNullableString(t *testing.T) {
	if s, err := parseNullableString(nil, "timezone"); err != nil || s.Set {
		t.Fatalf("absent: %+v %v", s, err)
	}
	for _, raw := range []string{`null`, `""`, `"  "`} {
		if s, err := parseNullableString(json.RawMessage(raw), "timezone"); err != nil || !s.Set || s.Value != nil {
			t.Fatalf("%s must clear: %+v %v", raw, s, err)
		}
	}
	if s, err := parseNullableString(json.RawMessage(`" UTC "`), "timezone"); err != nil || !s.Set || *s.Value != "UTC" {
		t.Fatalf("value: %+v %v", s, err)
	}
	if _, err := parseNullableString(json.RawMessage(`5`), "timezone"); err == nil {
		t.Fatal("number accepted for a string field")
	}
}

// The admin user body must decode both an explicit null and an absent field
// for max_sessions; json.RawMessage receives the literal null.
func TestAdminUserBodyNullDecodes(t *testing.T) {
	var body struct {
		MaxSessions json.RawMessage `json:"max_sessions,omitempty"`
		Timezone    json.RawMessage `json:"timezone,omitempty"`
	}
	if err := json.Unmarshal([]byte(`{"max_sessions":null}`), &body); err != nil {
		t.Fatal(err)
	}
	n, _ := parseNullableInt(body.MaxSessions, "max_sessions")
	tz, _ := parseNullableString(body.Timezone, "timezone")
	if !n.Set || n.Value != nil || tz.Set {
		t.Fatalf("null max_sessions must clear and absent timezone must not: %+v %+v", n, tz)
	}
}
