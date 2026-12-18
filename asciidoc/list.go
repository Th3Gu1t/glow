package asciidoc

import (
	"regexp"
	"strconv"
	"strings"

	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
)

var (
	unorderedRx = regexp.MustCompile(`^[ \t]*(-|\*{1,5}|•{1,5})[ \t]+(.*)$`)
	orderedRx   = regexp.MustCompile(`^[ \t]*(\.{1,5}|\d+\.|[a-zA-Z]\.|[IVXivx]+\))[ \t]+(.*)$`)
	calloutLiRx = regexp.MustCompile(`^<(\d+|\.)>[ \t]+(.*)$`)
	dlistRx     = regexp.MustCompile(`^[ \t]*([^ \t].*?)(:{2,4}|;;)(?:$|[ \t]+(.*)$)`)
	checkboxRx  = regexp.MustCompile(`^\[([ xX*])\][ \t]+(.*)$`)
)

// A marker is the marker of a list item.
type marker struct {
	// kind is the kind of list: ulist, olist, colist or dlist.
	kind string
	// key tells apart the lists of a kind, such as "*" and "**".
	key string
	// text is the item's text on the marker's line, or the term of a
	// description list item.
	text string
	// description is the description on the line of a description list
	// item's term.
	description string
	// number is the number of an ordered list item with an explicit one.
	number int
}

// listMarker returns the kind of list item line is and its text, or "" if it
// is none.
func listMarker(line string) (kind, text string) {
	m := parseMarker(line)
	return m.kind, m.text
}

// Kinds of lists.
const (
	ulistKind  = "ulist"
	olistKind  = "olist"
	colistKind = "colist"
	dlistKind  = "dlist"
)

func parseMarker(line string) marker {
	if m := unorderedRx.FindStringSubmatch(line); m != nil {
		if line != "- - -" && line != "* * *" {
			return marker{kind: ulistKind, key: "u" + m[1], text: m[2]}
		}
	}
	if m := orderedRx.FindStringSubmatch(line); m != nil {
		mk := marker{kind: olistKind, text: m[2]}
		s := m[1]
		switch {
		case s[0] == '.':
			mk.key = "o" + s
		case s[0] >= '0' && s[0] <= '9':
			mk.key = "o1"
			mk.number, _ = strconv.Atoi(strings.TrimSuffix(s, "."))
		case strings.HasSuffix(s, ")"):
			mk.key = "oi"
			if s[0] >= 'A' && s[0] <= 'Z' {
				mk.key = "oI"
			}
			mk.number = romanValue(strings.TrimSuffix(s, ")"))
		case s[0] >= 'a' && s[0] <= 'z':
			mk.key = "oa"
			mk.number = int(s[0]-'a') + 1
		default:
			mk.key = "oA"
			mk.number = int(s[0]-'A') + 1
		}
		return mk
	}
	if m := calloutLiRx.FindStringSubmatch(line); m != nil {
		return marker{kind: colistKind, key: "co", text: m[2]}
	}
	if isLineComment(line) {
		return marker{}
	}
	if m := dlistRx.FindStringSubmatch(line); m != nil {
		return marker{kind: dlistKind, key: "d" + m[2], text: m[1], description: m[3]}
	}
	return marker{}
}

// numberings are the numberings of ordered lists, by block style.
var numberings = map[string]gast.Numbering{
	"arabic":     gast.NumberingDecimal,
	"decimal":    gast.NumberingDecimalLeadingZero,
	"loweralpha": gast.NumberingLowerAlpha,
	"upperalpha": gast.NumberingUpperAlpha,
	"lowerroman": gast.NumberingLowerRoman,
	"upperroman": gast.NumberingUpperRoman,
	"lowergreek": gast.NumberingLowerGreek,
}

// numbering returns the numbering of an ordered list: the one its style
// names, or the one of its marker. Lists marked with dots are numbered
// according to their depth, as in Asciidoctor: 1, a, i, A, I.
func numbering(key, style string) gast.Numbering {
	if n, ok := numberings[style]; ok {
		return n
	}
	switch key {
	case "oa":
		return gast.NumberingLowerAlpha
	case "oA":
		return gast.NumberingUpperAlpha
	case "oi":
		return gast.NumberingLowerRoman
	case "oI":
		return gast.NumberingUpperRoman
	case "o..":
		return gast.NumberingLowerAlpha
	case "o...":
		return gast.NumberingLowerRoman
	case "o....":
		return gast.NumberingUpperAlpha
	case "o.....":
		return gast.NumberingUpperRoman
	}
	return gast.NumberingDecimal
}

func romanValue(s string) int {
	values := map[byte]int{'i': 1, 'v': 5, 'x': 10}
	s = strings.ToLower(s)
	n := 0
	for i := 0; i < len(s); i++ {
		v := values[s[i]]
		if i+1 < len(s) && values[s[i+1]] > v {
			n -= v
		} else {
			n += v
		}
	}
	return n
}

