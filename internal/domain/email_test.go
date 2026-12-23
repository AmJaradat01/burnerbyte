package domain

import (
	"testing"

	"github.com/google/uuid"
)

func newID() uuid.UUID { return uuid.New() }

func TestSenderDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"ada@example.com":                   "",
		"<ada@example.com>":                 "",
		"Ada Lovelace <ada@example.com>":    "Ada Lovelace",
		`"Lovelace, Ada" <ada@example.com>`: "Lovelace, Ada",
		"البنك الأهلي <otp@bank.example>":   "البنك الأهلي",
		"GitHub [bot] <noreply@github.com>": "GitHub [bot]",
		"Broken Name <no-closing-bracket":   "Broken Name",
		"  Spaced  <s@x.example>  ":         "Spaced",
	} {
		if got := SenderDisplayName(in); got != want {
			t.Errorf("SenderDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewBulkResult(t *testing.T) {
	a, b, c, d := newID(), newID(), newID(), newID()
	res := NewBulkResult("delete", []uuid.UUID{a, b, c, d}, map[uuid.UUID]BulkItemResult{
		a: {Status: BulkOK}, b: {Status: BulkForbidden}, d: {Status: BulkFailed, Error: "x"},
	})
	if res.OK != 1 || res.Forbidden != 1 || res.NotFound != 1 || res.Failed != 1 || res.Results[2].Status != BulkNotFound || res.Results[3].Error != "x" {
		t.Fatalf("%+v", res)
	}
	if got := UniqueIDs([]uuid.UUID{a, b, a, c, b}); len(got) != 3 || got[0] != a || got[2] != c {
		t.Fatalf("UniqueIDs = %v", got)
	}
}
