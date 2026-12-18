package asciidoc

import (
	"strconv"
	"strings"

	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The HTML of passthroughs is meant for a browser. It is rendered with the
// elements glamour has: formatted text, links, images, line breaks,
// paragraphs, headings, lists, quotes, code blocks, rules and tables. Other
// elements are rendered as their content, and those that hold no content to
// read, such as scripts, are dropped.

// parseHTML parses an HTML fragment.
func parseHTML(src string) []*html.Node {
	body := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(src), body)
	if err != nil {
		return nil
	}
	return nodes
}

// htmlBlocks adds the blocks of an HTML fragment to parent.
func (p *parser) htmlBlocks(parent ast.Node, src string) {
	p.htmlBlockNodes(parent, parseHTML(src))
}

// htmlInlines returns the inline nodes of an HTML fragment.
func (p *parser) htmlInlines(src string) []ast.Node {
	nodes := parseHTML(src)
	out := make([]ast.Node, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, p.htmlInline(n, false)...)
	}
	return trimSpaces(p, out)
}

// skippedElements hold no content to read.
var skippedElements = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Head: true, atom.Template: true,
	atom.Noscript: true, atom.Iframe: true, atom.Object: true, atom.Svg: true,
	atom.Math: true, atom.Input: true, atom.Select: true, atom.Button: true,
	atom.Textarea: true, atom.Video: true, atom.Audio: true, atom.Canvas: true,
	atom.Meta: true, atom.Link: true, atom.Title: true,
}

// blockElements are rendered as blocks; others are inline.
var blockElements = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.H1: true, atom.H2: true, atom.H3: true,
	atom.H4: true, atom.H5: true, atom.H6: true, atom.Ul: true, atom.Ol: true,
	atom.Li: true, atom.Pre: true, atom.Blockquote: true, atom.Hr: true,
	atom.Table: true, atom.Dl: true, atom.Section: true, atom.Article: true,
	atom.Main: true, atom.Header: true, atom.Footer: true, atom.Nav: true,
	atom.Aside: true, atom.Figure: true, atom.Figcaption: true,
	atom.Details: true, atom.Summary: true, atom.Address: true,
	atom.Center: true, atom.Fieldset: true, atom.Form: true,
}

// htmlBlockNodes adds the blocks of HTML nodes to parent. Consecutive inline
// nodes make a paragraph.
func (p *parser) htmlBlockNodes(parent ast.Node, nodes []*html.Node) {
	var inlines []ast.Node
	flush := func() {
		inlines = trimSpaces(p, inlines)
		if len(inlines) == 0 {
			return
		}
		para := ast.NewParagraph()
		appendAll(para, inlines)
		parent.AppendChild(parent, para)
		inlines = nil
	}
	for _, n := range nodes {
		if n.Type == html.ElementNode && blockElements[n.DataAtom] {
			flush()
			p.htmlBlock(parent, n)
			continue
		}
		inlines = append(inlines, p.htmlInline(n, false)...)
	}
	flush()
}

// children returns the children of an HTML node.
func htmlChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

// htmlBlock adds the block of an HTML element to parent.
func (p *parser) htmlBlock(parent ast.Node, n *html.Node) {
	switch n.DataAtom { //nolint:exhaustive // the other elements render as their content
	case atom.P, atom.Address, atom.Summary:
		inlines := p.htmlInlineChildren(n, false)
		if n.DataAtom == atom.Summary {
			inlines = []ast.Node{strong(inlines...)}
		}
		if len(inlines) > 0 {
			para := ast.NewParagraph()
			appendAll(para, inlines)
			parent.AppendChild(parent, para)
		}
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level, _ := strconv.Atoi(n.Data[1:])
		h := ast.NewHeading(level)
		appendAll(h, p.htmlInlineChildren(n, false))
		parent.AppendChild(parent, h)
	case atom.Figcaption:
		t := gast.NewBlockTitle()
		appendAll(t, p.htmlInlineChildren(n, false))
		parent.AppendChild(parent, t)
	case atom.Ul, atom.Ol:
		parent.AppendChild(parent, p.htmlList(n))
	case atom.Li:
		// An item outside of a list.
		p.htmlBlockNodes(parent, htmlChildren(n))
	case atom.Pre:
		text := strings.TrimSuffix(strings.TrimPrefix(htmlText(n), "\n"), "\n")
		parent.AppendChild(parent, p.codeBlock(strings.Split(text, "\n"), "", false, newAttrList()))
	case atom.Blockquote:
		q := ast.NewBlockquote()
		p.htmlBlockNodes(q, htmlChildren(n))
		parent.AppendChild(parent, q)
	case atom.Hr:
		parent.AppendChild(parent, ast.NewThematicBreak())
	case atom.Table:
		appendAll(parent, p.htmlTable(n))
	case atom.Dl:
		parent.AppendChild(parent, p.htmlDefinitions(n))
	default:
		p.htmlBlockNodes(parent, htmlChildren(n))
	}
}

