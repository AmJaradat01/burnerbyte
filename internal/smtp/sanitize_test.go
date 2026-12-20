package smtp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"plain":              "plain",
		"nul\x00byte":        "nulbyte",
		"bad\xffutf8":        "bad\uFFFDutf8",
		"\x00\x00":           "",
		"héllo \u202e mixed": "héllo \u202e mixed",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeInbound(t *testing.T) {
	e := &InboundEmail{
		MessageID:   strings.Repeat("é", 600), // 1200 bytes
		From:        strings.Repeat("a", 400) + "@x",
		Subject:     "s\x00",
		BodyHTML:    "<p>\xff</p>",
		Headers:     map[string]string{"X-\x00Key": "v\x00"},
		Attachments: []InboundAttachment{{Filename: "f\x00.txt", ContentType: "text/plain"}},
	}
	sanitizeInbound(e)
	if len(e.MessageID) > 995 || !utf8.ValidString(e.MessageID) {
		t.Fatalf("message id not clipped safely: %d bytes", len(e.MessageID))
	}
	if len(e.From) > 320 || e.Subject != "s" || e.BodyHTML != "<p>\uFFFD</p>" {
		t.Fatalf("fields not sanitised: %+v", e)
	}
	if e.Headers["X-Key"] != "v" || e.Attachments[0].Filename != "f.txt" {
		t.Fatalf("headers/attachments not sanitised: %+v %+v", e.Headers, e.Attachments)
	}
}
