package asciidoc

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
)

// passMark delimits the placeholder of a passthrough in the text of inline
// content, between its extraction and the parsing of the text.
const passMark = "\x00"

// An inliner parses inline content: formatted text, macros and replacements.
type inliner struct {
	p          *parser
	hardbreaks bool
	// passes are the passthroughs extracted from the text, which are
	// rendered as they are.
	passes []passthrough
	// noMacro is the position at which no macro is recognized, right after
	// a backslash.
	noMacro int
	// flow turns soft line breaks into spaces.
	flow bool
}

// inlines parses s as inline content.
func (p *parser) inlines(s string, hardbreaks bool) []ast.Node {
	in := &inliner{p: p, hardbreaks: hardbreaks, noMacro: -1}
	s = in.extractPassthroughs(s)
	s = p.attrs.substitute(s)
	return in.parse(s)
}

// flowInlines parses s as inline content whose soft line breaks are spaces,
// for list items and table cells, where glamour keeps soft line breaks.
func (p *parser) flowInlines(s string) []ast.Node {
	in := &inliner{p: p, noMacro: -1, flow: true}
	s = in.extractPassthroughs(s)
	s = p.attrs.substitute(s)
	return in.parse(s)
}

var (
	// passRx matches the passthroughs: +++triple plus+++, ++double plus++,
	// $$double dollar$$ and pass:[macros].
	passRx = regexp.MustCompile(`(?s)(\\?)(?:\+\+\+(.+?)\+\+\+|\+\+(.+?)\+\+|\$\$(.+?)\$\$|pass:([a-z,]*)\[((?:\\\]|[^\]])*)\])`)
	// singlePassRx matches a +constrained+ passthrough.
	singlePassRx = regexp.MustCompile(`(?s)(^|[^\w;:\\"'` + "`" + `}])(\\?)\+(\S|\S.*?\S)\+(?:$|[^\w])`)
)

// extractPassthroughs replaces the passthroughs of s by placeholders.
func (in *inliner) extractPassthroughs(s string) string {
	if !strings.ContainsAny(s, "+$") && !strings.Contains(s, "pass:") {
		return s
	}
	s = passRx.ReplaceAllStringFunc(s, func(m string) string {
		g := passRx.FindStringSubmatch(m)
		if g[1] != "" {
			return m[1:]
		}
		switch {
		case g[2] != "":
			return in.passHTML(g[2])
		case g[3] != "":
			return in.pass(g[3])
		case g[4] != "":
			return in.pass(g[4])
		}
		content := strings.ReplaceAll(g[6], `\]`, "]")
		if strings.Contains(g[5], "q") || strings.Contains(g[5], "quotes") {
			// Formatting applies: only the macro goes.
			return content
		}
		return in.passHTML(content)
	})
	// Constrained passthroughs can be next to each other: replace until
	// there is none left.
	for {
		loc := singlePassRx.FindStringSubmatchIndex(s)
		if loc == nil {
			return s
		}
		pre := s[loc[2]:loc[3]]
		if loc[5] > loc[4] {
			// Escaped.
			s = s[:loc[4]] + "\x01" + s[loc[5]+1:]
			continue
		}
		content := s[loc[6]:loc[7]]
		end := loc[7] + 1
		s = s[:loc[0]] + pre + in.pass(content) + s[end:]
	}
}

// pass returns the placeholder of a passthrough of text.
func (in *inliner) pass(content string) string {
	in.passes = append(in.passes, passthrough{content: content})
	return passMark + strconv.Itoa(len(in.passes)-1) + passMark
}

// passHTML returns the placeholder of a passthrough of HTML.
func (in *inliner) passHTML(content string) string {
	in.passes = append(in.passes, passthrough{content: content, html: true})
	return passMark + strconv.Itoa(len(in.passes)-1) + passMark
}

// passAt returns the passthrough of the placeholder at the start of s, and
// the length of the placeholder.
func (in *inliner) passAt(s string) (passthrough, int, bool) {
	end := strings.Index(s[1:], passMark)
	if !strings.HasPrefix(s, passMark) || end < 0 {
		return passthrough{}, 0, false
	}
	n, err := strconv.Atoi(s[1 : 1+end])
	if err != nil || n >= len(in.passes) {
		return passthrough{}, 0, false
	}
	return in.passes[n], end + 2, true
}