// htmlList returns the list of a ul or ol element.
func (p *parser) htmlList(n *html.Node) ast.Node {
	ordered := n.DataAtom == atom.Ol
	list := ast.NewList('*')
	list.IsTight = true
	if ordered {
		list = ast.NewList('.')
		list.IsTight = true
		list.Start = atoiOr(htmlAttr(n, "start"), 1)
		switch htmlAttr(n, "type") {
		case "a":
			gast.SetNumbering(list, gast.NumberingLowerAlpha)
		case "A":
			gast.SetNumbering(list, gast.NumberingUpperAlpha)
		case "i":
			gast.SetNumbering(list, gast.NumberingLowerRoman)
		case "I":
			gast.SetNumbering(list, gast.NumberingUpperRoman)
		}
	}
	for _, c := range htmlChildren(n) {
		if c.Type != html.ElementNode || c.DataAtom != atom.Li {
			continue
		}
		item := ast.NewListItem(2)
		var inlines []*html.Node
		flush := func() {
			nodes := trimSpaces(p, p.htmlInlineNodes(inlines))
			inlines = nil
			if len(nodes) == 0 {
				return
			}
			tb := ast.NewTextBlock()
			appendAll(tb, nodes)
			item.AppendChild(item, tb)
		}
		for _, cc := range htmlChildren(c) {
			if cc.Type == html.ElementNode && (cc.DataAtom == atom.Ul || cc.DataAtom == atom.Ol) {
				flush()
				item.AppendChild(item, p.htmlList(cc))
				continue
			}
			inlines = append(inlines, cc)
		}
		flush()
		if item.ChildCount() == 0 {
			item.AppendChild(item, ast.NewTextBlock())
		}
		list.AppendChild(list, item)
	}
	return list
}

// htmlDefinitions returns the definition list of a dl element.
func (p *parser) htmlDefinitions(n *html.Node) ast.Node {
	dl := astext.NewDefinitionList(0, nil)
	for _, c := range htmlChildren(n) {
		if c.Type != html.ElementNode {
			continue
		}
		switch c.DataAtom { //nolint:exhaustive // the other elements render as their content
		case atom.Dt:
			term := astext.NewDefinitionTerm()
			appendAll(term, p.htmlInlineChildren(c, false))
			dl.AppendChild(dl, term)
		case atom.Dd:
			desc := astext.NewDefinitionDescription()
			tb := ast.NewTextBlock()
			appendAll(tb, p.htmlInlineChildren(c, false))
			desc.AppendChild(desc, tb)
			dl.AppendChild(dl, desc)
		}
	}
	return dl
}

