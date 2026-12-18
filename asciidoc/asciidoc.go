// Package asciidoc parses AsciiDoc documents into syntax trees that glamour
// renders.
//
// The tree is made of goldmark's nodes, and of glamour's for what Markdown has
// no syntax for, such as block titles, sidebars and examples. It follows the
// rendering of Asciidoctor, the reference implementation of AsciiDoc, with
// what a terminal can show.
package asciidoc

import (
	"path/filepath"
	"strings"

	"charm.land/glamour/v2/ansi"
	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// Extensions are the file name extensions of AsciiDoc documents.
var Extensions = []string{".adoc", ".asciidoc"}

// IsFile reports whether name has an AsciiDoc extension.
func IsFile(name string) bool {
	ext := filepath.Ext(name)
	for _, e := range Extensions {
		if strings.EqualFold(ext, e) {
			return true
		}
	}
	return false
}

// Options configure the parsing of a document.
type Options struct {
	// Path is the path of the document's file, if it is a local file. It
	// sets the docname, docfile and docdir attributes, and enables
	// includes: the document can include the files of its directory and
	// of its subdirectories, as in Asciidoctor's safe mode.
	Path string

	// Attributes are set before the document's own, which can't change
	// them, as with Asciidoctor's -a option.
	Attributes map[string]string
}

// Parse parses an AsciiDoc document. It returns the root of its syntax tree,
// and the source the tree's text segments refer to.
func Parse(src []byte, opts Options) (ast.Node, []byte) {
	attrs := newAttributes(opts.Attributes)
	pp := &preprocessor{attrs: attrs.clone()}
	file := "<stdin>"
	if opts.Path != "" {
		file = opts.Path
		pp.root = filepath.Dir(opts.Path)
		base := filepath.Base(opts.Path)
		ext := filepath.Ext(base)
		for k, v := range map[string]string{
			"docfile":       opts.Path,
			"docdir":        filepath.Dir(opts.Path),
			"docname":       strings.TrimSuffix(base, ext),
			"docfilesuffix": ext,
		} {
			attrs.set(k, v)
			pp.attrs.set(k, v)
		}
	}
	lines := pp.process(splitLines(string(src)), file, 0)

	p := &parser{
		attrs:       attrs,
		doc:         ast.NewDocument(),
		refs:        map[string]string{},
		ids:         map[string]int{},
		footnoteIDs: map[string]int{},
	}
	r := p.reader(lines)
	p.header(r)
	p.parseBlocks(r, p.doc, blockCtx{top: true})
	p.finish()
	return p.doc, p.src
}

// A parser builds the syntax tree of a document.
type parser struct {
	// src is the text the tree's segments refer to: the document's text,
	// substitutions applied.
	src   []byte
	attrs *attributes
	doc   *ast.Document

	// refs are the reference texts of the document's anchors, by id.
	refs map[string]string
	// ids counts the generated ids, to make them unique.
	ids map[string]int
	// xrefs are the cross references whose text is the title of what they
	// refer to, known once the whole document is parsed.
	xrefs []xref

	footnotes   []*astext.Footnote
	footnoteIDs map[string]int

	sections []tocEntry
	// toc is where the table of contents goes, if any.
	toc ast.Node

	sectNumbers []int
	appendix    int
	captions    map[string]int
	preamble    bool
}

// An xref is a cross reference whose text is the title of what it refers
// to. node is the link to another document, or the placeholder of the text.
type xref struct {
	node ast.Node
	id   string
	dest string
}

type tocEntry struct {
	level int
	title string
	id    string
}

// text returns a text node holding s.
func (p *parser) text(s string) *ast.Text {
	return ast.NewTextSegment(p.segment(s))
}

// segment adds s to the source and returns its segment.
func (p *parser) segment(s string) text.Segment {
	start := len(p.src)
	p.src = append(p.src, s...)
	return text.NewSegment(start, len(p.src))
}

// registerRef records the reference text of an anchor.
func (p *parser) registerRef(id, reftext string) {
	if _, ok := p.refs[id]; !ok || reftext != "" {
		p.refs[id] = reftext
	}
}

// caption returns the caption of the next block of a kind, such as "Table
// 1. ", if the document has one for it.
func (p *parser) caption(kind string) string {
	label, ok := p.attrs.get(kind + "-caption")
	if !ok || label == "" {
		return ""
	}
	if p.captions == nil {
		p.captions = map[string]int{}
	}
	p.captions[kind]++
	return label + " " + itoa(p.captions[kind]) + ". "
}

// header parses the document header: its title, authors, revision and
// attributes.
func (p *parser) header(r *lineReader) {
	for !r.eof() {
		line := r.peek()
		switch {
		case line == "", isLineComment(line):
			r.next()
			continue
		case isCommentDelimiter(line):
			r.skipDelimited()
			continue
		case p.attrs.entry(line):
			r.next()
			continue
		}
		break
	}
	if r.eof() {
		return
	}
	m := sectionRx.FindStringSubmatch(r.peek())
	if m == nil || len(m[1]) != 1 {
		return
	}
	r.next()
	title := strings.TrimSpace(m[2])
	p.attrs.set("doctitle", p.attrs.substitute(title))

	var authors, revision string
	for i := 0; !r.eof(); i++ {
		line := r.peek()
		if line == "" {
			break
		}
		r.next()
		switch {
		case isLineComment(line), p.attrs.entry(line):
		case i == 0:
			authors = p.parseAuthors(line)
		case i == 1:
			revision = p.parseRevision(line)
		}
	}
	if authors == "" {
		authors = p.attrs.getOr("author", "")
	}
	if revision == "" {
		revision = p.revisionLine()
	}

	if !p.attrs.has("notitle") || p.attrs.has("showtitle") {
		h := ast.NewHeading(1)
		appendAll(h, p.inlines(title, false))
		p.doc.AppendChild(p.doc, h)
	}
	if details := strings.TrimSpace(strings.Join(nonEmpty(authors, revision), "\n")); details != "" {
		para := ast.NewParagraph()
		for i, l := range strings.Split(details, "\n") {
			if i > 0 {
				para.AppendChild(para, p.hardBreak())
			}
			em := ast.NewEmphasis(1)
			em.AppendChild(em, p.text(l))
			para.AppendChild(para, em)
		}
		p.doc.AppendChild(p.doc, para)
	}
	switch p.attrs.getOr("toc", "-") {
	case "-", "macro":
	case "preamble":
		p.preamble = true
	default:
		p.toc = ast.NewParagraph()
		p.doc.AppendChild(p.doc, p.toc)
	}
}

// parseAuthors parses the author line of the header, such as
// "Kismet R. Lee <kismet@asciidoctor.org>; B. Steppenwolf", sets the author
// attributes and returns the authors' names.
func (p *parser) parseAuthors(line string) string {
	var names []string
	for i, a := range strings.Split(line, ";") {
		a = strings.TrimSpace(a)
		name, email, _ := strings.Cut(a, "<")
		name = strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
		email = strings.TrimSuffix(strings.TrimSpace(email), ">")
		if name == "" {
			continue
		}
		names = append(names, name)
		suffix := ""
		if i > 0 {
			suffix = "_" + itoa(i+1)
		}
		p.attrs.set("author"+suffix, name)
		if email != "" {
			p.attrs.set("email"+suffix, email)
		}
		parts := strings.Fields(name)
		p.attrs.set("firstname"+suffix, parts[0])
		if len(parts) > 1 {
			p.attrs.set("lastname"+suffix, parts[len(parts)-1])
		}
		if len(parts) > 2 {
			p.attrs.set("middlename"+suffix, strings.Join(parts[1:len(parts)-1], " "))
		}
	}
	p.attrs.set("authorcount", itoa(len(names)))
	return strings.Join(names, ", ")
}

// parseRevision parses the revision line of the header, such as
// "v1.0, 2019-01-01: Initial release", sets the revision attributes and
// returns the line to show.
func (p *parser) parseRevision(line string) string {
	rest, remark, _ := strings.Cut(line, ":")
	number, date, hasDate := strings.Cut(rest, ",")
	number = strings.TrimSpace(number)
	if !hasDate && !strings.HasPrefix(strings.ToLower(number), "v") && !startsWithDigit(number) {
		// Only a date.
		date, number = number, ""
	}
	if number != "" {
		p.attrs.set("revnumber", strings.TrimPrefix(strings.TrimPrefix(number, "v"), "V"))
	}
	if date = strings.TrimSpace(date); date != "" {
		p.attrs.set("revdate", date)
	}
	if remark = strings.TrimSpace(remark); remark != "" {
		p.attrs.set("revremark", remark)
	}
	return p.revisionLine()
}

// revisionLine returns the revision, as shown below the title.
func (p *parser) revisionLine() string {
	var s string
	if n, ok := p.attrs.get("revnumber"); ok && n != "" {
		s = p.attrs.getOr("version-label", "Version") + " " + n
	}
	if d, ok := p.attrs.get("revdate"); ok && d != "" {
		if s != "" {
			s += ", "
		}
		s += d
	}
	if r, ok := p.attrs.get("revremark"); ok && r != "" {
		if s != "" {
			s += ": "
		}
		s += r
	}
	return s
}

// finish completes the document once it is parsed: the text of cross
// references, the table of contents and the footnotes.
func (p *parser) finish() {
	for _, x := range p.xrefs {
		var nodes []ast.Node
		text, ok := p.refs[x.id]
		switch {
		case ok && text != "":
			nodes = p.inlines(text, false)
		case x.dest == "":
			nodes = []ast.Node{p.text("[" + x.id + "]")}
		default:
			nodes = []ast.Node{p.text(x.dest)}
		}
		if x.dest != "" {
			appendAll(x.node, nodes)
			continue
		}
		parent := x.node.Parent()
		if parent == nil {
			continue
		}
		for _, n := range nodes {
			parent.InsertBefore(parent, x.node, n)
		}
		parent.RemoveChild(parent, x.node)
	}

	if p.toc != nil {
		parent := p.toc.Parent()
		if toc := p.tableOfContents(); toc != nil {
			for _, n := range toc {
				parent.InsertBefore(parent, p.toc, n)
			}
		}
		parent.RemoveChild(parent, p.toc)
	}

	if len(p.footnotes) > 0 {
		list := astext.NewFootnoteList()
		for _, f := range p.footnotes {
			list.AppendChild(list, f)
		}
		p.doc.AppendChild(p.doc, list)
	}
}

// tableOfContents returns the nodes of the table of contents: its title, and
// the nested lists of the sections.
func (p *parser) tableOfContents() []ast.Node {
	levels := atoiOr(p.attrs.getOr("toclevels", "2"), 2)
	var entries []tocEntry
	for _, e := range p.sections {
		if e.level >= 1 && e.level <= levels {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	title := gast.NewBlockTitle()
	appendAll(title, p.inlines(p.attrs.getOr("toc-title", "Table of Contents"), false))
	list, _ := p.tocList(entries, 0)
	return []ast.Node{title, list}
}

// tocList returns the list of the entries from i at the level of entries[i],
// with those of deeper levels nested, and the index of the entry after them.
func (p *parser) tocList(entries []tocEntry, i int) (ast.Node, int) {
	level := entries[i].level
	list := ast.NewList('*')
	list.IsTight = true
	var item *ast.ListItem
	for i < len(entries) {
		e := entries[i]
		switch {
		case e.level < level:
			return list, i
		case e.level > level && item != nil:
			var sub ast.Node
			sub, i = p.tocList(entries, i)
			item.AppendChild(item, sub)
			continue
		}
		item = ast.NewListItem(2)
		tb := ast.NewTextBlock()
		appendAll(tb, p.flowInlines(e.title))
		item.AppendChild(item, tb)
		list.AppendChild(list, item)
		i++
	}
	return list, i
}

// footnote returns the reference to a footnote, defining it if text is
// given. A footnote with an id can be referred to again with its id alone.
func (p *parser) footnote(id, content string) ast.Node {
	content = strings.TrimSpace(content)
	if n, ok := p.footnoteIDs[id]; ok && id != "" && content == "" {
		return astext.NewFootnoteLink(n)
	}
	if content == "" {
		return p.text("[" + id + "]")
	}
	n := len(p.footnotes) + 1
	f := astext.NewFootnote([]byte(id))
	f.Index = n
	para := ast.NewParagraph()
	appendAll(para, p.inlines(content, false))
	f.AppendChild(f, para)
	p.footnotes = append(p.footnotes, f)
	if id != "" {
		p.footnoteIDs[id] = n
	}
	return astext.NewFootnoteLink(n)
}

// image returns an inline image node for target, an image of the imagesdir
// directory unless it is a URL or an absolute path.
func (p *parser) image(target string, attrs *attrList) ast.Node {
	target = p.attrs.substitute(target)
	if dir, ok := p.attrs.get("imagesdir"); ok && dir != "" &&
		!strings.Contains(target, "://") && !strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "data:") {
		target = strings.TrimSuffix(dir, "/") + "/" + target
	}
	alt := attrs.pos(1, "alt")
	if alt == "" {
		// Like Asciidoctor, the file name, without its extension.
		alt = strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
		alt = strings.NewReplacer("-", " ", "_", " ").Replace(alt)
	}
	img := ast.NewImage(ast.NewLink())
	img.Destination = []byte(target)
	img.AppendChild(img, p.text(alt))
	return img
}

// alert returns a blockquote rendered as an alert of the admonition label.
func alert(label string) *ast.Blockquote {
	q := ast.NewBlockquote()
	ansi.SetAlertKind(q, ansi.AlertKind(strings.ToLower(label)))
	return q
}

func appendAll(parent ast.Node, children []ast.Node) {
	for _, c := range children {
		parent.AppendChild(parent, c)
	}
}

func nonEmpty(s ...string) []string {
	var out []string
	for _, v := range s {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func startsWithDigit(s string) bool {
	return s != "" && s[0] >= '0' && s[0] <= '9'
}