// unpass replaces the placeholders of s by the passthroughs' content.
func (in *inliner) unpass(s string) string {
	if !strings.Contains(s, passMark) {
		return strings.ReplaceAll(s, "\x01", "+")
	}
	var b strings.Builder
	for {
		start := strings.Index(s, passMark)
		if start < 0 {
			break
		}
		end := strings.Index(s[start+1:], passMark)
		if end < 0 {
			break
		}
		b.WriteString(s[:start])
		if n, err := strconv.Atoi(s[start+1 : start+1+end]); err == nil && n < len(in.passes) {
			pass := in.passes[n]
			if pass.html {
				// Where only text goes, such as in code: the HTML's text.
				for _, node := range parseHTML(pass.content) {
					b.WriteString(htmlText(node))
				}
			} else {
				b.WriteString(pass.content)
			}
		}
		s = s[start+1+end+1:]
	}
	b.WriteString(s)
	return strings.ReplaceAll(b.String(), "\x01", "+")
}

// A passthrough is content rendered as it is: text, or HTML.
type passthrough struct {
	content string
	html    bool
}

// textBuffer collects inline nodes and the text between them.
type textBuffer struct {
	in    *inliner
	nodes []ast.Node
	buf   strings.Builder
}

// flush adds the text collected so far, replacements applied.
func (t *textBuffer) flush() {
	if t.buf.Len() == 0 {
		return
	}
	s := replaceText(t.buf.String())
	t.buf.Reset()
	t.addLiteral(s)
}

// addLiteral adds text as it is.
func (t *textBuffer) addLiteral(s string) {
	if s == "" {
		return
	}
	t.flush()
	t.nodes = append(t.nodes, t.in.p.text(t.in.unpass(s)))
}

func (t *textBuffer) add(nodes ...ast.Node) {
	t.flush()
	t.nodes = append(t.nodes, nodes...)
}

// lineBreak adds a line break, a hard one if hard.
func (t *textBuffer) lineBreak(hard bool) {
	t.flush()
	n := t.in.p.text("")
	if hard {
		n.SetHardLineBreak(true)
	} else {
		n.SetSoftLineBreak(true)
	}
	t.nodes = append(t.nodes, n)
}

// parse parses s, whose passthroughs and attribute references have been
// replaced.
func (in *inliner) parse(s string) []ast.Node {
	t := &textBuffer{in: in}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\n':
			text := t.buf.String()
			hard := in.hardbreaks
			if strings.HasSuffix(text, " +") || text == "+" {
				t.buf.Reset()
				t.buf.WriteString(strings.TrimSuffix(strings.TrimSuffix(text, "+"), " "))
				hard = true
			}
			if !hard && in.flow {
				t.buf.WriteByte(' ')
			} else {
				t.lineBreak(hard)
			}
			i++
			continue
		case c == passMark[0]:
			if pass, n, ok := in.passAt(s[i:]); ok {
				if pass.html {
					t.add(in.p.htmlInlines(pass.content)...)
				} else {
					t.addLiteral(s[i : i+n])
				}
				i += n
				continue
			}
		case c == '\\' && i+1 < len(s):
			if n := in.escape(t, s, i); n > 0 {
				i += n
				continue
			}
		}

		if nodes, n := in.quoted(s, i); n > 0 {
			t.add(nodes...)
			i += n
			continue
		}
		if i != in.noMacro {
			if nodes, n := in.macro(s, i); n > 0 {
				t.add(nodes...)
				i += n
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		t.buf.WriteString(s[i : i+size])
		i += size
	}
	// A hard line break at the end of the content breaks nothing.
	text := t.buf.String()
	if strings.HasSuffix(text, " +") {
		t.buf.Reset()
		t.buf.WriteString(strings.TrimSuffix(text, " +"))
	}
	t.flush()
	return t.nodes
}

// escapables are the characters a backslash escapes, the marks of formatted
// text and the openings of macros.
const escapables = "*_`#^~[<(+{\\"

// escape handles a backslash at s[i]. It returns the number of bytes it
// consumed, or 0 if the backslash escapes nothing.
func (in *inliner) escape(t *textBuffer, s string, i int) int {
	next := s[i+1]
	if strings.IndexByte(escapables, next) >= 0 {
		n := 1
		if i+2 < len(s) && s[i+2] == next && next != '\\' {
			// A doubled mark, such as \**.
			n = 2
		}
		t.addLiteral(s[i+1 : i+1+n])
		return 1 + n
	}
	if isWordByte(next) {
		// Maybe a macro or a URL: the backslash goes, and the macro is not
		// recognized.
		rest := s[i+1:]
		if macroRx.MatchString(rest) || urlRx.MatchString(rest) || emailRx.MatchString(rest) {
			in.noMacro = i + 1
			return 1
		}
	}
	return 0
}

