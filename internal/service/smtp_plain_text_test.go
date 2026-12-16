package service

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One case for each rule of the text part: what a reader sees in the HTML, in lines.
func TestPlainTextFromHTML_Rules(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		// What is visible
		{"a plain paragraph", `<p>Hello there</p>`, "Hello there"},
		{"style, script, head, title and comments are not read",
			`<html><head><title>The title</title><style>p{color:red}</style><script>var x = "script text";</script></head>` +
				`<body><!-- a comment --><style>.a{}</style><p>Body</p><script>alert(1)</script><noscript>no script text</noscript></body></html>`,
			"Body"},
		{"hidden preview text, display:none", `<div style="display:none;font-size:1px;max-height:0px;">Preview text</div><p>Shown</p>`, "Shown"},
		{"hidden preview text, display: none !important, in capitals", `<div style="COLOR:red; Display : None !important">Preview</div><p>Shown</p>`, "Shown"},
		{"a button only Outlook hides is read", `<!--[if mso]><v:rect href="https://example.com/x">Play</v:rect><![endif]--><a style="color:#fff;mso-hide:all" href="https://example.com/x">Play</a>`, "Play: https://example.com/x"},
		{"hidden by its height", `<div style="max-height:0;overflow:hidden">Preview</div><p>Shown</p>`, "Shown"},
		{"hidden by its opacity", `<div style="opacity: 0.0">Preview</div><p style="opacity:0.8">Shown</p><p style="max-height:0.5em">Also</p>`, "Shown\n\nAlso"},
		{"an address with a line break in it", "<a href=\"https://example.com/a\n\tb\">Go</a>", "Go: https://example.com/ab"},
		{"hidden by visibility", `<span style="visibility:hidden">Invisible</span><p>Shown</p>`, "Shown"},
		{"hidden attribute", `<p hidden>Hidden</p><p>Shown</p>`, "Shown"},
		{"what is hidden takes what is inside it", `<div style="display:none"><p>One</p><a href="https://example.com/x">Two</a></div><p>Shown</p>`, "Shown"},
		{"display:none-ish styles that are not hidden are read", `<p style="display:nonexistent">Shown</p><p style="mso-hide:none">Also</p>`, "Shown\n\nAlso"},
		{"the tracking pixel is nothing",
			`<p>Hello</p><table><tr><td><img src="https://track.example.com/t/abc" alt="" width="1" height="1" style="display:block"></td></tr></table>`, "Hello"},
		{"a pixel with an alt is still nothing", `<p>Hello</p><img src="https://track.example.com/t/abc" alt="pixel" width="1" height="1">`, "Hello"},
		{"an image is nothing", `<p>Hello</p><img src="https://example.com/a.png" alt="A picture">`, "Hello"},
		{"invisible padding characters are nothing", "<p>Hi\u200c\u200b\u00ad there</p><div>\u200c\u00a0\u200c\u00a0</div><p>Bye</p>", "Hi there\n\nBye"},

		// Lines
		{"paragraphs are separated by an empty line", `<p>One</p><p>Two</p>`, "One\n\nTwo"},
		{"headings are separated by an empty line", `<h1>Title</h1><p>Text</p><h2>Sub</h2><p>More</p>`, "Title\n\nText\n\nSub\n\nMore"},
		{"br is a line break", `One<br>Two<br/>Three`, "One\nTwo\nThree"},
		{"two br leave an empty line, four leave one", `One<br><br>Two<br><br><br><br>Three`, "One\n\nTwo\n\nThree"},
		{"table cells and rows are lines", `<table><tr><td>A</td><td>B</td></tr><tr><td>C</td></tr></table>`, "A\nB\nC"},
		{"divs are lines", `<div>One</div><div>Two</div>`, "One\nTwo"},
		{"never more than one empty line in a row",
			`<p>One</p><p></p><p>&nbsp;</p><div><br><br><br></div><table><tr><td>&nbsp;</td></tr></table><p>Two</p>`, "One\n\nTwo"},
		{"no empty line at the start or the end", `<br><br><p>One</p><br><br>`, "One"},
		{"white space inside text is one space", "<p>One \n\t  two\n</p>", "One two"},
		{"inline tags do not break the line", `<p>Hello <b>big</b> <i>wide</i> world<span>!</span></p>`, "Hello big wide world!"},
		{"a list is dashes", `<ul><li>One</li><li>Two <b>bold</b></li></ul><p>After</p>`, "- One\n- Two bold\n\nAfter"},
		{"an ordered list is dashes too", `<ol><li>First</li><li>Second</li></ol>`, "- First\n- Second"},
		{"a list item with a paragraph inside", `<ul><li><p>One</p></li><li><p>Two</p></li></ul>`, "- One\n\n- Two"},
		{"an empty list item has no dash", `<ul><li></li><li>One</li></ul>`, "- One"},

		// Entities
		{"entities are decoded", `<p>Tom &amp; Jerry &lt;3 caf&eacute; &#8364;5 &quot;q&quot; &nbsp;x</p>`, `Tom & Jerry <3 café €5 "q" x`},
		{"text with a plain ampersand", `<p>R&D and a < b</p>`, "R&D and a < b"},

		// Links
		{"a link is text, a colon and the address", `<p><a href="https://example.com/offer">See the offer</a></p>`, "See the offer: https://example.com/offer"},
		{"a link inside a sentence", `<p>Read <a href="https://example.com/a">the guide</a> now.</p>`, "Read the guide: https://example.com/a now."},
		{"the address of a link is the one in the HTML, entities decoded", `<a href="https://example.com/p?a=1&amp;b=2#top">Go</a>`, "Go: https://example.com/p?a=1&b=2#top"},
		{"a link whose text is the address is the address", `<a href="https://example.com/x">https://example.com/x</a>`, "https://example.com/x"},
		{"a link whose text is the address without the scheme", `<a href="https://www.example.com/">www.example.com</a>`, "https://www.example.com/"},
		{"a link with nothing to see says nothing", `<a href="https://example.com/empty"></a><a href="https://example.com/w">Words</a>`, "Words: https://example.com/w"},
		{"a link with only an icon says nothing", `<a href="https://example.com/icon"><span> </span></a><a href="https://example.com/w">Words</a>`, "Words: https://example.com/w"},
		{"a link with block content is one line", `<a href="https://example.com/b"><div>Big</div><div>button</div></a>`, "Big button: https://example.com/b"},
		{"a pixel inside a link is not its label", `<a href="https://example.com/p"><img src="https://track.example.com/t/x" alt="pixel" width="1" height="1"></a><p><a href="https://example.com/w">Words</a></p>`, "Words: https://example.com/w"},
		{"an image link says its alt", `<p>Hi</p><a href="https://example.com/shop"><img src="https://example.com/b.png" alt="Shop now"></a>`, "Hi\n\nShop now: https://example.com/shop"},
		{"an image link with no alt says nothing", `<p>Hi</p><a href="https://example.com/shop"><img src="https://example.com/b.png"></a><p><a href="https://example.com/w">Words</a></p>`, "Hi\n\nWords: https://example.com/w"},
		{"a picture that is the only way on keeps its address", `<p>Hi</p><a href="https://example.com/login"><img src="https://example.com/b.png"></a>`, "Hi\n\nhttps://example.com/login"},
		{"also at the top, with its name", `<a href="https://example.com/login"><img alt="Log in" src="https://example.com/b.png"></a><p>Hi</p>`, "Log in: https://example.com/login\n\nHi"},
		{"an image link at the top is the letterhead: its name alone", `<a href="https://example.com"><img src="https://example.com/logo.png" alt="The Shop"></a><p>Hi</p><a href="https://example.com/w">Words</a>`, "The Shop\n\nHi\n\nWords: https://example.com/w"},
		{"a link in words at the top keeps its address", `<a href="https://example.com">The Shop</a><p>Hi</p>`, "The Shop: https://example.com\n\nHi"},
		{"a link that ends a sentence", `<p>Hi</p><a href="https://example.com/vip">Ask us.</a>`, "Hi\n\nAsk us. https://example.com/vip"},
		{"an image link with text says the text, not the alt", `<a href="https://example.com/s"><img alt="Logo">Shop</a>`, "Shop: https://example.com/s"},
		{"mailto is the bare address", `<a href="mailto:help@example.com">help@example.com</a>`, "help@example.com"},
		{"mailto with a text", `<a href="mailto:help@example.com?subject=Hi%20there">Write to us</a>`, "Write to us: help@example.com"},
		{"tel is the bare number", `<a href="tel:+61400000000">Call us</a>`, "Call us: +61400000000"},
		{"an anchor is the text only", `<a href="#section">Jump to the section</a>`, "Jump to the section"},
		{"an empty href is the text only", `<a href="">Nothing here</a> <a>No href</a>`, "Nothing here No href"},
		{"javascript is the text only", `<a href="javascript:void(0)">Click</a>`, "Click"},
		{"the unsubscribe link is a link", `<p>You get this because you subscribed. <a href="https://example.com/unsubscribe?t=abc">Unsubscribe</a></p>`, "You get this because you subscribed. Unsubscribe: https://example.com/unsubscribe?t=abc"},
		{"two links in a line", `<a href="https://example.com/a">A</a> | <a href="https://example.com/b">B</a>`, "A: https://example.com/a | B: https://example.com/b"},
		{"a hidden link is nothing", `<a style="display:none" href="https://example.com/h">Hidden</a><p>Shown</p>`, "Shown"},
		{"white space in an address is trimmed", "<a href=\"  https://example.com/t  \">T</a>", "T: https://example.com/t"},

		// Nothing readable
		{"empty", ``, ""},
		{"white space only", " \n\t ", ""},
		{"only an image", `<html><body><img src="https://example.com/a.png" alt="Only a picture"></body></html>`, ""},
		{"only hidden text", `<div style="display:none">Preview</div>`, ""},
		{"only comments", `<!-- nothing -->`, ""},
		{"only a style", `<style>p{}</style>`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, plainTextFromHTML(tc.html))
		})
	}
}