// htmlTable returns the table of a table element, with its spans, after its
// caption.
func (p *parser) htmlTable(n *html.Node) []ast.Node {
	var rows []*html.Node
	var caption *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for _, c := range htmlChildren(n) {
			if c.Type != html.ElementNode {
				continue
			}
			switch c.DataAtom { //nolint:exhaustive // the other elements render as their content
			case atom.Tr:
				rows = append(rows, c)
			case atom.Caption:
				caption = c
			case atom.Thead, atom.Tbody, atom.Tfoot:
				walk(c)
			}
		}
	}
	walk(n)

	var cells []cell
	header := false
	ncols := 0
	for i, tr := range rows {
		width := 0
		allHeads := true
		for _, td := range htmlChildren(tr) {
			if td.Type != html.ElementNode || (td.DataAtom != atom.Td && td.DataAtom != atom.Th) {
				continue
			}
			c := cell{
				html:    td,
				colspan: max(atoiOr(htmlAttr(td, "colspan"), 1), 1),
				rowspan: max(atoiOr(htmlAttr(td, "rowspan"), 1), 1),
				repeat:  1,
				align:   astext.AlignNone,
			}
			if td.DataAtom != atom.Th {
				allHeads = false
			}
			width += c.colspan
			cells = append(cells, c)
		}
		if i == 0 {
			ncols = width
			header = allHeads && width > 0
		}
	}
	if ncols == 0 {
		return nil
	}

	var out []ast.Node
	if caption != nil {
		title := gast.NewBlockTitle()
		appendAll(title, p.htmlInlineChildren(caption, false))
		out = append(out, title)
	}

	t := astext.NewTable()
	t.Alignments = make([]astext.Alignment, ncols)
	for i, row := range layout(cells, ncols) {
		r := astext.NewTableRow(t.Alignments)
		for _, c := range row {
			tc := astext.NewTableCell()
			if !c.covered {
				if c.rowspan > 1 || c.colspan > 1 {
					gast.SetCellSpan(tc, c.rowspan, c.colspan)
				}
				appendAll(tc, p.htmlCellContent(c.html))
			}
			r.AppendChild(r, tc)
		}
		if i == 0 && header {
			t.AppendChild(t, astext.NewTableHeader(r))
		} else {
			t.AppendChild(t, r)
		}
	}
	gast.SetTableBorders(t, gast.FrameAll, gast.GridAll)
	return append(out, t)
}

// htmlCellContent returns the inline content of a table cell, its blocks
// one per line.
func (p *parser) htmlCellContent(n *html.Node) []ast.Node {
	if n == nil {
		return nil
	}
	doc := ast.NewDocument()
	p.htmlBlockNodes(doc, htmlChildren(n))
	return p.flatten(doc)
}

// htmlInlineChildren returns the inline nodes of the children of an HTML
// node.
func (p *parser) htmlInlineChildren(n *html.Node, pre bool) []ast.Node {
	children := htmlChildren(n)
	out := make([]ast.Node, 0, len(children))
	for _, c := range children {
		out = append(out, p.htmlInline(c, pre)...)
	}
	return trimSpaces(p, out)
}

// htmlInlineNodes returns the inline nodes of HTML nodes.
func (p *parser) htmlInlineNodes(nodes []*html.Node) []ast.Node {
	out := make([]ast.Node, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, p.htmlInline(n, false)...)
	}
	return out
}