// A mark delimits formatted text.
type mark struct {
	open, close   string
	unconstrained bool
	kind          string
}

// Kinds of formatted text.
const (
	strongKind = "strong"
	emphKind   = "emph"
	monoKind   = "mono"
	markKind   = "mark"
	dquoteKind = "dquote"
	squoteKind = "squote"
)

var marks = []mark{
	{"**", "**", true, strongKind},
	{"__", "__", true, emphKind},
	{"``", "``", true, monoKind},
	{"##", "##", true, markKind},
	{"\"`", "`\"", false, dquoteKind},
	{"'`", "`'", false, squoteKind},
	{"*", "*", false, strongKind},
	{"_", "_", false, emphKind},
	{"`", "`", false, monoKind},
	{"#", "#", false, markKind},
}

// quoted parses formatted text at s[i]. It returns its nodes and the number
// of bytes they span, or 0 if there is none.
func (in *inliner) quoted(s string, i int) ([]ast.Node, int) {
	start := i
	var roles string
	if s[i] == '[' {
		// An attribute list before the mark: roles, such as
		// [.line-through]#text#.
		end := strings.IndexAny(s[i:], "]\n")
		if end < 0 || s[i+end] != ']' || i+end+1 >= len(s) {
			return nil, 0
		}
		roles = s[i+1 : i+end]
		if strings.ContainsAny(roles, "[") {
			return nil, 0
		}
		i += end + 1
	}

	c := s[i]
	if c == '^' || c == '~' {
		if nodes, n := in.script(s, i); n > 0 && roles == "" {
			return nodes, n + i - start
		}
		return nil, 0
	}
	if strings.IndexByte("*_`#\"'", c) < 0 {
		return nil, 0
	}

	for _, m := range marks {
		if !strings.HasPrefix(s[i:], m.open) {
			continue
		}
		if !m.unconstrained && start > 0 && !constrainedBoundary(s, start, m) {
			continue
		}
		contentStart := i + len(m.open)
		end := in.closing(s, contentStart, m)
		if end < 0 {
			continue
		}
		content := s[contentStart:end]
		nodes := in.formatted(content, m, roles)
		return nodes, end + len(m.close) - start
	}
	return nil, 0
}

// constrainedBoundary reports whether a constrained mark can open at
// s[start]: the character before it must not be a word character.
func constrainedBoundary(s string, start int, m mark) bool {
	prev, _ := utf8.DecodeLastRuneInString(s[:start])
	if isWordRune(prev) || prev == ';' || prev == ':' || prev == '}' {
		return false
	}
	if m.kind == monoKind && (prev == '"' || prev == '\'' || prev == '`') {
		return false
	}
	return true
}

