package handler

import (
	"encoding/json"
	"testing"
)

func TestParseAuthMethodLock(t *testing.T) {
	type want struct {
		set  bool
		lock string // "" means nil
		err  bool
	}
	cases := map[string]want{
		``:           {set: false},
		`null`:       {set: true},
		`""`:         {set: true},
		`"any"`:      {set: true},
		`"none"`:     {set: true},
		`"ANY"`:      {set: true},
		`"sso"`:      {set: true, lock: "sso"},
		`"password"`: {set: true, lock: "password"},
		`"Password"`: {set: true, lock: "password"},
		`"ldap"`:     {err: true},
		`5`:          {err: true},
	}
	for raw, w := range cases {
		set, lock, err := parseAuthMethodLock(json.RawMessage(raw))
		if (err != nil) != w.err {
			t.Errorf("%s: err=%v, want err=%v", raw, err, w.err)
			continue
		}
		if w.err {
			continue
		}
		if set != w.set {
			t.Errorf("%s: set=%v, want %v", raw, set, w.set)
		}
		got := ""
		if lock != nil {
			got = *lock
		}
		if got != w.lock {
			t.Errorf("%s: lock=%q, want %q", raw, got, w.lock)
		}
	}
}

// Decoding the request body must keep an explicit null distinguishable from
// an absent field.
func TestUpdateUserBody_NullLockIsPresent(t *testing.T) {
	var body struct {
		AuthMethodLock json.RawMessage `json:"auth_method_lock,omitempty"`
	}
	if err := json.Unmarshal([]byte(`{"auth_method_lock":null}`), &body); err != nil {
		t.Fatal(err)
	}
	if set, lock, _ := parseAuthMethodLock(body.AuthMethodLock); !set || lock != nil {
		t.Fatalf("explicit null must clear the lock (set=%v lock=%v)", set, lock)
	}
	body.AuthMethodLock = nil
	if err := json.Unmarshal([]byte(`{}`), &body); err != nil {
		t.Fatal(err)
	}
	if set, _, _ := parseAuthMethodLock(body.AuthMethodLock); set {
		t.Fatal("absent field must leave the lock unchanged")
	}
}