// A message that is not HTML, or HTML that is broken, is read as far as it can be, and never fails.
func TestPlainTextFromHTML_BrokenInput(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{"not HTML at all", "Just some words\nin two lines", "Just some words in two lines"},
		{"unclosed tags", `<div><p>One<p>Two<b>bold<i>italic<a href="https://example.com/u">link`, "One\n\nTwobolditaliclink: https://example.com/u"},
		{"a tag that never ends", `<p>Before</p><a href="https://example.com/x`, "Before"},
		{"stray closing tags", `</div></p></table>Text</span>`, "Text"},
		{"Outlook conditional comments",
			`<!--[if mso]><table><tr><td>Outlook only</td></tr></table><![endif]--><p>Everyone</p><!--[if !mso]><!--><p>Not Outlook</p><!--<![endif]-->`,
			"Everyone\n\nNot Outlook"},
		{"an Outlook downlevel-revealed block", `<![if !mso]><p>Shown</p><![endif]>`, "Shown"},
		{"invalid UTF-8", "<p>Caf\xe9 \xff\xfe ok</p>", "Caf ok"},
		{"a NUL byte", "<p>a\x00b</p>", "ab"},
		{"table markup with no table", `<td>Cell</td><tr>Row</tr>`, "CellRow"},
		{"binary", string([]byte{0x00, 0x01, 0x02, 0xff, 0xfe}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			require.NotPanics(t, func() { got = plainTextFromHTML(tc.html) })
			assert.Equal(t, tc.want, got)
		})
	}
}