// list parses a list, whose first item is the current line. ancestors are the
// keys of the lists it is nested in.
func (p *parser) list(r *lineReader, parent ast.Node, attrs *attrList, ancestors []string) {
	first := parseMarker(r.peek())
	style := attrs.style()
	keys := append(append([]string{}, ancestors...), first.key)

	var list ast.Node
	switch {
	case first.kind == dlistKind && style == "qanda":
		l := ast.NewList('.')
		l.IsTight = true
		l.Start = 1
		list = l
	case first.kind == dlistKind:
		list = astext.NewDefinitionList(0, nil)
	case first.kind == ulistKind:
		l := ast.NewList('*')
		l.IsTight = true
		list = l
	default:
		l := ast.NewList('.')
		l.IsTight = true
		l.Start = 1
		if first.number > 0 {
			l.Start = first.number
		}
		if s := atoiOr(attrs.named["start"], 0); s > 0 {
			l.Start = s
		}
		gast.SetNumbering(l, numbering(first.key, style))
		list = l
	}
	parent.AppendChild(parent, list)

	for !r.eof() {
		m := parseMarker(r.peek())
		if m.kind == "" || m.key != first.key {
			return
		}
		r.next()
		p.listItem(r, list, m, style, keys)

		// Blank lines can separate the items.
		i := 0
		for {
			l, ok := r.peekAt(i)
			if !ok || l != "" {
				break
			}
			i++
		}
		next, ok := r.peekAt(i)
		if !ok || parseMarker(next).key != first.key {
			return
		}
		r.advance(i)
	}
}

// listItem parses the item of a list whose marker has been read: its text,
// and the blocks attached to it.
func (p *parser) listItem(r *lineReader, list ast.Node, m marker, style string, keys []string) {
	text := []string{}
	if m.kind != dlistKind {
		text = append(text, m.text)
	} else if m.description != "" {
		text = append(text, m.description)
	}
	if m.kind == dlistKind && len(text) == 0 {
		// The description can start on the next lines.
		i := 0
		for {
			l, ok := r.peekAt(i)
			if !ok || l != "" {
				break
			}
			i++
		}
		if next, ok := r.peekAt(i); ok && parseMarker(next).kind == "" && next != "+" &&
			delimiter(next) == "" && !blockAttrsRx.MatchString(next) {
			r.advance(i)
			text = append(text, strings.TrimSpace(r.next()))
		}
	}
	for !r.eof() && len(text) > 0 {
		line := r.peek()
		if line == "" || line == "+" || parseMarker(line).kind != "" || delimiter(line) != "" ||
			blockAttrsRx.MatchString(line) || blockAnchorRx.MatchString(line) {
			break
		}
		r.next()
		if isLineComment(line) {
			continue
		}
		text = append(text, strings.TrimLeft(line, " \t"))
	}

	// container holds the item's text and the blocks attached to it.
	var container ast.Node
	switch {
	case m.kind == dlistKind && style == "qanda":
		item := ast.NewListItem(2)
		tb := ast.NewTextBlock()
		q := ast.NewEmphasis(1)
		appendAll(q, p.inlines(m.text, false))
		tb.AppendChild(tb, q)
		if len(text) > 0 {
			br := p.text("")
			br.SetHardLineBreak(true)
			tb.AppendChild(tb, br)
			appendAll(tb, p.flowInlines(strings.Join(text, "\n")))
		}
		item.AppendChild(item, tb)
		list.AppendChild(list, item)
		container = item
	case m.kind == dlistKind:
		term := astext.NewDefinitionTerm()
		appendAll(term, p.inlines(m.text, false))
		list.AppendChild(list, term)
		desc := astext.NewDefinitionDescription()
		if len(text) > 0 {
			tb := ast.NewTextBlock()
			appendAll(tb, p.flowInlines(strings.Join(text, "\n")))
			desc.AppendChild(desc, tb)
		}
		list.AppendChild(list, desc)
		container = desc
	default:
		item := ast.NewListItem(2)
		tb := ast.NewTextBlock()
		content := strings.Join(text, "\n")
		if m.kind == ulistKind {
			if cb := checkboxRx.FindStringSubmatch(content); cb != nil {
				tb.AppendChild(tb, astext.NewTaskCheckBox(cb[1] != " "))
				content = cb[2]
			}
		}
		appendAll(tb, p.flowInlines(content))
		item.AppendChild(item, tb)
		list.AppendChild(list, item)
		container = item
	}

	p.attachments(r, container, keys)
	separateParagraphs(p, container)
}

// attachments parses the blocks attached to a list item: those after a list
// continuation, "+", and nested lists.
func (p *parser) attachments(r *lineReader, container ast.Node, keys []string) {
	for !r.eof() {
		line := r.peek()
		if line == "+" {
			r.next()
			p.parseBlock(r, container, blockCtx{list: true})
			continue
		}

		i := 0
		for {
			l, ok := r.peekAt(i)
			if !ok || l != "" {
				break
			}
			i++
		}
		next, ok := r.peekAt(i)
		if !ok {
			return
		}
		attrs := newAttrList()
		j := i
		if m := blockAttrsRx.FindStringSubmatch(next); m != nil && !strings.HasPrefix(next, "[[") {
			// The attributes of a nested list.
			after, ok := r.peekAt(i + 1)
			if !ok || parseMarker(after).kind == "" {
				return
			}
			attrs = parseAttrList(p.attrs.substitute(m[1]))
			next = after
			j++
		}
		m := parseMarker(next)
		if m.kind == "" {
			return
		}
		for _, k := range keys {
			if k == m.key {
				// A following item, of this list or of a list it is
				// nested in.
				return
			}
		}
		r.advance(j)
		p.list(r, container, attrs, keys)
	}
}

// separateParagraphs makes the paragraphs attached to a list item start on
// a line of their own, after a blank line: glamour runs the text of a list
// item's paragraphs together.
func separateParagraphs(p *parser, container ast.Node) {
	if container.Kind() != ast.KindListItem {
		return
	}
	for c := container.FirstChild(); c != nil; c = c.NextSibling() {
		if c == container.FirstChild() || c.Kind() != ast.KindParagraph {
			continue
		}
		for range 2 {
			br := p.text("")
			br.SetHardLineBreak(true)
			if first := c.FirstChild(); first != nil {
				c.InsertBefore(c, first, br)
			} else {
				c.AppendChild(c, br)
			}
		}
	}
}