// closing returns the position of the mark closing formatted text whose
// content starts at s[from], or -1.
func (in *inliner) closing(s string, from int, m mark) int {
	if from >= len(s) {
		return -1
	}
	if m.unconstrained {
		end := strings.Index(s[from:], m.close)
		if end <= 0 {
			return -1
		}
		return from + end
	}
	first, _ := utf8.DecodeRuneInString(s[from:])
	if unicode.IsSpace(first) {
		return -1
	}
	for j := from + 1; j < len(s); j++ {
		if !strings.HasPrefix(s[j:], m.close) {
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(s[:j])
		if unicode.IsSpace(last) {
			continue
		}
		after := j + len(m.close)
		if after < len(s) {
			next, _ := utf8.DecodeRuneInString(s[after:])
			if isWordRune(next) {
				continue
			}
		}
		if s[j-1] == '\\' {
			continue
		}
		return j
	}
	return -1
}

// formatted returns the nodes of formatted text.
func (in *inliner) formatted(content string, m mark, roles string) []ast.Node {
	switch m.kind {
	case monoKind:
		cs := ast.NewCodeSpan()
		cs.AppendChild(cs, in.p.text(in.unpass(content)))
		return []ast.Node{cs}
	case dquoteKind:
		return in.surround("“", content, "”")
	case squoteKind:
		return in.surround("‘", content, "’")
	}

	children := in.parse(content)
	var n ast.Node
	switch m.kind {
	case strongKind:
		n = ast.NewEmphasis(2)
	case emphKind:
		n = ast.NewEmphasis(1)
	case markKind:
		attrs := parseAttrList(roles)
		switch {
		case attrs.hasRole("line-through"):
			n = astext.NewStrikethrough()
		case roles != "":
			// A span with roles, which only a stylesheet could render.
			return children
		default:
			n = gast.NewHighlight()
		}
	}
	for _, c := range children {
		n.AppendChild(n, c)
	}
	if roles != "" && parseAttrList(roles).hasRole("line-through") && m.kind != markKind {
		s := astext.NewStrikethrough()
		s.AppendChild(s, n)
		return []ast.Node{s}
	}
	return []ast.Node{n}
}

// surround returns the nodes of content between open and close.
func (in *inliner) surround(opening, content, closing string) []ast.Node {
	nodes := []ast.Node{in.p.text(opening)}
	nodes = append(nodes, in.parse(content)...)
	return append(nodes, in.p.text(closing))
}

// script parses a ^superscript^ or a ~subscript~ at s[i].
func (in *inliner) script(s string, i int) ([]ast.Node, int) {
	c := s[i]
	end := strings.IndexByte(s[i+1:], c)
	if end <= 0 {
		return nil, 0
	}
	content := s[i+1 : i+1+end]
	if strings.ContainsAny(content, " \t\n") {
		return nil, 0
	}
	var n ast.Node = gast.NewSuperscript()
	if c == '~' {
		n = gast.NewSubscript()
	}
	for _, child := range in.parse(content) {
		n.AppendChild(n, child)
	}
	return []ast.Node{n}, end + 2
}

var (
	macroRx = regexp.MustCompile(`^(link|mailto|image|xref|footnote|footnoteref|kbd|btn|menu|anchor|indexterm2?|stem|latexmath|asciimath|icon):([^\s\[]*)\[`)
	urlRx   = regexp.MustCompile(`^(?:https?|ftp|irc|file)://[^\s\[\]<>"]+`)
	emailRx = regexp.MustCompile(`^[\w.%+-]+@[\w-]+(?:\.[\w-]+)*\.[a-zA-Z]{2,}`)
	xrefRx  = regexp.MustCompile(`^<<([^\s<>,][^<>,]*?)(?:,\s*([^>]*?))?>>`)
	// inlineAnchorRx matches [[id]], [[id,reftext]] and [[[bibref]]].
	inlineAnchorRx = regexp.MustCompile(`^\[\[(\[)?([\p{L}_:][\w:.-]*)(?:,\s*([^\]]+?))?\]\](\])?`)
	indexTermsRx   = regexp.MustCompile(`^\(\(\((.+?)\)\)\)`)
	indexTermRx    = regexp.MustCompile(`^\(\((.+?)\)\)`)
)

// macro parses a macro, a URL, an email address, a cross reference, an
// anchor or index terms at s[i]. It returns their nodes and the number of
// bytes they span, or 0 if there is none.
func (in *inliner) macro(s string, i int) ([]ast.Node, int) {
	rest := s[i:]
	var prev rune
	if i > 0 {
		prev, _ = utf8.DecodeLastRuneInString(s[:i])
	}
	switch rest[0] {
	case '<':
		if m := xrefRx.FindStringSubmatch(rest); m != nil {
			return in.xref(m[1], m[2]), len(m[0])
		}
		if u := urlRx.FindString(rest[1:]); u != "" && strings.HasPrefix(rest[1+len(u):], ">") {
			return []ast.Node{in.autolink(u)}, len(u) + 2
		}
		return nil, 0
	case '[':
		if m := inlineAnchorRx.FindStringSubmatch(rest); m != nil {
			if m[1] != "" && m[4] != "" {
				// A bibliography reference: its label.
				label := firstNonEmpty(m[3], m[2])
				in.p.registerRef(m[2], "["+label+"]")
				return []ast.Node{in.p.text("[" + label + "]")}, len(m[0])
			}
			if m[1] != "" {
				return nil, 0
			}
			in.p.registerRef(m[2], m[3])
			return []ast.Node{}, len(m[0])
		}
		return nil, 0
	case '(':
		if m := indexTermsRx.FindStringSubmatch(rest); m != nil {
			return []ast.Node{}, len(m[0])
		}
		if m := indexTermRx.FindStringSubmatch(rest); m != nil {
			return in.parse(m[1]), len(m[0])
		}
		return nil, 0
	}

	if !isWordByte(rest[0]) || isWordRune(prev) {
		return nil, 0
	}
	if m := macroRx.FindStringSubmatchIndex(rest); m != nil {
		name, target := rest[m[2]:m[3]], rest[m[4]:m[5]]
		content, n, ok := bracketed(rest[m[1]-1:])
		if ok {
			if nodes, ok := in.namedMacro(name, target, content); ok {
				return nodes, m[1] - 1 + n
			}
		}
	}
	if prev == '/' {
		return nil, 0
	}
	if u := urlRx.FindString(rest); u != "" {
		if content, n, ok := bracketed(rest[len(u):]); ok {
			return []ast.Node{in.link(u, content)}, len(u) + n
		}
		u = trimURL(u)
		return []ast.Node{in.autolink(u)}, len(u)
	}
	if prev != '.' && prev != '@' {
		if e := emailRx.FindString(rest); e != "" {
			e = strings.TrimRight(e, ".")
			return []ast.Node{ast.NewAutoLink(ast.AutoLinkEmail, in.p.text(e))}, len(e)
		}
	}
	return nil, 0
}

// bracketed returns the content of the brackets that s starts with, and the
// number of bytes they span. A backslash escapes a closing bracket.
func bracketed(s string) (string, int, bool) {
	if !strings.HasPrefix(s, "[") {
		return "", 0, false
	}
	for j := 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			if j+1 < len(s) && s[j+1] == ']' {
				j++
			}
		case ']':
			return strings.ReplaceAll(s[1:j], `\]`, "]"), j + 1, true
		}
	}
	return "", 0, false
}

