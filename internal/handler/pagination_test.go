package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func TestParsePagination(t *testing.T) {
	cases := []struct {
		query        string
		page, perPag int
	}{
		{"", 1, 20},
		{"?page=3&per_page=50", 3, 50},
		{"?per_page=100", 1, 100},
		// Oversized requests are clamped, not reset to the default: the
		// teams page asks for 200 and used to receive 20.
		{"?per_page=200", 1, 100},
		{"?per_page=100000", 1, 100},
		{"?per_page=0", 1, 20},
		{"?per_page=-5", 1, 20},
		{"?per_page=abc", 1, 20},
		{"?page=0", 1, 20},
		{"?page=-1&per_page=101", 1, 100},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/x"+c.query, nil)
		page, perPage := parsePagination(r)
		if page != c.page || perPage != c.perPag {
			t.Errorf("%q: got page=%d per_page=%d, want %d/%d", c.query, page, perPage, c.page, c.perPag)
		}
	}
}

func TestPaginatedResponseTotals(t *testing.T) {
	resp := paginatedResponse([]int{1, 2}, 201, 2, 100)
	if resp["total"] != 201 || resp["total_pages"] != 3 || resp["page"] != 2 || resp["per_page"] != 100 {
		t.Fatalf("unexpected envelope: %#v", resp)
	}
	var nilSlice []int
	empty := paginatedResponse(nilSlice, 0, 1, 20)
	if empty["total_pages"] != 0 {
		t.Fatalf("empty list total_pages = %v", empty["total_pages"])
	}
	if d, ok := empty["data"].([]any); !ok || len(d) != 0 {
		t.Fatalf("nil slice must serialise as [], got %#v", empty["data"])
	}
}

func TestFullListResponse(t *testing.T) {
	resp := fullListResponse([]domain.Invite{{}, {}, {}})
	if resp["total"] != 3 || resp["total_pages"] != 1 || resp["page"] != 1 || resp["per_page"] != 3 {
		t.Fatalf("unexpected envelope: %#v", resp)
	}
	empty := fullListResponse([]domain.Invite{})
	if empty["total"] != 0 || empty["total_pages"] != 0 {
		t.Fatalf("unexpected empty envelope: %#v", empty)
	}
}

func TestClampPerPage(t *testing.T) {
	for in, want := range map[int]int{-1: 20, 0: 20, 1: 1, 99: 99, 100: 100, 101: 100, 500: 100} {
		if got := domain.ClampPerPage(in); got != want {
			t.Errorf("ClampPerPage(%d) = %d, want %d", in, got, want)
		}
	}
}
