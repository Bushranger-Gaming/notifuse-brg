package service

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Gmail's filters look badly at an email that has an HTML part and no text part, so every SMTP
// email carries both. The text is made from the HTML that is sent (after Liquid and link
// tracking), never from the template, so the two parts say the same and carry the same links.

// maxHTMLForText is the largest HTML a text part is made from. Gmail shows about 100 kB of an email; one
// ten times as large goes out with its HTML alone rather than cost the sender memory and the relay size.
const maxHTMLForText = 1 << 20

// plainTextFromHTML returns the readable text of an HTML email, or "" when there is none (the
// caller then sends the HTML alone, as it did before). It never panics and never fails: a
// message that cannot be read is a message without a text part, not a message that is not sent.
func plainTextFromHTML(source string) (text string) {
	defer func() {
		if recover() != nil {
			text = ""
		}
	}()
	if len(source) > maxHTMLForText || strings.TrimSpace(source) == "" {
		return ""
	}
	root, err := html.Parse(strings.NewReader(strings.ToValidUTF8(source, "")))
	if err != nil || root == nil {
		return ""
	}
	w := &textWriter{}
	walkForText(root, w)
	if w.pictures && !w.addresses {
		// The pictures were the only way on (a login email with a picture for a button): they keep their
		// addresses, or the text would send its reader nowhere.
		w = &textWriter{keepPictures: true}
		walkForText(root, w)
	}
	return w.String()
}

// Breaks between blocks: a line break, or a line break and an empty line. An empty line is for
// the blocks a reader sees as separate paragraphs; the cells, rows and divs email layouts are
// made of only end the line, or every cell of a template would be a paragraph.
const (
	breakNone = 0
	breakLine = 1
	breakPara = 2
)

var paragraphElements = map[atom.Atom]bool{
	atom.P: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true,
	atom.H6: true, atom.Ul: true, atom.Ol: true, atom.Table: true, atom.Blockquote: true,
	atom.Hr: true, atom.Pre: true, atom.Address: true, atom.Dl: true, atom.Figure: true,
}

var lineElements = map[atom.Atom]bool{
	atom.Div: true, atom.Tr: true, atom.Td: true, atom.Th: true, atom.Li: true, atom.Dt: true,
	atom.Dd: true, atom.Section: true, atom.Article: true, atom.Header: true, atom.Footer: true,
	atom.Center: true, atom.Caption: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true,
	atom.Nav: true, atom.Aside: true, atom.Main: true, atom.Form: true, atom.Fieldset: true,
	atom.Legend: true, atom.Figcaption: true, atom.Summary: true, atom.Details: true,
}

// Elements whose content is never read as text.
var silentElements = map[atom.Atom]bool{
	atom.Head: true, atom.Style: true, atom.Script: true, atom.Title: true, atom.Noscript: true,
	atom.Template: true, atom.Meta: true, atom.Link: true, atom.Svg: true, atom.Math: true,
	atom.Iframe: true, atom.Object: true, atom.Embed: true, atom.Audio: true, atom.Video: true,
	atom.Canvas: true, atom.Map: true,
}

// A frame of the walk: the node to visit, and whether its end is what is left to do.
type textFrame struct {
	node *html.Node
	exit bool
}

// walkForText visits the tree with a stack of its own: an email with 10,000 nested tags must
// not depend on how deep Go lets a call go.
func walkForText(root *html.Node, w *textWriter) {
	stack := []textFrame{{node: root}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := f.node

		if f.exit {
			if n.Type == html.ElementNode {
				w.breakBefore(breakAfterOf(n))
				if n.DataAtom == atom.Li {
					w.prefix = ""
				}
			}
			continue
		}

		switch n.Type {
		case html.TextNode:
			w.write(n.Data)
		case html.ElementNode:
			if silentElements[n.DataAtom] || isHidden(n) {
				continue
			}
			if n.DataAtom == atom.Br {
				w.lineBreak()
				continue
			}
			if n.DataAtom == atom.A {
				if line, kind := linkText(n, w.empty(), w.keepPictures); kind != linkIsContent {
					w.pictures = w.pictures || kind == linkPictureOnly
					w.addresses = w.addresses || kind == linkWithAddress
					w.write(line)
					continue
				}
			}
			w.breakBefore(breakBeforeOf(n))
			if n.DataAtom == atom.Li {
				w.prefix = "- "
			}
			stack = append(stack, textFrame{node: n, exit: true})
			pushChildren(&stack, n)
			continue
		case html.DocumentNode:
			pushChildren(&stack, n)
		}
		// Comments, doctypes and the rest hold nothing to read.
	}
}

