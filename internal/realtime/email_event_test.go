package realtime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

func TestEmailReceivedDataIsMetadataOnly(t *testing.T) {
	body := strings.Repeat("héllo wörld\n\t ", 100000) // ~1.4MB
	html := "<p>" + body + "</p>"
	subj := "Subject"
	e := &domain.Email{
		ID: uuid.New(), InboxID: uuid.New(), FromAddress: "a@b.test", ToAddress: "c@d.test",
		Subject: &subj, BodyText: &body, BodyHTML: &html, RawHeaders: map[string]string{"X": body},
		SizeBytes: 12345, HasAttachments: true, ReceivedAt: time.Now(),
	}
	raw, err := json.Marshal(Message{Type: "email.received", Data: NewEmailReceivedData(e)})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 2048 {
		t.Fatalf("event is %d bytes; it must not carry the body", len(raw))
	}
	var decoded struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(raw, &decoded)
	for _, k := range []string{"id", "email_id", "inbox_id", "from_address", "to_address", "subject", "preview", "size_bytes", "has_attachments"} {
		if _, ok := decoded.Data[k]; !ok {
			t.Errorf("payload missing %q (consumers depend on it)", k)
		}
	}
	for _, k := range []string{"body_text", "body_html", "raw_headers"} {
		if _, ok := decoded.Data[k]; ok {
			t.Errorf("payload must not carry %q", k)
		}
	}
	p := decoded.Data["preview"].(string)
	if utf8.RuneCountInString(p) > PreviewMaxRunes || !utf8.ValidString(p) {
		t.Fatalf("preview too long or invalid: %d runes", utf8.RuneCountInString(p))
	}
	if strings.ContainsAny(p, "\n\t") || strings.Contains(p, "  ") {
		t.Fatalf("preview whitespace not collapsed: %q", p[:40])
	}
}

func TestPreview(t *testing.T) {
	cases := map[string]string{
		"":                     "",
		"  hi  there \r\n":     "hi there",
		"a\x00b":               "ab",
		"\xff\xfeok":           "ok",
		strings.Repeat("x", 5): "xxxxx",
	}
	for in, want := range cases {
		if got := Preview(in, 200); got != want {
			t.Errorf("Preview(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Preview("ab cd ef", 4); got != "ab c" {
		t.Errorf("rune cap: got %q", got)
	}
}

func TestNewEmailReceivedData_FromName(t *testing.T) {
	e := &domain.Email{FromAddress: "ada@example.com", RawHeaders: map[string]string{"From": "Ada Lovelace <ada@example.com>"}}
	if got := NewEmailReceivedData(e).FromName; got != "Ada Lovelace" {
		t.Fatalf("FromName = %q", got)
	}
	if got := NewEmailReceivedData(&domain.Email{FromAddress: "a@b.c"}).FromName; got != "" {
		t.Fatalf("FromName without headers = %q", got)
	}
}
