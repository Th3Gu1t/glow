package asciidoc

import (
	"regexp"
	"strconv"
	"strings"

	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
)

// directivePrefix starts the lines the preprocessor adds to set an attribute
// wherever they are, even in a paragraph, such as the level offset of an
// included file.
const directivePrefix = "\x00"

// A lineReader reads the lines of a document, or of a block's content.
type lineReader struct {
	lines []string
	pos   int
	// directive applies the attribute entries of directive lines.
	directive func(string) bool
}

// reader returns a reader of lines.
func (p *parser) reader(lines []string) *lineReader {
	return &lineReader{lines: lines, directive: p.attrs.entry}
}

// skipDirectives applies the directive lines at the current line.
func (r *lineReader) skipDirectives() {
	for r.pos < len(r.lines) && strings.HasPrefix(r.lines[r.pos], directivePrefix) {
		if r.directive != nil {
			r.directive(strings.TrimPrefix(r.lines[r.pos], directivePrefix))
		}
		r.pos++
	}
}

func (r *lineReader) eof() bool {
	r.skipDirectives()
	return r.pos >= len(r.lines)
}

func (r *lineReader) peek() string {
	if r.eof() {
		return ""
	}
	return r.lines[r.pos]
}

// peekAt returns the line n lines after the current one, directive lines
// aside.
func (r *lineReader) peekAt(n int) (string, bool) {
	r.skipDirectives()
	for i := r.pos; i < len(r.lines); i++ {
		if strings.HasPrefix(r.lines[i], directivePrefix) {
			continue
		}
		if n == 0 {
			return r.lines[i], true
		}
		n--
	}
	return "", false
}

// advance moves past n lines, directive lines aside.
func (r *lineReader) advance(n int) {
	for range n {
		r.next()
	}
}

func (r *lineReader) next() string {
	l := r.peek()
	if !r.eof() {
		r.pos++
	}
	return l
}

// readDelimited reads the content of the delimited block whose opening
// delimiter is the current line, up to its closing delimiter.
func (r *lineReader) readDelimited() []string {
	open := r.next()
	closing := open
	if strings.HasPrefix(open, "```") {
		closing = "```"
	}
	var lines []string
	for r.pos < len(r.lines) {
		// Directive lines are kept, for the block's reader.
		l := r.lines[r.pos]
		r.pos++
		if l == closing {
			return lines
		}
		lines = append(lines, l)
	}
	return lines
}

func (r *lineReader) skipDelimited() { r.readDelimited() }

var (
	sectionRx       = regexp.MustCompile(`^(={1,6}|#{1,6})[ \t]+(\S.*?)(?:[ \t]+[=#]+)?$`)
	setextRx        = regexp.MustCompile(`^(=+|-+|~+|\^+|\++)$`)
	blockTitleRx    = regexp.MustCompile(`^\.(\.?[^ \t.].*)$`)
	blockAttrsRx    = regexp.MustCompile(`^\[(|[\w.#%{,"'].*)\]$`)
	blockAnchorRx   = regexp.MustCompile(`^\[\[([\p{L}_:][\w:.-]*)(?:,\s*(.+))?\]\]$`)
	blockMacroRx    = regexp.MustCompile(`^(image|video|audio|toc)::(\S*?)\[(.*)\]$`)
	admonitionRx    = regexp.MustCompile(`^(NOTE|TIP|IMPORTANT|WARNING|CAUTION):[ \t]+(.*)$`)
	thematicBreakRx = regexp.MustCompile(`^(?:'{3}|[-*_]{3}|- - -|\* \* \*|_ _ _)$`)
	delimiterRx     = regexp.MustCompile("^(?:-{4,}|\\.{4,}|={4,}|\\*{4,}|_{4,}|\\+{4,}|/{4,}|--|[|!,:]={3,}|```.*)$")
	calloutRx       = regexp.MustCompile(`(?:(?://|#|--|;;) ?)?(\\)?<(\d+|\.)>(?:\s|$)|<!--(\d+|\.)-->`)
)

