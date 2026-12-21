package service

import (
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func ptr[T any](v T) *T { return &v }

func TestAdminUserUpdate_ApplySetsAndClears(t *testing.T) {
	user := &domain.User{
		DisplayName: "Old", MaxSessions: ptr(3), Timezone: ptr("Europe/Berlin"),
		DateFormat: ptr("DD/MM/YYYY"), TimeFormat: ptr("12h"),
	}

	// Absent fields change nothing.
	AdminUserUpdate{}.apply(user)
	if *user.MaxSessions != 3 || *user.Timezone != "Europe/Berlin" {
		t.Fatalf("empty update changed the user: %+v", user)
	}

	// Explicit clears restore the platform default (nil).
	AdminUserUpdate{
		MaxSessions: Nullable[int]{Set: true},
		Timezone:    Nullable[string]{Set: true},
		DateFormat:  Nullable[string]{Set: true},
		TimeFormat:  Nullable[string]{Set: true},
	}.apply(user)
	if user.MaxSessions != nil || user.Timezone != nil || user.DateFormat != nil || user.TimeFormat != nil {
		t.Fatalf("clear did not reset overrides: %+v", user)
	}

	AdminUserUpdate{
		DisplayName: ptr("New"),
		MaxSessions: Nullable[int]{Set: true, Value: ptr(7)},
		Timezone:    Nullable[string]{Set: true, Value: ptr("America/New_York")},
		DateFormat:  Nullable[string]{Set: true, Value: ptr("MM/DD/YYYY")},
		TimeFormat:  Nullable[string]{Set: true, Value: ptr("24h")},
	}.apply(user)
	if user.DisplayName != "New" || *user.MaxSessions != 7 || *user.Timezone != "America/New_York" ||
		*user.DateFormat != "MM/DD/YYYY" || *user.TimeFormat != "24h" {
		t.Fatalf("set did not apply: %+v", user)
	}
}

func TestAdminUserUpdate_Validate(t *testing.T) {
	ok := []AdminUserUpdate{
		{},
		{MaxSessions: Nullable[int]{Set: true}},
		{MaxSessions: Nullable[int]{Set: true, Value: ptr(1)}},
		{MaxSessions: Nullable[int]{Set: true, Value: ptr(100)}},
		{Timezone: Nullable[string]{Set: true, Value: ptr("UTC")}},
		{Timezone: Nullable[string]{Set: true}},
		{DateFormat: Nullable[string]{Set: true, Value: ptr("YYYY-MM-DD")}},
		{TimeFormat: Nullable[string]{Set: true, Value: ptr("12h")}},
	}
	for i, u := range ok {
		if err := u.Validate(); err != nil {
			t.Errorf("ok[%d]: %v", i, err)
		}
	}
	bad := []AdminUserUpdate{
		{DisplayName: ptr("")},
		{MaxSessions: Nullable[int]{Set: true, Value: ptr(0)}},
		{MaxSessions: Nullable[int]{Set: true, Value: ptr(101)}},
		{Timezone: Nullable[string]{Set: true, Value: ptr("Mars/Olympus")}},
		{Timezone: Nullable[string]{Set: true, Value: ptr("Local")}},
		{DateFormat: Nullable[string]{Set: true, Value: ptr("DD.MM.YY")}},
		{TimeFormat: Nullable[string]{Set: true, Value: ptr("AM/PM")}},
	}
	for i, u := range bad {
		if err := u.Validate(); err == nil {
			t.Errorf("bad[%d]: expected an error", i)
		}
	}
}