// The inputs that make a parser slow or a recursion deep. Each must come back, in a bounded time,
// with text or with nothing.
func TestPlainTextFromHTML_NastyInputs(t *testing.T) {
	for _, tc := range nastyPlainTextCases() {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			require.NotPanics(t, func() { got = plainTextFromHTML(tc.html) })
			assert.Equal(t, tc.wantText, got != "")
			assert.NotContains(t, got, "\n\n\n", "never more than one empty line")
		})
	}
}

// How long each of the nasty inputs takes: a wall-clock bound, so it runs alone on request (the cost-tests switch).
// That each comes back with text or with nothing, and never with a panic, is checked in TestPlainTextFromHTML_NastyInputs.
func TestPlainTextFromHTML_NastyInputs_Timing(t *testing.T) {
	requireCostTests(t)
	for _, tc := range nastyPlainTextCases() {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			var got string
			require.NotPanics(t, func() { got = plainTextFromHTML(tc.html) })
			elapsed := time.Since(start)
			t.Logf("%d bytes in %s, %d bytes of text (bound: under 10s)", len(tc.html), elapsed, len(got))
			assert.Less(t, elapsed, 10*time.Second, "a bounded time")
		})
	}
}

// nastyPlainTextCase is an input that makes a parser slow or a recursion deep, and whether its text part has text.
type nastyPlainTextCase struct {
	name     string
	html     string
	wantText bool
}