// Block styles, which are also the kinds of delimited blocks.
const (
	commentStyle  = "comment"
	discreteStyle = "discrete"
	exampleStyle  = "example"
	fencedStyle   = "fenced"
	floatStyle    = "float"
	listingStyle  = "listing"
	literalStyle  = "literal"
	openStyle     = "open"
	passStyle     = "pass"
	quoteStyle    = "quote"
	sidebarStyle  = "sidebar"
	sourceStyle   = "source"
	stemStyle     = "stem"
	tableStyle    = "table"
	verseStyle    = "verse"
)

// isAdmonition reports whether style is the style of an admonition, such as
// NOTE.
func isAdmonition(style string) bool {
	switch style {
	case "NOTE", "TIP", "IMPORTANT", "WARNING", "CAUTION":
		return true
	}
	return false
}

// isStem reports whether style is the style of a block of mathematics.
func isStem(style string) bool {
	return style == stemStyle || style == "latexmath" || style == "asciimath"
}

func isLineComment(line string) bool {
	return strings.HasPrefix(line, "//") && !strings.HasPrefix(line, "///")
}

func isCommentDelimiter(line string) bool {
	return len(line) >= 4 && strings.Trim(line, "/") == ""
}

// delimiter returns the kind of block a delimiter line opens, or "".
func delimiter(line string) string {
	if !delimiterRx.MatchString(line) {
		return ""
	}
	switch {
	case strings.HasPrefix(line, "```"):
		return fencedStyle
	case line == "--":
		return openStyle
	case strings.HasSuffix(line, "==="):
		if line[0] != '=' {
			return tableStyle
		}
	}
	switch line[0] {
	case '-':
		return listingStyle
	case '.':
		return literalStyle
	case '=':
		return exampleStyle
	case '*':
		return sidebarStyle
	case '_':
		return quoteStyle
	case '+':
		return passStyle
	case '/':
		return commentStyle
	}
	return ""
}

// blockCtx is the context blocks are parsed in.
type blockCtx struct {
	// top reports whether sections can start, outside delimited blocks.
	top bool
	// list reports whether the block is attached to a list item, whose
	// following items end it.
	list bool
}

// parseBlocks parses the blocks of r into parent.
func (p *parser) parseBlocks(r *lineReader, parent ast.Node, ctx blockCtx) {
	for !r.eof() {
		p.parseBlock(r, parent, ctx)
	}
}

