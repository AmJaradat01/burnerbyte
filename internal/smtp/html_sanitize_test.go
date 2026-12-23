package smtp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Adversarial inline-CSS shapes. Before the style bounds, the first took
// about 70 s at 800 KB (douceur's declaration parser is quadratic).
func adversarialHTML(shape string, size int) string {
	switch shape {
	case "one huge declaration":
		return `<div style="color: ` + strings.Repeat("a ", size/2) + `">x</div>`
	case "many declarations":
		return `<div style="` + strings.Repeat("color: red; ", size/12) + `">x</div>`
	case "many mid-size styles":
		style := strings.Repeat("a ", 900) // 1.8 KiB, under the per-attribute cap
		el := `<p style="color: ` + style + `">x</p>`
		return strings.Repeat(el, size/len(el))
	case "deep nesting":
		el := `<div style="color: red; margin: 0 auto; padding: 4px">`
		n := size / len(el)
		return strings.Repeat(el, n) + "x" + strings.Repeat("</div>", n)
	}
	panic("unknown shape " + shape)
}

var adversarialShapes = []string{"one huge declaration", "many declarations", "many mid-size styles", "deep nesting"}

// TestSanitizeHTML_AdversarialCSSIsBounded sanitises each adversarial shape
// at 1 MiB and 4 MiB. Each must finish far below the old cost (the ceiling
// is generous so a slow CI machine does not flake), and quadrupling the
// input must not cost much more than four times as long.
//
// Without -race on a laptop-class CPU: 1 MiB takes 10-110 ms and 4 MiB
// 20-115 ms. The mid-size-styles shape is flat because the per-message style
// budget, not the input size, bounds how much CSS is parsed.
func TestSanitizeHTML_AdversarialCSSIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	for _, shape := range adversarialShapes {
		t.Run(shape, func(t *testing.T) {
			small := timeSanitize(t, adversarialHTML(shape, 1<<20))
			large := timeSanitize(t, adversarialHTML(shape, 4<<20))
			t.Logf("1 MiB: %v, 4 MiB: %v", small, large)
			// The race detector slows the CSS parser roughly 25x.
			ceiling := 2 * time.Second
			if raceEnabled {
				ceiling *= 10
			}
			if small > ceiling || large > 4*ceiling {
				t.Fatalf("sanitising took %v (1 MiB) and %v (4 MiB); want bounded, linear cost", small, large)
			}
			// Quadratic growth would be 16x. Allow noise on top of 4x, with a
			// floor so very fast runs do not compare jitter.
			if large > 50*time.Millisecond && large > 10*small {
				t.Fatalf("4x the input cost %.1fx the time (%v vs %v); want roughly linear", float64(large)/float64(small), large, small)
			}
		})
	}
}

func timeSanitize(t *testing.T, in string) time.Duration {
	t.Helper()
	start := time.Now()
	if _, err := sanitizeHTML(context.Background(), in); err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	return time.Since(start)
}

// TestSanitizeHTML_OneMiBStyleUnder100ms is the audit's regression bound: a
// single 1 MiB style attribute (70 s before the fix) is dropped in a
// linear pass.
func TestSanitizeHTML_OneMiBStyleUnder100ms(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	in := adversarialHTML("one huge declaration", 1<<20)
	best := time.Hour
	for i := 0; i < 3; i++ { // best of three, against scheduler noise
		if d := timeSanitize(t, in); d < best {
			best = d
		}
	}
	// -race slows the tokenizer down several times over.
	limit := 100 * time.Millisecond
	if raceEnabled {
		limit = time.Second
	}
	if best > limit {
		t.Fatalf("1 MiB style attribute took %v, want under %v", best, limit)
	}
}

func TestBoundStyles_Caps(t *testing.T) {
	ctx := context.Background()

	long := strings.Repeat("a", maxStyleAttrBytes+1)
	out, err := boundStyles(ctx, `<p class="k" style="`+long+`" title="t">x</p><p style="color: red">y</p>`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, long) {
		t.Fatal("oversized style attribute was kept")
	}
	if !strings.Contains(out, `class="k"`) || !strings.Contains(out, `title="t"`) || !strings.Contains(out, ">x</p>") {
		t.Fatalf("other attributes or content were lost: %q", out)
	}
	// An oversized attribute ends style keeping for the rest of the message.
	if strings.Contains(out, "color: red") {
		t.Fatalf("style after an oversized one was kept: %q", out)
	}

	// Short styles are kept, byte for byte, until the per-message budget.
	style := strings.Repeat("b", 1000)
	el := `<P STYLE="` + style + `">z</P>`
	n := maxStyleBytesPerMessage/len(style) + 10
	out, err = boundStyles(ctx, strings.Repeat(el, n))
	if err != nil {
		t.Fatal(err)
	}
	kept := strings.Count(out, style)
	if want := maxStyleBytesPerMessage / len(style); kept != want {
		t.Fatalf("kept %d styles, want %d (the per-message budget)", kept, want)
	}
	if !strings.HasPrefix(out, el) {
		t.Fatalf("untouched tag was rewritten: %q", out[:40])
	}
	if strings.Count(out, ">z</") != n {
		t.Fatal("elements were lost along with their styles")
	}
}

