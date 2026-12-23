package handler

import (
	"mime"
	"testing"
)

func TestAttachmentDisposition(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"report.csv", "report.csv"},
		{"تقرير.pdf", "تقرير.pdf"},
		{`a"b.txt`, `a"b.txt`},
		{"../../etc/passwd", ".._.._etc_passwd"},
		{"line\r\nbreak.txt", "line__break.txt"},
		{"", "attachment"},
		{"  ", "attachment"},
	} {
		got := attachmentDisposition(tc.in)
		typ, params, err := mime.ParseMediaType(got)
		if err != nil || typ != "attachment" || params["filename"] != tc.want {
			t.Errorf("attachmentDisposition(%q) = %q (parsed %q %v, %v), want filename %q", tc.in, got, typ, params, err, tc.want)
		}
	}
}
