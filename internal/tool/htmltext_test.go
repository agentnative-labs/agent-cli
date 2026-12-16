package tool

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHTMLToText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"title first", "<html><head><title> My  Page </title><meta charset=utf-8></head><body><p>Hello</p></body></html>", "My Page\n\nHello"},
		{"head without end tag", "<head><title>T</title><style>p{}</style><body>text", "T\n\ntext"},
		{"head ended by paragraph", "<head><title>T</title><p>text", "T\n\ntext"},
		{"minified head without end tag", "<html><head><title>T</title><div>x</div>", "T\n\nx"},
		{"head noscript keeps head", "<head><noscript><img src=p></noscript><meta x>head text</head>body", "body"},
		{"long link target dropped", `<a href="/` + strings.Repeat("x", linkMaxLen) + `">long</a>`, "long"},
		{"headings", "<h1>Top</h1><h3>Sub</h3>para", "# Top\n\n### Sub\n\npara"},
		{"lists", "<ul><li>one</li><li>two</li></ul><ol><li>three</ol>", "- one\n- two\n- three"},
		{"absolute link", `<a href="https://x.dev/a">docs</a>`, "docs (https://x.dev/a)"},
		{"relative link", `<a href="../b?q=1&amp;r=2">next</a>`, "next (https://site.test/b?q=1&r=2)"},
		{"link same as text", `<a href="https://x.dev/">https://x.dev/</a>`, "https://x.dev/"},
		{"raw link same as text", `<a href="/about">/about</a>`, "/about"},
		{"javascript link dropped", `<a href="javascript:alert(1)">click</a>`, "click"},
		{"mailto link dropped", `<a href='mailto:a@b.c'>mail</a>`, "mail"},
		{"anchor link dropped", `<a href="#top">top</a>`, "top"},
		{"empty link text", `<a href="/x"><img src=a.png></a>after`, "after"},
		{"unquoted href", `<a href=/x class=y>x page</a>`, "x page (https://site.test/x)"},
		{"script style removed", "a<script>if (a < b) { document.write('</div>') }</script>b<style>.x{}</style>c", "abc"},
		{"script closing case", "a<SCRIPT>x</Script >b", "ab"},
		{"hidden blocks", "a<noscript>enable js</noscript><template><p>t</p></template><svg><title>icon</title><path/></svg>b", "ab"},
		{"self-closing svg", "a<svg/>b", "ab"},
		{"entities", "<p>Fish &amp; chips &lt;3 &eacute;t&#233; &#x41;</p>", "Fish & chips <3 été A"},
		{"whitespace collapsed", "<p>  a \n\t b  </p>  <p>c</p>", "a b\n\nc"},
		{"pre kept", "<pre>  x  y\n\n\n  z</pre>after", "x  y\n\n\n  z\nafter"},
		{"br and blank lines", "a<br>b<br><br><br><br>c", "a\nb\n\nc"},
		{"comments dropped", "a<!-- <p>hidden</p> -->b<!DOCTYPE html>c", "abc"},
		{"table cells", "<table><tr><td>a</td><td>b</td></tr><tr><th>c</th></tr></table>", "a b\nc"},
		{"inline tags", "<p>a <b>bold</b> and <i>it</i>.</p>", "a bold and it."},
		{"less-than in text", "1 < 2 and 3 <= 4", "1 < 2 and 3 <= 4"},
		{"unterminated tag", "before<div class='x", "before"},
		{"unterminated comment", "before<!-- never closed <p>x</p>", "before"},
		{"unterminated script", "a<script>while(1){}", "a"},
		{"gt in quoted attribute", `<a href="/q?a>b" title='x>y'>link</a>`, "link (https://site.test/q?a>b)"},
		{"nested links", `<a href="/1">one<a href="/2">two</a>`, "one (https://site.test/1)two (https://site.test/2)"},
		{"stray end tags", "</p></div></a>x</svg>y</div>z", "xy\nz"},
		{"no markup", "plain", "plain"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := url.Parse("https://site.test/dir/page")
			if got, cut := htmlToText(tc.in, base, fetchMaxBody); got != tc.want || cut {
				t.Fatalf("htmlToText(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestHTMLToTextLargeMalformedInputIsFast(t *testing.T) {
	const reps = 200_000
	base, _ := url.Parse("https://site.test/dir/page")
	for _, in := range []string{
		strings.Repeat(`<a href="x">`, reps),
		strings.Repeat("<script></scrip", reps),
		strings.Repeat("<pre>\n\n\n<br>", reps),
		strings.Repeat("<<<!", reps),
		strings.Repeat(`<p a="`, reps),
		strings.Repeat("<li>&amp; x ", reps),
	} {
		start := time.Now()
		_, _ = htmlToText(in, base, fetchMaxBody)
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("%d bytes took %s", len(in), d)
		}
	}
}

// Every link appends its target, which a long base URL makes far longer than the link itself.
func TestHTMLToTextLinkAmplificationBounded(t *testing.T) {
	base, _ := url.Parse("https://site.test/" + strings.Repeat("d/", (linkMaxLen-50)/2))
	in := strings.Repeat(`<a href=x>y</a>`, 200_000)
	start := time.Now()
	out, cut := htmlToText(in, base, len(in))
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}
	if len(out) > len(in) || !cut {
		t.Fatalf("%d bytes from %d, cut %v", len(out), len(in), cut)
	}
	if !strings.HasPrefix(out, "y ("+base.String()+"x)") {
		t.Fatalf("links not resolved: %.200q", out)
	}
}

func TestHTMLToTextCutOnCharacterBoundary(t *testing.T) {
	out, cut := htmlToText("<p>ééé</p>", nil, 3)
	if out != "é" || !cut {
		t.Fatalf("got %q, cut %v", out, cut)
	}
}