// TestBoundStyles_KeepsRawTextAndComments checks that the pre-pass does not
// change how the rest of the document tokenizes: script and style contents
// and comments pass through unchanged for bluemonday to remove.
func TestBoundStyles_KeepsRawTextAndComments(t *testing.T) {
	in := `<!-- c --><style>p{color:red}</style><script>var s = "<p style='x'>";</script><textarea><b style="` +
		strings.Repeat("a", maxStyleAttrBytes+1) + `"></textarea><p>ok</p>`
	out, err := boundStyles(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("raw text, comments or textarea content changed:\n got %q\nwant %q", out, in)
	}
	clean, err := sanitizeHTML(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(clean, "<script") || strings.Contains(clean, "<style") || strings.Contains(clean, "color:red") {
		t.Fatalf("sanitised output kept script or style: %q", clean)
	}
}

func TestSanitizeHTML_HonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in := strings.Repeat(`<p style="color: red">x</p>`, 10000)
	if _, err := sanitizeHTML(ctx, in); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	// A deadline that expires mid-run stops it well before it would finish.
	big := strings.Repeat(`<p style="color: red; margin: 0">x</p>`, 1<<18) // ~10 MiB
	ctx, cancel = context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if _, err := sanitizeHTML(ctx, big); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

// TestSanitizeBodyHTML_NeverFails covers the fallbacks: when the styled
// policy cannot finish, the body is sanitised without styles; when nothing
// can run, it is stored as escaped text. It never returns markup that was
// not sanitised, and never an error that would make the spool retry.
func TestSanitizeBodyHTML_NeverFails(t *testing.T) {
	in := `<p style="color: red" onclick="alert(1)">hi</p><script>alert(2)</script>`

	if got := sanitizeBodyHTML(context.Background(), in, time.Minute); !strings.Contains(got, `style="color: red"`) || strings.Contains(got, "onclick") {
		t.Fatalf("styled policy: %q", got)
	}

	done, cancel := context.WithCancel(context.Background())
	cancel()
	got := sanitizeBodyHTML(done, in, time.Minute)
	if want := "<pre>&lt;p style=&#34;color: red&#34; onclick=&#34;alert(1)&#34;&gt;hi&lt;/p&gt;&lt;script&gt;alert(2)&lt;/script&gt;</pre>"; got != want {
		t.Fatalf("escaped fallback:\n got %q\nwant %q", got, want)
	}
}

func TestSanitizeBodyHTML_StyleFreeFallback(t *testing.T) {
	// The style-free policy runs without the pre-pass, so a budget too short
	// for the styled run but long enough for the plain one is hard to set up
	// deterministically. Check the plain fallback policy itself instead.
	out, err := sanitizeHTMLWith(context.Background(), plainHTMLSanitizer, `<p style="color: red" onclick="x()">hi</p>`, false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "<p>hi</p>" {
		t.Fatalf("plain policy: %q", out)
	}
}

// TestServer_SanitisesOncePerMessage checks that the spool worker sanitises
// a multi-recipient message once and hands every recipient the same,
// already-clean body.
func TestServer_SanitisesOncePerMessage(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{}
	s := newTestServer(t, dir, p, nil)
	stop := runServer(t, s)
	defer stop()

	msg := "From: a@b.test\r\nSubject: s\r\nContent-Type: text/html\r\n\r\n" +
		`<p style="color: red" onclick="x()">hi</p>` + "\r\n"
	rcpts := []string{"one@ok.test", "two@ok.test", "three@ok.test"}
	if _, err := s.Accept("a@b.test", rcpts, []byte(msg), "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })

	for _, r := range rcpts {
		if n := p.count(r); n != 1 {
			t.Fatalf("%s got %d copies", r, n)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.stored) != len(rcpts) {
		t.Fatalf("stored %d copies, want %d", len(p.stored), len(rcpts))
	}
	for i, e := range p.stored {
		if !e.htmlSanitized {
			t.Fatalf("copy %d: body not marked sanitised", i)
		}
		if strings.Contains(e.BodyHTML, "onclick") || !strings.Contains(e.BodyHTML, `style="color: red"`) {
			t.Fatalf("copy %d: body %q", i, e.BodyHTML)
		}
		if e.BodyHTML != p.stored[0].BodyHTML {
			t.Fatalf("copy %d: body differs from the first copy", i)
		}
	}
}

// TestServer_SanitiserTimeoutDoesNotRetry: a body the sanitiser cannot
// finish in time is still delivered (as escaped text), so the message leaves
// the spool instead of being retried for days.
func TestServer_SanitiserTimeoutDoesNotRetry(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProcessor{}
	s := newTestServer(t, dir, p, nil)
	s.sanitizeTimeout = time.Nanosecond
	stop := runServer(t, s)
	defer stop()

	msg := "From: a@b.test\r\nSubject: s\r\nContent-Type: text/html\r\n\r\n" +
		strings.Repeat(`<p style="color: red">hi</p>`, 1000) + "<script>x()</script>\r\n"
	if _, err := s.Accept("a@b.test", []string{"x@ok.test"}, []byte(msg), "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return p.count("x@ok.test") == 1 })
	waitFor(t, func() bool { return spoolCount(t, dir) == 0 })

	p.mu.Lock()
	body := p.stored[0].BodyHTML
	p.mu.Unlock()
	if !strings.HasPrefix(body, "<pre>&lt;p style=") || strings.Contains(body, "<script") {
		t.Fatalf("fallback body is not escaped text: %.80q", body)
	}
}

// BenchmarkSanitizeHTML measures the adversarial shapes at 1 MiB and 4 MiB.
// Run with: go test ./internal/smtp -run '^$' -bench SanitizeHTML -benchtime 3x
func BenchmarkSanitizeHTML(b *testing.B) {
	for _, shape := range adversarialShapes {
		for _, size := range []int{1 << 20, 4 << 20} {
			in := adversarialHTML(shape, size)
			b.Run(fmt.Sprintf("%s/%dMiB", strings.ReplaceAll(shape, " ", "_"), size>>20), func(b *testing.B) {
				b.SetBytes(int64(len(in)))
				for i := 0; i < b.N; i++ {
					if _, err := sanitizeHTML(context.Background(), in); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