// pushChildren puts the children on the stack so that the first is visited first.
func pushChildren(stack *[]textFrame, n *html.Node) {
	for c := n.LastChild; c != nil; c = c.PrevSibling {
		*stack = append(*stack, textFrame{node: c})
	}
}

func breakBeforeOf(n *html.Node) int {
	if paragraphElements[n.DataAtom] {
		return breakPara
	}
	if lineElements[n.DataAtom] {
		return breakLine
	}
	return breakNone
}

func breakAfterOf(n *html.Node) int { return breakBeforeOf(n) }

var (
	displayNone    = regexp.MustCompile(`(?i)(^|;)\s*display\s*:\s*none\s*(!\s*important\s*)?(;|$)`)
	noHeight       = regexp.MustCompile(`(?i)(^|;)\s*max-height\s*:\s*0(px)?\s*(!\s*important\s*)?(;|$)`)
	transparent    = regexp.MustCompile(`(?i)(^|;)\s*opacity\s*:\s*0(\.0+)?\s*(!\s*important\s*)?(;|$)`)
	visibilityHide = regexp.MustCompile(`(?i)(^|;)\s*visibility\s*:\s*hidden\s*(!\s*important\s*)?(;|$)`)
)

// isHidden says whether an element is one a reader never sees: the preview text MJML and other
// builders put in the body (display:none, visibility:hidden, max-height:0, opacity:0, the hidden
// attribute) is for the inbox list, and would be read as the first paragraph of the text. mso-hide is not
// hidden: it hides from Outlook alone, and the buttons everybody else sees are made that way.
func isHidden(n *html.Node) bool {
	for _, a := range n.Attr {
		switch strings.ToLower(a.Key) {
		case "hidden":
			return true
		case "style":
			if displayNone.MatchString(a.Val) || noHeight.MatchString(a.Val) || transparent.MatchString(a.Val) || visibilityHide.MatchString(a.Val) {
				return true
			}
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// What linkText made of an anchor.
const (
	linkIsContent   = iota // read it as plain content
	linkWithAddress        // its text holds the address
	linkPictureOnly        // a picture, or nothing to see: its name or nothing, without the address
)

// linkText writes an anchor as "text: address". It is linkIsContent for an anchor that is read as plain
// content: an anchor to a place in the same email, one with no address, and one whose address
// is not one a reader can use (javascript:, data:).
//
// A link that is only a picture says the picture's alt text. Without one it says nothing: a reader sees
// no more than a long address, and the same place is nearly always linked in words further down. At the
// top of the email (atTop, nothing read before it) it is the letterhead, so its name stands there alone:
// the text opens with a name or a sentence, never with an address. With keepPictures both keep the address.
func linkText(a *html.Node, atTop, keepPictures bool) (string, int) {
	// As a browser reads it: a tab or a line break inside an address is not part of it.
	href := strings.TrimSpace(strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(attr(a, "href")))
	lower := strings.ToLower(href)
	switch {
	case href == "", strings.HasPrefix(href, "#"),
		strings.HasPrefix(lower, "javascript:"), strings.HasPrefix(lower, "data:"), strings.HasPrefix(lower, "vbscript:"):
		return "", linkIsContent
	}

	label := collapseSpaces(innerText(a))
	if label == "" {
		label = collapseSpaces(innerAlt(a))
		if (label == "" || atTop) && !keepPictures {
			return label, linkPictureOnly
		}
	}

	// A mail or phone link is read as the bare address: the scheme says nothing to a reader.
	shown := href
	for _, scheme := range []string{"mailto:", "tel:"} {
		if strings.HasPrefix(lower, scheme) {
			shown = strings.TrimSpace(href[len(scheme):])
			if scheme == "mailto:" {
				if q := strings.IndexByte(shown, '?'); q >= 0 {
					shown = shown[:q]
				}
				if unescaped, err := url.PathUnescape(shown); err == nil {
					shown = unescaped
				}
			}
		}
	}
	if shown == "" {
		return "", linkIsContent
	}
	if label == "" || linkTextIsAddress(label, shown) {
		return shown, linkWithAddress
	}
	if strings.ContainsAny(label[len(label)-1:], ".:!?") {
		return label + " " + shown, linkWithAddress // "Ask us. https://…", not "Ask us.: https://…"
	}
	return label + ": " + shown, linkWithAddress
}

// linkTextIsAddress says whether the text of a link is the address itself, with or without the scheme.
func linkTextIsAddress(label, address string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
		return strings.TrimRight(s, "/")
	}
	return norm(label) == norm(address)
}

// innerText is the visible text inside an element on one line, for the label of a link.
func innerText(n *html.Node) string {
	w := &textWriter{}
	stack := []textFrame{}
	pushChildren(&stack, n)
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c := f.node
		switch c.Type {
		case html.TextNode:
			w.write(c.Data)
		case html.ElementNode:
			if silentElements[c.DataAtom] || isHidden(c) {
				continue
			}
			if c.DataAtom == atom.Br || paragraphElements[c.DataAtom] || lineElements[c.DataAtom] {
				w.write(" ")
			}
			pushChildren(&stack, c)
		}
	}
	return w.String()
}

// innerAlt is the alt text of the images inside a link: what a link that is only a picture
// is called. Tracking pixels have none worth reading.
func innerAlt(n *html.Node) string {
	var parts []string
	stack := []textFrame{}
	pushChildren(&stack, n)
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c := f.node
		if c.Type != html.ElementNode || isHidden(c) {
			continue
		}
		if c.DataAtom == atom.Img {
			if !isPixel(c) {
				if alt := strings.TrimSpace(attr(c, "alt")); alt != "" {
					parts = append(parts, alt)
				}
			}
			continue
		}
		pushChildren(&stack, c)
	}
	return strings.Join(parts, " ")
}