// trimURL removes the punctuation a bare URL ends with, which belongs to
// the sentence.
func trimURL(u string) string {
	for len(u) > 0 {
		c := u[len(u)-1]
		switch {
		case strings.IndexByte(".,;:!?'", c) >= 0:
			u = u[:len(u)-1]
		case c == ')' && strings.Count(u, "(") < strings.Count(u, ")"):
			u = u[:len(u)-1]
		default:
			return u
		}
	}
	return u
}

func (in *inliner) autolink(u string) ast.Node {
	return ast.NewAutoLink(ast.AutoLinkURL, in.p.text(in.unpass(u)))
}

// link returns a link to target with the text of a link macro's attribute
// list.
func (in *inliner) link(target, attrlist string) ast.Node {
	text := attrlist
	if strings.Contains(text, "=") {
		text = parseAttrList(text).pos(1, "")
	}
	text = strings.TrimSuffix(text, "^")
	target = in.unpass(target)
	if text == "" {
		if strings.HasPrefix(target, "mailto:") {
			return ast.NewAutoLink(ast.AutoLinkEmail, in.p.text(strings.TrimPrefix(target, "mailto:")))
		}
		return in.autolink(target)
	}
	l := ast.NewLink()
	l.Destination = []byte(target)
	for _, c := range in.parse(text) {
		l.AppendChild(l, c)
	}
	return l
}

// xref returns a cross reference to id, with text if given, else with the
// title of what it refers to. A reference to another document is a link; a
// reference within the document is its text alone, as a terminal can't
// follow it.
func (in *inliner) xref(id, text string) []ast.Node {
	id = strings.TrimSpace(id)
	dest := ""
	if file, frag, ok := strings.Cut(id, "#"); ok {
		if file != "" {
			dest = file + "#" + frag
		}
		id = frag
	} else if path.Ext(id) == ".adoc" {
		dest = id
	}

	var parent ast.Node
	if dest != "" {
		l := ast.NewLink()
		l.Destination = []byte(dest)
		parent = l
	}
	if text = strings.TrimSpace(text); text != "" {
		nodes := in.parse(text)
		if parent == nil {
			return nodes
		}
		appendAll(parent, nodes)
		return []ast.Node{parent}
	}
	if parent == nil {
		// A placeholder, replaced by the reference's text once known.
		placeholder := in.p.text("")
		in.p.xrefs = append(in.p.xrefs, xref{node: placeholder, id: id})
		return []ast.Node{placeholder}
	}
	in.p.xrefs = append(in.p.xrefs, xref{node: parent, id: id, dest: dest})
	return []ast.Node{parent}
}

