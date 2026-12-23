package smtp

import (
	"context"
	"html"
	"strings"
	"testing"
)

// sanitize runs the production path (style bounds, then the policy).
func sanitize(t *testing.T, in string) string {
	t.Helper()
	out, err := sanitizeHTML(context.Background(), in)
	if err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	return out
}

// styleOf sanitises a <p> carrying the given inline style and returns what
// is left of the style attribute, entity-decoded ("" when it was removed).
func styleOf(t *testing.T, style string) string {
	t.Helper()
	out := sanitize(t, `<p style="`+style+`">x</p>`)
	i := strings.Index(out, `style="`)
	if i < 0 {
		return ""
	}
	rest := out[i+len(`style="`):]
	return html.UnescapeString(rest[:strings.IndexByte(rest, '"')])
}

func TestHTMLPolicy_StripsDangerousCSS(t *testing.T) {
	cases := map[string]string{
		"url":                      "background-color: url(https://t.example/p.gif)",
		"url in shorthand":         "background: #fff url(https://t.example/p.gif)",
		"background-image":         "background-image: url(https://t.example/p.gif)",
		"url hidden in border":     "border: 1px solid url(x)",
		"list-style-image":         "list-style-image: url(https://t.example/p.gif)",
		"image-set":                "background-color: image-set(x 1x)",
		"expression":               "width: expression(alert(1))",
		"expression in color":      "color: expression(alert(1))",
		"javascript url":           "color: javascript:alert(1)",
		"escaped url":              `color: \75 rl(https://t.example/p.gif)`,
		"escaped url no space":     `background-color: \000075rl(x)`,
		"escaped expression":       `width: \65 xpression(alert(1))`,
		"entity escaped backslash": `color: &#92;75 rl(x)`,
		"stray backslash":          `color: re\d`,
		"position fixed":           "position: fixed",
		"position absolute":        "position: absolute; top: 0; left: 0",
		"z-index":                  "z-index: 9999",
		"behavior":                 "behavior: url(x.htc)",
		"moz binding":              "-moz-binding: url(x.xml#xss)",
		"import":                   "@import 'https://t.example/x.css'",
		"comment":                  "color: re/**/d",
		"content":                  "content: 'x'",
		"custom property":          "--x: red",
		"var":                      "color: var(--x)",
		"calc":                     "width: calc(100% - 1px)",
		"attr":                     "width: attr(data-w)",
		"html in value":            "color: red<script>",
		"display contents":         "display: contents",
		"overlong value":           "font-family: " + strings.Repeat("a", 300),
		"rgb with url":             "color: rgb(url(x))",
	}
	for name, style := range cases {
		t.Run(name, func(t *testing.T) {
			got := styleOf(t, style)
			low := strings.ToLower(got)
			for _, bad := range []string{"url", "expression", "javascript", "position", "binding", "behavior", "import", "z-index", `\`, "var(", "calc(", "attr("} {
				if strings.Contains(low, bad) {
					t.Fatalf("style %q kept %q in %q", style, bad, got)
				}
			}
			if got != "" {
				t.Fatalf("style %q should be removed entirely, got %q", style, got)
			}
		})
	}
}

func TestHTMLPolicy_KeepsSafeCSS(t *testing.T) {
	cases := []string{
		"color: #1a1a1a",
		"color: red",
		"color: rgb(37, 99, 235)",
		"background-color: rgba(0, 0, 0, 0.05)",
		"background-color: hsl(220 90% 56%)",
		"font-family: 'Helvetica Neue', Arial, sans-serif",
		"font-size: 14px",
		"font-size: 1.25em",
		"font-weight: 600",
		"font-style: italic",
		"line-height: 1.5",
		"text-align: center",
		"text-decoration: underline",
		"text-transform: uppercase",
		"letter-spacing: 0.5px",
		"margin: 0 auto",
		"margin-top: 24px",
		"padding: 12px 24px",
		"padding-left: 0",
		"border: 1px solid #e5e7eb",
		"border-bottom: 2px dashed",
		"border-radius: 6px",
		"border-collapse: collapse",
		"width: 100%",
		"max-width: 600px",
		"height: auto",
		"display: block",
		"display: none",
		"display: inline-block",
		"display: table-cell",
		"table-layout: fixed",
		"vertical-align: middle",
		"white-space: nowrap",
	}
	for _, style := range cases {
		t.Run(style, func(t *testing.T) {
			if got := styleOf(t, style); got != style {
				t.Fatalf("style %q became %q", style, got)
			}
		})
	}
}

func TestHTMLPolicy_FiltersPerDeclaration(t *testing.T) {
	got := styleOf(t, "color: #fff; position: fixed; background-color: #2563eb; background-image: url(x); padding: 8px")
	if want := "color: #fff; background-color: #2563eb; padding: 8px"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestHTMLPolicy_StillStripsActiveContent(t *testing.T) {
	in := `<style>body{background:url(https://t.example/p.gif)}</style>` +
		`<script>alert(1)</script><a href="javascript:alert(1)" onclick="x()">a</a>` +
		`<img src="https://t.example/p.gif" onerror="x()"><table><tr><td style="padding: 4px">c</td></tr></table>`
	out := sanitize(t, in)
	for _, bad := range []string{"<style", "background:url", "<script", "alert(1)", "javascript:", "onclick", "onerror"} {
		if strings.Contains(out, bad) {
			t.Errorf("sanitised output kept %q: %s", bad, out)
		}
	}
	if !strings.Contains(out, `<td style="padding: 4px">`) {
		t.Errorf("table cell styling lost: %s", out)
	}
}