// parseBlock parses the next block of r, with its attributes and title, into
// parent.
func (p *parser) parseBlock(r *lineReader, parent ast.Node, ctx blockCtx) {
	attrs := newAttrList()
	var title string
	for !r.eof() {
		line := r.peek()
		switch {
		case line == "":
			r.next()
			continue
		case isCommentDelimiter(line):
			r.skipDelimited()
			continue
		case isLineComment(line):
			r.next()
			continue
		case p.attrs.entry(line):
			r.next()
			for strings.HasSuffix(line, ` \`) && !r.eof() {
				// A value continued on the next line.
				line = strings.TrimSuffix(line, `\`) + strings.TrimSpace(r.next())
				p.attrs.entry(line)
			}
			continue
		}
		if m := blockAnchorRx.FindStringSubmatch(line); m != nil {
			attrs.id = m[1]
			if m[2] != "" {
				attrs.named["reftext"] = m[2]
			}
			r.next()
			continue
		}
		if m := blockAttrsRx.FindStringSubmatch(line); m != nil && !strings.HasPrefix(line, "[[") {
			attrs.merge(parseAttrList(p.attrs.substitute(m[1])))
			r.next()
			continue
		}
		if m := blockTitleRx.FindStringSubmatch(line); m != nil && !orderedRx.MatchString(line) {
			title = m[1]
			r.next()
			continue
		}
		p.block(r, parent, ctx, attrs, title)
		return
	}
}

// block parses the block at the current line, whose attributes and title
// have been read.
func (p *parser) block(r *lineReader, parent ast.Node, ctx blockCtx, attrs *attrList, title string) {
	line := r.peek()
	style := attrs.style()

	if m := sectionRx.FindStringSubmatch(line); m != nil && (ctx.top || style == discreteStyle || style == floatStyle) {
		r.next()
		p.section(parent, len(m[1])-1, m[2], attrs, ctx.top)
		return
	}
	if ctx.top && p.isSetextTitle(r) {
		titleLine := r.next()
		underline := r.next()
		level := strings.Index("=-~^+", underline[:1])
		p.section(parent, level, titleLine, attrs, true)
		return
	}
	if kind := delimiter(line); kind != "" {
		p.delimitedBlock(r, parent, kind, attrs, title)
		return
	}
	if thematicBreakRx.MatchString(line) || line == "<<<" {
		r.next()
		p.addTitle(parent, title)
		parent.AppendChild(parent, ast.NewThematicBreak())
		return
	}
	if m := blockMacroRx.FindStringSubmatch(line); m != nil {
		r.next()
		p.blockMacro(parent, m[1], m[2], parseAttrList(p.attrs.substitute(m[3])), title)
		return
	}
	if kind, _ := listMarker(line); kind != "" {
		p.addTitle(parent, title)
		p.list(r, parent, attrs, nil)
		return
	}
	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		if style == "" || style == literalStyle {
			lines := readParagraphLines(r, ctx)
			p.addTitle(parent, title)
			parent.AppendChild(parent, p.codeBlock(dedent(lines), "", false, attrs))
			return
		}
	}
	if strings.HasPrefix(line, "> ") || line == ">" {
		p.markdownQuote(r, parent, title)
		return
	}
	p.paragraph(r, parent, ctx, attrs, title)
}

// isSetextTitle reports whether the current line is the title of a section
// underlined on the next line, a syntax Asciidoctor still supports.
func (p *parser) isSetextTitle(r *lineReader) bool {
	line := r.peek()
	underline, ok := r.peekAt(1)
	if !ok || !setextRx.MatchString(underline) || line == "" || !isWordByte(line[0]) {
		return false
	}
	if _, rest := listMarker(line); rest != "" {
		return false
	}
	diff := len([]rune(line)) - len(underline)
	return diff >= -1 && diff <= 1 && len(underline) >= 2
}

// addTitle adds the title of a block, if any, before it.
func (p *parser) addTitle(parent ast.Node, title string) {
	if title == "" {
		return
	}
	parent.AppendChild(parent, p.blockTitle("", title))
}

func (p *parser) blockTitle(caption, title string) ast.Node {
	t := gast.NewBlockTitle()
	if caption != "" {
		t.AppendChild(t, p.text(caption))
	}
	appendAll(t, p.inlines(title, false))
	return t
}

// specialSections are the section styles which are not numbered.
var specialSections = map[string]bool{
	"abstract": true, "acknowledgments": true, "bibliography": true,
	"colophon": true, "dedication": true, "glossary": true, "index": true,
	"preface": true,
}

// section adds the title of a section of the given level, 0 for the
// document's title.
func (p *parser) section(parent ast.Node, level int, title string, attrs *attrList, numbered bool) {
	if p.preamble && p.toc == nil && parent == p.doc {
		p.toc = ast.NewParagraph()
		parent.AppendChild(parent, p.toc)
		p.preamble = false
	}

	level += atoiOr(p.attrs.getOr("leveloffset", "0"), 0)
	level = max(0, min(level, 5))
	style := attrs.style()
	discrete := style == discreteStyle || style == floatStyle

	title = strings.TrimSpace(title)
	prefix := ""
	switch {
	case discrete || !numbered:
	case style == "appendix":
		p.appendix++
		p.sectNumbers = []int{p.appendix}
		if caption := p.attrs.getOr("appendix-caption", ""); caption != "" {
			prefix = caption + " " + letter(p.appendix) + ": "
		} else {
			prefix = letter(p.appendix) + ". "
		}
	case specialSections[style]:
	case p.attrs.has("sectnums") && level >= 1 && level <= atoiOr(p.attrs.getOr("sectnumlevels", "3"), 3):
		prefix = p.sectionNumber(level)
	}

	id := attrs.id
	if id == "" && p.attrs.has("sectids") {
		id = p.generateID(title)
	}
	reftext := firstNonEmpty(attrs.named["reftext"], title)
	if id != "" {
		p.registerRef(id, reftext)
	}
	if !discrete {
		p.sections = append(p.sections, tocEntry{level: level, title: prefix + title, id: id})
	}

	h := ast.NewHeading(level + 1)
	if prefix != "" {
		h.AppendChild(h, p.text(prefix))
	}
	appendAll(h, p.inlines(title, false))
	parent.AppendChild(parent, h)
}

// sectionNumber returns the number of the next section of level, such as
// "2.1. ".
func (p *parser) sectionNumber(level int) string {
	for len(p.sectNumbers) < level {
		p.sectNumbers = append(p.sectNumbers, 0)
	}
	p.sectNumbers = p.sectNumbers[:level]
	p.sectNumbers[level-1]++
	var b strings.Builder
	for i, n := range p.sectNumbers {
		if i == 0 && p.appendix > 0 {
			b.WriteString(letter(n))
		} else {
			b.WriteString(strconv.Itoa(n))
		}
		b.WriteString(".")
	}
	return b.String() + " "
}

var idInvalidRx = regexp.MustCompile(`<[^>]+>|&[a-zA-Z0-9#]+;|[^\p{L}\p{N}_ .-]`)

// generateID returns the id Asciidoctor generates for a section title, such
// as "_a_section" for "A section".
func (p *parser) generateID(title string) string {
	prefix := p.attrs.getOr("idprefix", "_")
	sep := p.attrs.getOr("idseparator", "_")
	s := strings.ToLower(p.attrs.substitute(title))
	s = idInvalidRx.ReplaceAllString(s, "")
	s = strings.NewReplacer(" ", sep, ".", sep, "-", sep).Replace(s)
	if sep != "" {
		for strings.Contains(s, sep+sep) {
			s = strings.ReplaceAll(s, sep+sep, sep)
		}
		s = strings.Trim(s, sep)
	}
	id := prefix + s
	p.ids[id]++
	if n := p.ids[id]; n > 1 {
		id += sep + strconv.Itoa(n)
	}
	return id
}

// readParagraphLines reads the lines of a paragraph, up to a blank line, or,
// in a list, up to a list item or a list continuation.
func readParagraphLines(r *lineReader, ctx blockCtx) []string {
	lines := []string{r.next()}
	for !r.eof() {
		line := r.peek()
		if line == "" {
			break
		}
		if ctx.list {
			if kind, _ := listMarker(line); kind != "" || line == "+" {
				break
			}
		}
		if isLineComment(line) {
			r.next()
			continue
		}
		lines = append(lines, r.next())
	}
	return lines
}

// paragraph parses a paragraph, or the block its style makes it.
func (p *parser) paragraph(r *lineReader, parent ast.Node, ctx blockCtx, attrs *attrList, title string) {
	lines := readParagraphLines(r, ctx)
	style := attrs.style()
	text := strings.Join(lines, "\n")
	hardbreaks := attrs.option("hardbreaks") || p.attrs.has("hardbreaks-option") || p.attrs.has("hardbreaks")

	if m := admonitionRx.FindStringSubmatch(lines[0]); m != nil && style == "" {
		style = m[1]
		text = strings.Join(append([]string{m[2]}, lines[1:]...), "\n")
	}

	if isAdmonition(style) {
		q := alert(style)
		p.addTitle(q, title)
		q.AppendChild(q, p.para(text, hardbreaks))
		parent.AppendChild(parent, q)
		return
	}
	if isStem(style) {
		p.addTitle(parent, title)
		parent.AppendChild(parent, p.codeBlock(lines, "", false, attrs))
		return
	}

	switch style {
	case quoteStyle, verseStyle:
		p.addTitle(parent, title)
		parent.AppendChild(parent, p.quote(attrs, func(q ast.Node) {
			q.AppendChild(q, p.para(text, hardbreaks || style == verseStyle))
		}))
		return
	case literalStyle, listingStyle, sourceStyle:
		p.addTitle(parent, title)
		parent.AppendChild(parent, p.codeBlock(lines, p.language(attrs), style != literalStyle, attrs))
		return
	case sidebarStyle, exampleStyle:
		c := p.container(style, attrs, title)
		c.AppendChild(c, p.para(text, hardbreaks))
		parent.AppendChild(parent, c)
		return
	case passStyle:
		p.htmlBlocks(parent, p.passSubs(text, attrs))
		return
	case commentStyle:
		return
	}

	if q := p.airQuote(lines); q != nil {
		p.addTitle(parent, title)
		parent.AppendChild(parent, q)
		return
	}

	p.addTitle(parent, title)
	parent.AppendChild(parent, p.para(text, hardbreaks))
}

// para returns a paragraph of inline content.
func (p *parser) para(text string, hardbreaks bool) ast.Node {
	para := ast.NewParagraph()
	appendAll(para, p.inlines(text, hardbreaks))
	return para
}

// airQuote returns the quote of a paragraph between double quotes, followed
// by a line of attribution, such as:
//
//	"I hold it that a little rebellion now and then is a good thing."
//	-- Thomas Jefferson, Papers of Thomas Jefferson
func (p *parser) airQuote(lines []string) ast.Node {
	n := len(lines)
	if n < 2 || !strings.HasPrefix(lines[0], `"`) || !strings.HasSuffix(lines[n-2], `"`) || !strings.HasPrefix(lines[n-1], "-- ") {
		return nil
	}
	text := strings.Join(lines[:n-1], "\n")
	text = text[1 : len(text)-1]
	author, cite, _ := strings.Cut(strings.TrimPrefix(lines[n-1], "-- "), ",")
	attrs := newAttrList()
	attrs.named["attribution"] = strings.TrimSpace(author)
	attrs.named["citetitle"] = strings.TrimSpace(cite)
	return p.quote(attrs, func(q ast.Node) {
		q.AppendChild(q, p.para(text, false))
	})
}

// quote returns a blockquote with the content fill adds, and the
// attribution of attrs.
func (p *parser) quote(attrs *attrList, fill func(ast.Node)) ast.Node {
	q := ast.NewBlockquote()
	fill(q)
	author := attrs.pos(2, "attribution")
	cite := attrs.pos(3, "citetitle")
	if author != "" || cite != "" {
		a := gast.NewAttribution()
		appendAll(a, p.inlines(strings.Join(nonEmpty(author, cite), ", "), false))
		q.AppendChild(q, a)
	}
	return q
}

// markdownQuote parses a Markdown-style blockquote, whose lines start with
// "> ".
func (p *parser) markdownQuote(r *lineReader, parent ast.Node, title string) {
	var lines []string
	for !r.eof() && strings.HasPrefix(r.peek(), ">") {
		l := strings.TrimPrefix(r.next(), ">")
		lines = append(lines, strings.TrimPrefix(l, " "))
	}
	p.addTitle(parent, title)
	q := ast.NewBlockquote()
	p.parseBlocks(p.reader(lines), q, blockCtx{})
	parent.AppendChild(parent, q)
}

// container returns a sidebar or an example, with its title.
func (p *parser) container(kind string, attrs *attrList, title string) ast.Node {
	var c ast.Node = gast.NewSidebar()
	caption := ""
	if kind == exampleStyle {
		c = gast.NewExample()
		switch {
		case attrs.option("collapsible"):
			title = firstNonEmpty(title, "Details")
		case title != "":
			caption = p.caption(exampleStyle)
		}
	}
	if title != "" {
		c.AppendChild(c, p.blockTitle(caption, title))
	}
	return c
}

// language returns the language of a source block.
func (p *parser) language(attrs *attrList) string {
	if lang := attrs.pos(2, "language"); lang != "" {
		return lang
	}
	if attrs.style() == sourceStyle || attrs.style() == "" {
		return p.attrs.getOr("source-language", "")
	}
	return ""
}

// codeBlock returns a code block of lines, highlighted as language if fenced.
func (p *parser) codeBlock(lines []string, language string, fenced bool, attrs *attrList) ast.Node {
	if subs := attrs.named["subs"]; strings.Contains(subs, "attributes") || strings.Contains(subs, "normal") {
		for i, l := range lines {
			lines[i] = p.attrs.substitute(l)
		}
	}
	// Like Asciidoctor, without its leading and trailing blank lines.
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = callouts(lines)

	var code ast.Node
	if fenced || language != "" {
		var info *ast.Text
		if language != "" {
			info = p.text(language)
		}
		fcb := ast.NewFencedCodeBlock(info)
		for _, l := range lines {
			fcb.Lines().Append(p.segment(l + "\n"))
		}
		code = fcb
	} else {
		cb := ast.NewCodeBlock()
		for _, l := range lines {
			cb.Lines().Append(p.segment(l + "\n"))
		}
		code = cb
	}
	return code
}

// callouts replaces the callout markers of the lines of a code block, such
// as "<1>" or "// <1>", by circled numbers.
func callouts(lines []string) []string {
	auto := 0
	for i, l := range lines {
		if !strings.Contains(l, "<") {
			continue
		}
		lines[i] = calloutRx.ReplaceAllStringFunc(l, func(m string) string {
			g := calloutRx.FindStringSubmatch(m)
			if g[1] != "" {
				// Escaped.
				return strings.Replace(m, `\`, "", 1)
			}
			n := firstNonEmpty(g[2], g[3])
			if n == "." {
				auto++
				n = strconv.Itoa(auto)
			}
			// The comment the marker is in is kept, for the highlighting
			// of the code.
			prefix := ""
			if i := strings.Index(m, "<"); i > 0 {
				prefix = m[:i]
			}
			trailing := ""
			if strings.HasSuffix(m, " ") || strings.HasSuffix(m, "\t") {
				trailing = m[len(m)-1:]
			}
			return prefix + circled(n) + trailing
		})
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return lines
}

// circled returns the number n in a circle, such as "①".
func circled(n string) string {
	i, err := strconv.Atoi(n)
	if err != nil || i < 1 || i > 20 {
		return "(" + n + ")"
	}
	return string([]rune("①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳")[i-1])
}

// delimitedBlock parses a delimited block of the given kind.
func (p *parser) delimitedBlock(r *lineReader, parent ast.Node, kind string, attrs *attrList, title string) {
	open := r.peek()
	lines := r.readDelimited()
	style := attrs.style()
	if isAdmonition(style) && (kind == exampleStyle || kind == quoteStyle || kind == openStyle) {
		q := alert(style)
		p.addTitle(q, title)
		p.parseBlocks(p.reader(lines), q, blockCtx{})
		parent.AppendChild(parent, q)
		return
	}
	if kind == openStyle && style != "" && style != "abstract" && style != "partintro" && style != openStyle {
		// An open block can stand for most blocks.
		switch style {
		case sourceStyle, listingStyle:
			kind = listingStyle
		case literalStyle:
			kind = literalStyle
		case sidebarStyle:
			kind = sidebarStyle
		case exampleStyle:
			kind = exampleStyle
		case quoteStyle, verseStyle:
			kind = quoteStyle
		case passStyle, stemStyle:
			kind = passStyle
		case commentStyle:
			kind = commentStyle
		}
	}

	switch kind {
	case commentStyle:
		return
	case listingStyle, fencedStyle:
		lang := p.language(attrs)
		if kind == fencedStyle {
			lang = strings.TrimSpace(strings.TrimPrefix(open, "```"))
			lang, _, _ = strings.Cut(lang, ",")
		}
		p.addTitle(parent, title)
		if style == literalStyle {
			parent.AppendChild(parent, p.codeBlock(lines, "", false, attrs))
			return
		}
		parent.AppendChild(parent, p.codeBlock(lines, lang, true, attrs))
	case literalStyle:
		p.addTitle(parent, title)
		if style == sourceStyle || style == listingStyle {
			parent.AppendChild(parent, p.codeBlock(lines, p.language(attrs), true, attrs))
			return
		}
		parent.AppendChild(parent, p.codeBlock(lines, "", false, attrs))
	case passStyle:
		p.addTitle(parent, title)
		if isStem(style) {
			parent.AppendChild(parent, p.codeBlock(lines, "", false, attrs))
			return
		}
		// Raw content, usually HTML.
		p.htmlBlocks(parent, p.passSubs(strings.Join(lines, "\n"), attrs))
	case exampleStyle:
		c := p.container(exampleStyle, attrs, title)
		p.parseBlocks(p.reader(lines), c, blockCtx{})
		parent.AppendChild(parent, c)
	case sidebarStyle:
		c := p.container(sidebarStyle, attrs, title)
		p.parseBlocks(p.reader(lines), c, blockCtx{})
		parent.AppendChild(parent, c)
	case quoteStyle:
		p.addTitle(parent, title)
		switch style {
		case verseStyle:
			parent.AppendChild(parent, p.quote(attrs, func(q ast.Node) {
				for _, stanza := range stanzas(lines) {
					q.AppendChild(q, p.para(strings.Join(stanza, "\n"), true))
				}
			}))
			return
		}
		parent.AppendChild(parent, p.quote(attrs, func(q ast.Node) {
			p.parseBlocks(p.reader(lines), q, blockCtx{})
		}))
	case openStyle:
		p.addTitle(parent, title)
		p.parseBlocks(p.reader(lines), parent, blockCtx{})
	case tableStyle:
		p.table(parent, open, lines, attrs, title)
	}
}

// passSubs applies to the content of a passthrough the substitutions its
// subs attribute asks for: attribute references only, as formatting is
// HTML's.
func (p *parser) passSubs(text string, attrs *attrList) string {
	if subs := attrs.named["subs"]; strings.Contains(subs, "attributes") || strings.Contains(subs, "normal") {
		return p.attrs.substitute(text)
	}
	return text
}

// stanzas splits the lines of a verse at its blank lines.
func stanzas(lines []string) [][]string {
	var out [][]string
	var cur []string
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			if len(cur) > 0 {
				out = append(out, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, l)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// blockMacro adds the block of a block macro, such as image::target[].
func (p *parser) blockMacro(parent ast.Node, name, target string, macroAttrs *attrList, title string) {
	switch name {
	case "image":
		para := ast.NewParagraph()
		para.AppendChild(para, p.image(target, macroAttrs))
		parent.AppendChild(parent, para)
		if title = firstNonEmpty(title, macroAttrs.named["title"]); title != "" {
			parent.AppendChild(parent, p.blockTitle(p.caption("figure"), title))
		}
	case "video", "audio":
		p.addTitle(parent, title)
		url := p.attrs.substitute(target)
		switch macroAttrs.style() {
		case "youtube":
			url = "https://www.youtube.com/watch?v=" + url
		case "vimeo":
			url = "https://vimeo.com/" + url
		}
		label := "Video"
		if name == "audio" {
			label = "Audio"
		}
		para := ast.NewParagraph()
		para.AppendChild(para, p.text(label+": "))
		para.AppendChild(para, ast.NewAutoLink(ast.AutoLinkURL, p.text(url)))
		parent.AppendChild(parent, para)
	case "toc":
		if p.attrs.getOr("toc", "") == "macro" && p.toc == nil {
			p.toc = ast.NewParagraph()
			parent.AppendChild(parent, p.toc)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// letter returns the n-th letter of the alphabet, from 1, as appendices are
// numbered.
func letter(n int) string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if n < 1 || n > len(letters) {
		return strconv.Itoa(n)
	}
	return letters[n-1 : n]
}

func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}