// namedMacro returns the nodes of the macro name:target[content], or false
// if it is not one.
func (in *inliner) namedMacro(name, target, content string) ([]ast.Node, bool) {
	experimental := in.p.attrs.has("experimental")
	switch name {
	case "link":
		if target == "" {
			return nil, false
		}
		return []ast.Node{in.link(target, content)}, true
	case "mailto":
		if target == "" {
			return nil, false
		}
		return []ast.Node{in.link("mailto:"+target, content)}, true
	case "image":
		if target == "" {
			return nil, false
		}
		return []ast.Node{in.p.image(target, parseAttrList(content))}, true
	case "xref":
		if target == "" {
			return nil, false
		}
		return in.xref(target, content), true
	case "footnote", "footnoteref":
		id := target
		if name == "footnoteref" {
			id, content, _ = strings.Cut(content, ",")
		}
		return []ast.Node{in.p.footnote(id, content)}, true
	case "kbd":
		if !experimental {
			return nil, false
		}
		return []ast.Node{gast.NewKeyboard(splitKeys(content)...)}, true
	case "btn":
		if !experimental {
			return nil, false
		}
		return []ast.Node{in.p.text("["), strong(in.p.text(content)), in.p.text("]")}, true
	case "menu":
		if !experimental {
			return nil, false
		}
		items := []string{target}
		if content = strings.TrimSpace(content); content != "" {
			for _, item := range strings.Split(content, ">") {
				items = append(items, strings.TrimSpace(item))
			}
		}
		return []ast.Node{strong(in.p.text(strings.Join(items, " › ")))}, true
	case "anchor":
		in.p.registerRef(target, content)
		return []ast.Node{}, true
	case "indexterm":
		return []ast.Node{}, true
	case "indexterm2":
		return in.parse(content), true
	case stemStyle, "latexmath", "asciimath":
		cs := ast.NewCodeSpan()
		cs.AppendChild(cs, in.p.text(in.unpass(content)))
		return []ast.Node{cs}, true
	case "icon":
		if content != "" {
			if alt := parseAttrList(content).named["alt"]; alt != "" {
				return []ast.Node{in.p.text("[" + alt + "]")}, true
			}
		}
		return []ast.Node{in.p.text("[" + target + "]")}, true
	}
	return nil, false
}

func strong(children ...ast.Node) ast.Node {
	n := ast.NewEmphasis(2)
	for _, c := range children {
		n.AppendChild(n, c)
	}
	return n
}

// splitKeys splits the keys of a kbd macro, such as "Ctrl+Shift+N",
// "Ctrl,+" or "Ctrl++".
func splitKeys(s string) []string {
	s = strings.TrimSpace(s)
	sep := "+"
	if strings.Contains(s, ",") && len(s) > 1 {
		sep = ","
	}
	keys := make([]string, 0, strings.Count(s, sep)+1)
	if strings.HasSuffix(s, sep+sep) {
		s = strings.TrimSuffix(s, sep)
		defer func() { keys[len(keys)-1] = sep }()
	}
	for _, k := range strings.Split(s, sep) {
		keys = append(keys, strings.TrimSpace(k))
	}
	return keys
}

var (
	textReplacer = strings.NewReplacer(
		"(C)", "©",
		"(R)", "®",
		"(TM)", "™",
		"...", "…",
		"->", "→",
		"=>", "⇒",
		"<-", "←",
		"<=", "⇐",
		"`'", "’",
	)
	spacedDashRx = regexp.MustCompile(`(^| )--( |$)`)
	wordDashRx   = regexp.MustCompile(`(\w)--(\w)`)
	apostropheRx = regexp.MustCompile(`([\p{L}\p{N}])'(\p{L})`)
)

// replaceText applies Asciidoctor's replacements: typographic characters for
// their ASCII forms.
func replaceText(s string) string {
	if strings.Contains(s, "--") {
		s = spacedDashRx.ReplaceAllString(s, "${1}—${2}")
		s = wordDashRx.ReplaceAllString(s, "$1—$2")
	}
	if strings.Contains(s, "'") {
		s = apostropheRx.ReplaceAllString(s, "$1’$2")
	}
	return textReplacer.Replace(s)
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 0x80 || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')
}