func nastyPlainTextCases() []nastyPlainTextCase {
	repeat := func(s string, n int) string { return strings.Repeat(s, n) }
	return []nastyPlainTextCase{
		{"nearly 1 MB of paragraphs", repeat("<p>Some text of an email, <a href=\"https://example.com/x\">a link</a>.</p>\n", 1000*1000/76), true},
		{"2 MB: the HTML goes alone", repeat("<p>Some text of an email, <a href=\"https://example.com/x\">a link</a>.</p>\n", 2*1024*1024/70), false},
		{"1 MB of one text", "<p>" + repeat("word ", 1000*1000/5) + "</p>", true},
		{"1 MB of unclosed tags", repeat("<div><span>", 1000*1000/11), false},
		{"nesting 10,000 divs deep", repeat("<div>", 10000) + "Deep" + repeat("</div>", 10000), false},
		{"nesting 10,000 divs deep, never closed", repeat("<div>", 10000) + "Deep", false},
		{"nesting 10,000 tables deep", repeat("<table><tr><td>", 10000) + "Deep" + repeat("</td></tr></table>", 10000), false},
		{"nesting 10,000 spans deep", repeat("<span>", 10000) + "Deep", false},
		{"nesting 10,000 bold tags deep", repeat("<b>", 10000) + "Deep", false},
		{"nesting 10,000 lists deep", repeat("<ul><li>", 10000) + "Deep", false},
		{"nesting 10,000 links deep", repeat(`<a href="https://example.com/x">`, 10000) + "Deep", true},
		{"10,000 anchors in a row", repeat(`<a href="https://example.com/x">link</a> `, 10000), true},
		{"100,000 breaks", "a" + repeat("<br>", 100000) + "b", true},
		{"a very long attribute", `<a href="` + repeat("x", 1000*1000) + `">Long</a>`, true},
		{"many attributes", `<p ` + repeat(`a="1" `, 100000) + `>Text</p>`, true},
		{"1 MB of comments", repeat("<!-- c -->", 99000) + "<p>Text</p>", true},
		{"a link address of 100,000 characters", `<a href="https://example.com/` + repeat("a", 100000) + `">Long link</a>`, true},
	}
}

// A normal template of 30 kB has a text part.
func TestPlainTextFromHTML_ATypicalTemplateHasText(t *testing.T) {
	html := typicalCompiledTemplate(t, 30*1024)
	require.GreaterOrEqual(t, len(html), 30*1024)
	require.NotEmpty(t, plainTextFromHTML(html))
}

// A normal template of 30 kB: the time is logged, and has to stay small. A wall-clock bound, so it runs alone
// on request (the cost-tests switch); that the template has a text part is checked in TestPlainTextFromHTML_ATypicalTemplateHasText.
func TestPlainTextFromHTML_TimeOnATypicalTemplate(t *testing.T) {
	requireCostTests(t)
	html := typicalCompiledTemplate(t, 30*1024)
	require.GreaterOrEqual(t, len(html), 30*1024)

	best := time.Hour
	for i := 0; i < 30; i++ {
		start := time.Now()
		got := plainTextFromHTML(html)
		if d := time.Since(start); d < best {
			best = d
		}
		require.NotEmpty(t, got)
	}
	t.Logf("a template of %d bytes: %s (best of 30)", len(html), best)
	assert.Less(t, best, 5*time.Millisecond)
}