// htmlInline returns the inline nodes of an HTML node. pre keeps the white
// space of preformatted text.
func (p *parser) htmlInline(n *html.Node, pre bool) []ast.Node {
	switch n.Type { //nolint:exhaustive // other nodes hold no text
	case html.TextNode:
		text := n.Data
		if !pre {
			text = collapseSpaces(text)
		}
		if text == "" {
			return nil
		}
		return []ast.Node{p.text(text)}
	case html.ElementNode:
	default:
		return nil
	}
	if skippedElements[n.DataAtom] {
		return nil
	}

	wrap := func(parent ast.Node) []ast.Node {
		appendAll(parent, p.htmlInlineChildren(n, pre))
		if parent.ChildCount() == 0 {
			return nil
		}
		return []ast.Node{parent}
	}
	switch n.DataAtom { //nolint:exhaustive // the other elements render as their content
	case atom.B, atom.Strong:
		return wrap(ast.NewEmphasis(2))
	case atom.I, atom.Em, atom.Cite, atom.Var, atom.Dfn:
		return wrap(ast.NewEmphasis(1))
	case atom.Code, atom.Tt, atom.Samp:
		cs := ast.NewCodeSpan()
		cs.AppendChild(cs, p.text(htmlText(n)))
		return []ast.Node{cs}
	case atom.Kbd:
		return []ast.Node{gast.NewKeyboard(splitKeys(htmlText(n))...)}
	case atom.Mark:
		return wrap(gast.NewHighlight())
	case atom.Sup:
		return wrap(gast.NewSuperscript())
	case atom.Sub:
		return wrap(gast.NewSubscript())
	case atom.S, atom.Del, atom.Strike:
		return wrap(astext.NewStrikethrough())
	case atom.Br:
		return []ast.Node{p.hardBreak()}
	case atom.Q:
		out := []ast.Node{p.text("“")}
		out = append(out, p.htmlInlineChildren(n, pre)...)
		return append(out, p.text("”"))
	case atom.A:
		href := htmlAttr(n, "href")
		children := p.htmlInlineChildren(n, pre)
		if href == "" || strings.HasPrefix(href, "#") {
			return children
		}
		if len(children) == 0 || htmlText(n) == href {
			return []ast.Node{ast.NewAutoLink(ast.AutoLinkURL, p.text(href))}
		}
		l := ast.NewLink()
		l.Destination = []byte(href)
		appendAll(l, children)
		return []ast.Node{l}
	case atom.Img:
		src := htmlAttr(n, "src")
		if src == "" {
			return nil
		}
		attrs := newAttrList()
		attrs.named["alt"] = htmlAttr(n, "alt")
		return []ast.Node{p.image(src, attrs)}
	case atom.Pre:
		cs := ast.NewCodeSpan()
		cs.AppendChild(cs, p.text(htmlText(n)))
		return []ast.Node{cs}
	}
	if blockElements[n.DataAtom] {
		// A block in inline content: its text, on a line of its own.
		out := []ast.Node{p.hardBreak()}
		out = append(out, p.flattenHTML(n)...)
		return append(out, p.hardBreak())
	}
	return p.htmlInlineChildren(n, pre)
}

// flattenHTML returns the inline content of an HTML block element.
func (p *parser) flattenHTML(n *html.Node) []ast.Node {
	doc := ast.NewDocument()
	p.htmlBlock(doc, n)
	return p.flatten(doc)
}

// htmlText returns the text of an HTML node.
func htmlText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.DataAtom == atom.Br {
			b.WriteString("\n")
			continue
		}
		b.WriteString(htmlText(c))
	}
	return b.String()
}

// htmlAttr returns the value of an attribute of an HTML element.
func htmlAttr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// collapseSpaces collapses the runs of white space of text into a space, as
// HTML renders them.
func collapseSpaces(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		if text != "" {
			return " "
		}
		return ""
	}
	s := strings.Join(fields, " ")
	if strings.TrimLeft(text, " \t\r\n\f") != text {
		s = " " + s
	}
	if strings.TrimRight(text, " \t\r\n\f") != text {
		s += " "
	}
	return s
}

// trimSpaces removes the white space at the start and at the end of inline
// nodes, which HTML doesn't render.
func trimSpaces(p *parser, nodes []ast.Node) []ast.Node {
	trim := func(n ast.Node, f func(string) string) (ast.Node, bool) {
		t, ok := n.(*ast.Text)
		if !ok || t.SoftLineBreak() || t.HardLineBreak() {
			return n, true
		}
		s := f(string(t.Segment.Value(p.src)))
		if s == "" {
			return nil, false
		}
		return p.text(s), true
	}
	for len(nodes) > 0 {
		n, keep := trim(nodes[0], func(s string) string { return strings.TrimLeft(s, " ") })
		if keep {
			nodes[0] = n
			break
		}
		nodes = nodes[1:]
	}
	for len(nodes) > 0 {
		last := len(nodes) - 1
		n, keep := trim(nodes[last], func(s string) string { return strings.TrimRight(s, " ") })
		if keep {
			nodes[last] = n
			break
		}
		nodes = nodes[:last]
	}
	return nodes
}