// isPixel says whether an image is a tracking pixel or a spacer: 0 or 1 pixel wide or high.
func isPixel(img *html.Node) bool {
	small := func(v string) bool {
		v = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), "px"))
		return v == "0" || v == "1"
	}
	return small(attr(img, "width")) || small(attr(img, "height"))
}

// invisible are the characters email builders pad the preview text with, and the spaces that
// keep an empty cell open. None of them is read, none is a break.
func isInvisible(r rune) bool {
	switch r {
	case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u00ad', '\u034f', '\u061c':
		return true
	}
	return false
}

func isSpace(r rune) bool {
	return unicode.IsSpace(r) || r == '\u00a0' || r == '\u2007' || r == '\u202f'
}

// collapseSpaces makes every run of white space one space and drops what is invisible.
func collapseSpaces(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case isInvisible(r), r == 0, unicode.IsControl(r) && !isSpace(r):
		case isSpace(r):
			space = true
		default:
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		}
	}
	return b.String()
}

// textWriter builds the lines. A break asked for is not written until text follows it, so the
// start and the end of the text hold no empty lines, and two breaks in a row are one.
type textWriter struct {
	lines   []string
	line    strings.Builder
	pending int
	prefix  string
	// space says white space came before the text that follows, and is written as one space
	// when the line already has text.
	space bool

	// pictures says a link was left without its address because it is only a picture, addresses that
	// some link has its address in the text; keepPictures is the second reading, when none had.
	pictures, addresses, keepPictures bool
}

func (w *textWriter) write(s string) {
	startsWithSpace := false
	if r, _ := utf8.DecodeRuneInString(s); s != "" && isSpace(r) {
		startsWithSpace = true
	}
	endsWithSpace := false
	if r, _ := utf8.DecodeLastRuneInString(s); s != "" && isSpace(r) {
		endsWithSpace = true
	}
	collapsed := collapseSpaces(s)
	if collapsed == "" {
		// White space alone still separates the text on either side of it.
		w.space = w.space || startsWithSpace || endsWithSpace
		return
	}
	if w.pending > 0 {
		w.flushLine()
	}
	if w.line.Len() == 0 && w.prefix != "" {
		w.line.WriteString(w.prefix)
		w.prefix = ""
	} else if w.line.Len() > 0 && (w.space || startsWithSpace) {
		w.line.WriteByte(' ')
	}
	w.line.WriteString(collapsed)
	w.space = endsWithSpace
}

// empty says that nothing has been read yet.
func (w *textWriter) empty() bool { return len(w.lines) == 0 && w.line.Len() == 0 }

// breakBefore asks for a break of the given strength before the next text.
func (w *textWriter) breakBefore(strength int) {
	if strength > w.pending {
		w.pending = strength
	}
}

// lineBreak is a <br>: one more line, so that two of them in a row leave an empty one.
func (w *textWriter) lineBreak() {
	if w.pending < breakPara {
		w.pending++
	}
}

// flushLine ends the line in progress, and leaves an empty line after it when the break asked
// for is a paragraph's.
func (w *textWriter) flushLine() {
	if line := strings.TrimRight(w.line.String(), " "); line != "" {
		w.lines = append(w.lines, line)
		if w.pending >= breakPara {
			w.lines = append(w.lines, "")
		}
	}
	w.line.Reset()
	w.pending = 0
	w.space = false
}

func (w *textWriter) String() string {
	w.flushLine()
	end := len(w.lines)
	for end > 0 && w.lines[end-1] == "" {
		end--
	}
	if end == 0 {
		return ""
	}
	return strings.Join(w.lines[:end], "\n")
}