func BenchmarkPlainTextFromHTML_30kB(b *testing.B) {
	html := typicalCompiledTemplate(b, 30*1024)
	b.SetBytes(int64(len(html)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = plainTextFromHTML(html)
	}
}

// typicalCompiledTemplate is the compiled HTML of the demo newsletter, with its text section
// repeated until it is at least size bytes: what a long newsletter of ours looks like to the sender.
func typicalCompiledTemplate(t testing.TB, size int) string {
	t.Helper()
	html := compiledNewsletter(t, "kanga_timing")
	const marker = "</body>"
	section := html[strings.Index(html, "<body"):strings.Index(html, marker)]
	section = section[strings.Index(section, ">")+1:]
	for len(html) < size {
		html = strings.Replace(html, marker, section+marker, 1)
	}
	return html
}

// compiledNewsletter is one of our real templates (the demo workspace's newsletter) compiled by
// the repo's own compiler with the tracking on: links go through the click redirect, the open
// pixel is added, and the footer carries the unsubscribe link.
func compiledNewsletter(t testing.TB, messageID string) string {
	t.Helper()
	demo := &DemoService{}
	resp, err := notifuse_mjml.CompileTemplate(notifuse_mjml.CompileTemplateRequest{
		WorkspaceID:      "ws-1",
		MessageID:        messageID,
		VisualEditorTree: demo.createNewsletterMJMLStructure(getNewsletterContents()["en"]),
		TemplateData: notifuse_mjml.MapOfAny{
			"contact":         map[string]interface{}{"first_name": "Ana"},
			"unsubscribe_url": "https://track.example.com/unsubscribe?t=abc",
			"utm_source":      "news", "utm_medium": "email", "utm_campaign": "weekly",
		},
		TrackingSettings: notifuse_mjml.TrackingSettings{
			EnableTracking: true, Endpoint: "https://track.example.com", WorkspaceID: "ws-1", MessageID: messageID,
		},
	})
	require.NoError(t, err)
	require.True(t, resp.Success, "%v", resp.Error)
	require.NotNil(t, resp.HTML)
	return *resp.HTML
}

// One real template of ours, compiled with the tracking on, and the whole text compared. The
// addresses in it are read from the HTML that is sent, so the text is shown to carry the same
// links as the HTML, tracking tokens and all.
func TestPlainTextFromHTML_CompiledNewsletter(t *testing.T) {
	html := compiledNewsletter(t, "kanga_0e5c7b3e-9a41-4c7e-8d6f-3f0a8c1b2d4e")

	// The HTML carries what the tests below take away from the text.
	require.Contains(t, html, "Your weekly dose of updates and insights", "the preview text is in the HTML")
	require.Contains(t, html, "<title>Weekly Newsletter</title>")
	require.Contains(t, html, "https://track.example.com/t/", "the open pixel is in the HTML")

	hrefs := regexp.MustCompile(`<a href="([^"]+)"`).FindAllStringSubmatch(html, -1)
	require.Len(t, hrefs, 3, "the button, the unsubscribe link and the site link")
	button, unsubscribe, site := hrefs[0][1], hrefs[1][1], hrefs[2][1]
	for _, link := range []string{button, unsubscribe, site} {
		require.True(t, strings.HasPrefix(link, "https://track.example.com/r/"), "the links are tracked: %s", link)
	}

	want := strings.Join([]string{
		"Weekly Newsletter",
		"",
		"Hi Ana,",
		"",
		"Welcome to this week's newsletter! Here are the latest updates and insights we thought you'd find interesting.",
		"",
		"📈 This Week's Highlights",
		"• New feature releases and improvements",
		"• Industry insights and trends",
		"• Community highlights and success stories",
		"",
		"Read Full Newsletter: " + button,
		"",
		"You received this email because you're subscribed to our newsletter.",
		"Unsubscribe: " + unsubscribe + " | Visit our website: " + site,
	}, "\n")
	assert.Equal(t, want, plainTextFromHTML(html))
}

// Every address of the HTML is in the text, and every address of the text is in the HTML.
func TestPlainTextFromHTML_LinksMatchTheHTML(t *testing.T) {
	html := compiledNewsletter(t, "kanga_links")
	text := plainTextFromHTML(html)

	inHTML := map[string]bool{}
	for _, m := range regexp.MustCompile(`<a href="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		inHTML[m[1]] = true
	}
	inText := map[string]bool{}
	for _, m := range regexp.MustCompile(`https?://\S+`).FindAllString(text, -1) {
		inText[m] = true
	}
	assert.Equal(t, keysOf(inHTML), keysOf(inText))
	assert.NotContains(t, text, "https://track.example.com/t/", "the open pixel's address is not in the text")
}

func keysOf(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return fmt.Sprint(keys)
}

// FuzzPlainTextFromHTML looks for an input that panics or breaks the text's own promises. The seeds
// run with every test; `go test -fuzz FuzzPlainTextFromHTML ./internal/service` runs it for as long
// as it is let.
func FuzzPlainTextFromHTML(f *testing.F) {
	for _, seed := range []string{
		"", "<p>Hello</p>", `<a href="https://example.com/x">x</a>`, "<ul><li>a<li>b</ul>", "<!--[if mso]><p>x</p><![endif]-->",
		`<div style="display:none">p</div><b><i>x`, "<table><tr><td>a</td></tr></table>", "<br><br><br>", "&amp;&#0;&nbsp;", "\xff\xfe<p>x",
		`<a href="mailto:a@example.com?subject=x">m</a><a href="tel:+1">t</a><a href="#a">h</a><a href="">e</a>`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		got := plainTextFromHTML(input)
		if strings.Contains(got, "\n\n\n") {
			t.Fatalf("more than one empty line in a row: %q", got)
		}
		if got != strings.TrimSpace(got) {
			t.Fatalf("text starts or ends with white space: %q", got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("text is not UTF-8: %q", got)
		}
	})
}
