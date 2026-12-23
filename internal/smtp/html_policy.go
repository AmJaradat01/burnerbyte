package smtp

import (
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

// htmlSanitizer cleans inbound HTML bodies before they are stored. Call it
// through sanitizeHTML or sanitizeBodyHTML, which bound the inline CSS it
// parses and honour a deadline; never call its Sanitize method on untrusted
// input directly.
var htmlSanitizer = newHTMLPolicy()

// newHTMLPolicy is bluemonday's UGC policy plus a small, explicit set of
// inline CSS properties, so formatted mail (coloured buttons, centred text,
// table layouts, spacing) keeps its look.
//
// Only properties listed here survive, and only when the whole value matches
// that property's pattern. Nothing that can fetch, run code or escape the
// message's box is allowed: no url(), image(), expression(), behavior,
// -moz-binding, @import, position, z-index, background (only
// background-color), content or custom properties. <style> elements and
// their contents are still removed. bluemonday decodes CSS escapes before
// matching, and any value that still carries a backslash, a comment, a
// function other than rgb()/hsl() or a statement delimiter is refused
// outright.
//
// The web app adds its own layers on top: the message is shown in a
// script-less, cross-origin sandboxed iframe whose CSP blocks remote loads
// until the reader allows them.
func newHTMLPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()

	allow := func(re *regexp.Regexp, props ...string) {
		p.AllowStyles(props...).MatchingHandler(cssValue(re)).Globally()
	}

	allow(cssColor, "color", "background-color", "border-color",
		"border-top-color", "border-right-color", "border-bottom-color", "border-left-color")
	allow(cssFontFamily, "font-family")
	allow(cssFontSize, "font-size")
	allow(regexp.MustCompile(`^(normal|bold|bolder|lighter|[1-9]00)$`), "font-weight")
	allow(regexp.MustCompile(`^(normal|italic|oblique)$`), "font-style")
	allow(regexp.MustCompile(`^(normal|`+cssNum+`(`+cssUnit+`)?)$`), "line-height")
	allow(regexp.MustCompile(`^(normal|`+cssLen+`)$`), "letter-spacing", "word-spacing")
	allow(regexp.MustCompile(`^(left|right|center|justify|start|end)$`), "text-align")
	allow(regexp.MustCompile(`^(none|((underline|overline|line-through)\s*){1,3})$`), "text-decoration", "text-decoration-line")
	allow(regexp.MustCompile(`^(none|uppercase|lowercase|capitalize)$`), "text-transform")
	allow(regexp.MustCompile(`^(normal|nowrap|pre|pre-wrap|pre-line)$`), "white-space")
	allow(regexp.MustCompile(`^(baseline|top|middle|bottom|text-top|text-bottom|sub|super|`+cssLen+`)$`), "vertical-align")
	allow(regexp.MustCompile(`^(none|disc|circle|square|decimal|lower-alpha|upper-alpha|lower-roman|upper-roman)$`), "list-style-type")

	allow(cssBox, "margin", "padding")
	allow(cssSide, "margin-top", "margin-right", "margin-bottom", "margin-left",
		"padding-top", "padding-right", "padding-bottom", "padding-left")
	allow(cssSize, "width", "height", "min-width", "max-width", "min-height", "max-height")

	allow(cssBorder, "border", "border-top", "border-right", "border-bottom", "border-left")
	allow(cssBorderWidth, "border-width")
	allow(cssBorderStyles, "border-style")
	allow(cssBox, "border-radius")
	allow(regexp.MustCompile(`^(collapse|separate)$`), "border-collapse")
	allow(regexp.MustCompile(`^`+cssLen+`(\s+`+cssLen+`)?$`), "border-spacing")

	allow(regexp.MustCompile(`^(block|inline|inline-block|none|table|inline-table|table-row|table-cell|table-row-group|table-header-group|table-footer-group|table-column|table-column-group|table-caption|list-item)$`), "display")
	allow(regexp.MustCompile(`^(auto|fixed)$`), "table-layout")

	return p
}

const (
	cssNum  = `(\d+(\.\d+)?|\.\d+)`
	cssUnit = `px|em|rem|%|pt|pc|ex|ch|vw|vh|cm|mm|in`
	cssLen  = `(0|-?` + cssNum + `(` + cssUnit + `))`
	// A colour keyword, hex, or an rgb()/hsl() with numeric arguments only.
	cssColorTok = `(#[0-9a-f]{3,8}|[a-z]{3,20}|rgba?\(\s*[0-9.%\s,/]+\)|hsla?\(\s*[0-9.%\s,/deg]+\))`
	cssStyleTok = `(none|hidden|solid|dashed|dotted|double|groove|ridge|inset|outset)`
	cssWidthTok = `(thin|medium|thick|` + cssLen + `)`
)

var (
	cssColor      = regexp.MustCompile(`^` + cssColorTok + `$`)
	cssFontFamily = regexp.MustCompile(`^[a-z0-9 ,'"-]{1,200}$`)
	cssFontSize   = regexp.MustCompile(`^(xx-small|x-small|small|medium|large|x-large|xx-large|smaller|larger|` + cssLen + `)$`)
	cssSide       = regexp.MustCompile(`^(auto|` + cssLen + `)$`)
	cssBox        = regexp.MustCompile(`^(auto|` + cssLen + `)(\s+(auto|` + cssLen + `)){0,3}$`)
	cssSize       = regexp.MustCompile(`^(auto|none|` + cssLen + `)$`)
	// Up to three tokens (width, style, colour) in any order.
	cssBorder       = regexp.MustCompile(`^(` + cssWidthTok + `|` + cssStyleTok + `|` + cssColorTok + `)(\s+(` + cssWidthTok + `|` + cssStyleTok + `|` + cssColorTok + `)){0,2}$`)
	cssBorderWidth  = regexp.MustCompile(`^` + cssWidthTok + `(\s+` + cssWidthTok + `){0,3}$`)
	cssBorderStyles = regexp.MustCompile(`^` + cssStyleTok + `(\s+` + cssStyleTok + `){0,3}$`)
)

// cssValue wraps a per-property pattern with checks that hold for every
// property, so one loose pattern cannot let through a construct that loads
// or runs anything. bluemonday passes the value lower-cased with CSS
// escapes already decoded.
func cssValue(re *regexp.Regexp) func(string) bool {
	return func(v string) bool {
		v = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "!important"))
		if v == "" || len(v) > 200 {
			return false
		}
		if strings.ContainsAny(v, "\\;{}<>@*!&") {
			return false
		}
		for _, bad := range []string{"url", "image", "expression", "javascript", "vbscript", "attr(", "var(", "calc(", "env("} {
			if strings.Contains(v, bad) {
				return false
			}
		}
		return re.MatchString(v)
	}
}
