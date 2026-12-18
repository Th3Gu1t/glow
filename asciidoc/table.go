package asciidoc

import (
	"encoding/csv"
	"regexp"
	"strconv"
	"strings"

	gast "charm.land/glamour/v2/ast"
	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
	"golang.org/x/net/html"
)

// Formats of tables with separated values.
const (
	csvFormat = "csv"
	tsvFormat = "tsv"
)

// A column is the specification of a table's column, from its cols
// attribute.
type column struct {
	align astext.Alignment
	style byte
}

// A cell is a cell of a table, as written.
type cell struct {
	content string
	colspan int
	rowspan int
	align   astext.Alignment
	style   byte
	// repeat is the number of times the cell is duplicated.
	repeat int
	// covered reports whether the cell is a slot of another's span.
	covered bool
	// html is the element of a cell of an HTML table.
	html *html.Node
}

var (
	colSpecRx  = regexp.MustCompile(`^(?:(\d+)\*)?([<^>])?(?:\.[<^>])?(?:\d+%?|~)?([aehlmsdv])?$`)
	cellSpecRx = regexp.MustCompile(`(?:^|[ \t\n])(\d+\*)?(?:(\d+)?(?:\.(\d+))?\+)?([<^>])?(\.[<^>])?([aehlmsdv])?$`)
)

// parseCols parses the cols attribute of a table, such as "1,2a,^3" or "3*".
func parseCols(spec string) []column {
	var cols []column
	if n, err := strconv.Atoi(strings.TrimSpace(spec)); err == nil {
		return make([]column, n)
	}
	for _, s := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ';' }) {
		m := colSpecRx.FindStringSubmatch(strings.TrimSpace(s))
		if m == nil {
			cols = append(cols, column{})
			continue
		}
		c := column{align: alignment(m[2])}
		if m[3] != "" {
			c.style = m[3][0]
		}
		repeat := 1
		if m[1] != "" {
			repeat, _ = strconv.Atoi(m[1])
		}
		for range repeat {
			cols = append(cols, c)
		}
	}
	return cols
}

func alignment(s string) astext.Alignment {
	switch s {
	case "<":
		return astext.AlignLeft
	case "^":
		return astext.AlignCenter
	case ">":
		return astext.AlignRight
	}
	return astext.AlignNone
}

// table parses a table: its delimiter, the lines of its content, its
// attributes and its title.
func (p *parser) table(parent ast.Node, open string, lines []string, attrs *attrList, title string) {
	format := map[byte]string{'|': "psv", '!': "psv", ',': csvFormat, ':': "dsv"}[open[0]]
	format = firstNonEmpty(attrs.named["format"], format)
	sep := string(open[0])
	switch format {
	case csvFormat:
		sep = ","
	case tsvFormat:
		sep = "\t"
	}
	sep = firstNonEmpty(attrs.named["separator"], sep)

	cols := parseCols(attrs.named["cols"])
	firstLine := 0
	for firstLine < len(lines) && strings.TrimSpace(lines[firstLine]) == "" {
		firstLine++
	}
	implicitHeader := firstLine+1 < len(lines) && strings.TrimSpace(lines[firstLine+1]) == "" &&
		strings.Contains(lines[firstLine], sep)

	var cells []cell
	switch format {
	case csvFormat, tsvFormat:
		cells, cols = csvCells(lines, sep, cols)
	case "dsv":
		cells, cols = dsvCells(lines, sep, cols)
	default:
		cells, cols = psvCells(lines, sep, cols, firstLine)
	}
	if len(cols) == 0 {
		return
	}
	rows := layout(cells, len(cols))

	header := attrs.option("header") || (implicitHeader && !attrs.option("noheader") && attrs.named["options"] == "")
	if attrs.option("noheader") {
		header = false
	}

	aligns := make([]astext.Alignment, len(cols))
	for i, c := range cols {
		aligns[i] = c.align
	}
	t := astext.NewTable()
	t.Alignments = aligns
	for i, row := range rows {
		r := astext.NewTableRow(aligns)
		for j, c := range row {
			tc := astext.NewTableCell()
			tc.Alignment = aligns[j]
			if !c.covered {
				if c.rowspan > 1 || c.colspan > 1 {
					gast.SetCellSpan(tc, c.rowspan, c.colspan)
				}
				if c.align != astext.AlignNone && c.align != aligns[j] {
					gast.SetCellAlignment(tc, c.align)
				}
				style := c.style
				if style == 0 {
					style = cols[j].style
				}
				head := header && i == 0
				content := p.cellContent(c.content, style, head)
				if attrs.option("footer") && i == len(rows)-1 && i > 0 {
					content = []ast.Node{strong(content...)}
				}
				appendAll(tc, content)
			}
			r.AppendChild(r, tc)
		}
		if header && i == 0 {
			t.AppendChild(t, astext.NewTableHeader(r))
		} else {
			t.AppendChild(t, r)
		}
	}

	gast.SetTableBorders(t, p.frame(attrs), p.grid(attrs))

	if title != "" {
		parent.AppendChild(parent, p.blockTitle(p.caption(tableStyle), title))
	}
	parent.AppendChild(parent, t)
}

// frame returns the border around a table: its frame attribute, or the
// document's table-frame attribute, "all" by default as in Asciidoctor.
func (p *parser) frame(attrs *attrList) gast.Frame {
	switch firstNonEmpty(attrs.named["frame"], p.attrs.getOr("table-frame", "all")) {
	case "ends", "topbot":
		return gast.FrameEnds
	case "sides":
		return gast.FrameSides
	case "none":
		return gast.FrameNone
	}
	return gast.FrameAll
}

// grid returns the border between the cells of a table: its grid
// attribute, or the document's table-grid attribute, "all" by default as in
// Asciidoctor.
func (p *parser) grid(attrs *attrList) gast.Grid {
	switch firstNonEmpty(attrs.named["grid"], p.attrs.getOr("table-grid", "all")) {
	case "rows":
		return gast.GridRows
	case "cols":
		return gast.GridCols
	case "none":
		return gast.GridNone
	}
	return gast.GridAll
}

// psvCells returns the cells of a table whose cells are prefixed by a
// separator, such as "|", and its columns.
func psvCells(lines []string, sep string, cols []column, firstLine int) ([]cell, []column) {
	text := strings.Join(lines, "\n")
	var cells []cell
	var cur *cell
	last := 0
	firstRowCells := 0
	for i := 0; i < len(text); i++ {
		if !strings.HasPrefix(text[i:], sep) {
			continue
		}
		if i > 0 && text[i-1] == '\\' {
			continue
		}
		segment := text[last:i]
		spec, content := splitCellSpec(segment)
		if cur != nil {
			cur.content = content
			cells = append(cells, expand(*cur)...)
		}
		c := newCell(spec)
		cur = &c
		if strings.Count(text[:i], "\n") == firstLine {
			firstRowCells += c.colspan
		}
		last = i + len(sep)
	}
	if cur != nil {
		cur.content = text[last:]
		cells = append(cells, expand(*cur)...)
	}
	for i := range cells {
		cells[i].content = strings.ReplaceAll(cells[i].content, `\`+sep, sep)
	}
	if len(cols) == 0 {
		cols = make([]column, firstRowCells)
	}
	return cells, cols
}

// splitCellSpec splits the text before a cell separator into the content of
// the previous cell and the specification of the next one, such as "2+" or
// ".3+^".
func splitCellSpec(segment string) (spec, content string) {
	loc := cellSpecRx.FindStringIndex(segment)
	if loc == nil {
		return "", segment
	}
	start := loc[0]
	if start < len(segment) && strings.ContainsRune(" \t\n", rune(segment[start])) {
		start++
	}
	return segment[start:], segment[:start]
}

// newCell returns a cell of the given specification.
func newCell(spec string) cell {
	c := cell{colspan: 1, rowspan: 1, repeat: 1, align: astext.AlignNone}
	m := cellSpecRx.FindStringSubmatch(spec)
	if spec == "" || m == nil {
		return c
	}
	if m[1] != "" {
		c.repeat, _ = strconv.Atoi(strings.TrimSuffix(m[1], "*"))
	}
	if m[2] != "" {
		c.colspan, _ = strconv.Atoi(m[2])
	}
	if m[3] != "" {
		c.rowspan, _ = strconv.Atoi(m[3])
	}
	c.align = alignment(m[4])
	if m[6] != "" {
		c.style = m[6][0]
	}
	return c
}

// expand returns the cells a cell stands for: the cell, repeated if it is
// duplicated.
func expand(c cell) []cell {
	c.colspan = max(c.colspan, 1)
	c.rowspan = max(c.rowspan, 1)
	c.content = strings.TrimSpace(c.content)
	out := make([]cell, max(c.repeat, 1))
	for i := range out {
		out[i] = c
	}
	return out
}

func csvCells(lines []string, sep string, cols []column) ([]cell, []column) {
	r := csv.NewReader(strings.NewReader(strings.Join(lines, "\n")))
	r.Comma = []rune(sep)[0]
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	records, _ := r.ReadAll()
	return recordCells(records, cols)
}

func dsvCells(lines []string, sep string, cols []column) ([]cell, []column) {
	var records [][]string
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		l = strings.ReplaceAll(l, `\`+sep, "\x00")
		var rec []string
		for _, f := range strings.Split(l, sep) {
			rec = append(rec, strings.ReplaceAll(f, "\x00", sep))
		}
		records = append(records, rec)
	}
	return recordCells(records, cols)
}

func recordCells(records [][]string, cols []column) ([]cell, []column) {
	var cells []cell
	for i, rec := range records {
		if i == 0 && len(cols) == 0 {
			cols = make([]column, len(rec))
		}
		for _, f := range rec {
			cells = append(cells, cell{content: strings.TrimSpace(f), colspan: 1, rowspan: 1, align: astext.AlignNone})
		}
		// A short record fills the rest of its row with empty cells.
		for j := len(rec); j < len(cols); j++ {
			cells = append(cells, cell{colspan: 1, rowspan: 1, align: astext.AlignNone})
		}
	}
	return cells, cols
}

// layout places cells in rows of n columns. A cell spanning several columns
// or rows takes its first slot, and covers the others.
func layout(cells []cell, n int) [][]cell {
	var rows [][]cell
	// spans are the remaining rows of the cells spanning rows, by column.
	spans := make([]int, n)
	var row []cell
	newRow := func() {
		row = make([]cell, 0, n)
		for len(row) < n && spans[len(row)] > 0 {
			spans[len(row)]--
			row = append(row, cell{covered: true})
		}
	}
	newRow()
	for _, c := range cells {
		if len(row) >= n {
			rows = append(rows, row)
			newRow()
		}
		col := len(row)
		row = append(row, c)
		if c.rowspan > 1 {
			spans[col] = c.rowspan - 1
		}
		for k := 1; k < c.colspan && len(row) < n; k++ {
			if c.rowspan > 1 {
				spans[len(row)] = c.rowspan - 1
			}
			row = append(row, cell{covered: true})
		}
		for len(row) < n && spans[len(row)] > 0 {
			spans[len(row)]--
			row = append(row, cell{covered: true})
		}
	}
	if len(row) > 0 {
		for len(row) < n {
			row = append(row, cell{covered: true})
		}
		rows = append(rows, row)
	}
	return rows
}

// cellContent returns the inline nodes of a cell's content, formatted
// according to its style.
func (p *parser) cellContent(content string, style byte, head bool) []ast.Node {
	var nodes []ast.Node
	switch style {
	case 'a':
		doc := ast.NewDocument()
		p.parseBlocks(p.reader(splitLines(content)), doc, blockCtx{})
		nodes = p.flatten(doc)
	case 'l', 'm':
		for i, l := range strings.Split(content, "\n") {
			if i > 0 {
				nodes = append(nodes, p.hardBreak())
			}
			if style == 'm' {
				cs := ast.NewCodeSpan()
				cs.AppendChild(cs, p.text(l))
				nodes = append(nodes, cs)
			} else {
				nodes = append(nodes, p.text(l))
			}
		}
	default:
		for i, para := range strings.Split(content, "\n\n") {
			if i > 0 {
				nodes = append(nodes, p.hardBreak(), p.hardBreak())
			}
			if style == 'v' {
				nodes = append(nodes, p.inlines(strings.TrimSpace(para), true)...)
			} else {
				nodes = append(nodes, p.flowInlines(strings.TrimSpace(para))...)
			}
		}
	}

	switch {
	case style == 'e':
		e := ast.NewEmphasis(1)
		appendAll(e, nodes)
		nodes = []ast.Node{e}
	case style == 's' || (style == 'h' && !head):
		nodes = []ast.Node{strong(nodes...)}
	}
	return nodes
}

func (p *parser) hardBreak() ast.Node {
	br := p.text("")
	br.SetHardLineBreak(true)
	return br
}

// flatten returns the inline content of the blocks of node, a line or more
// for each block: table cells only hold inline content.
func (p *parser) flatten(node ast.Node) []ast.Node {
	var out []ast.Node
	addBreak := func() {
		if len(out) > 0 {
			out = append(out, p.hardBreak())
		}
	}
	for c := node.FirstChild(); c != nil; {
		next := c.NextSibling()
		switch c.Kind() {
		case ast.KindParagraph, ast.KindTextBlock:
			addBreak()
			out = append(out, children(c)...)
		case ast.KindHeading:
			addBreak()
			out = append(out, strong(children(c)...))
		case ast.KindList:
			list := c.(*ast.List)
			n := list.Start
			for item := c.FirstChild(); item != nil; item = item.NextSibling() {
				addBreak()
				if list.IsOrdered() {
					out = append(out, p.text(strconv.Itoa(n)+". "))
					n++
				} else {
					out = append(out, p.text("• "))
				}
				out = append(out, p.flatten(item)...)
			}
		case ast.KindCodeBlock, ast.KindFencedCodeBlock:
			lines := c.Lines()
			for i := 0; i < lines.Len(); i++ {
				addBreak()
				seg := lines.At(i)
				cs := ast.NewCodeSpan()
				cs.AppendChild(cs, p.text(strings.TrimRight(string(seg.Value(p.src)), "\n")))
				out = append(out, cs)
			}
		case astext.KindDefinitionTerm:
			addBreak()
			out = append(out, strong(children(c)...))
		case astext.KindTaskCheckBox:
			mark := "[ ] "
			if c.(*astext.TaskCheckBox).IsChecked {
				mark = "[x] "
			}
			out = append(out, p.text(mark))
		default:
			if c.Type() == ast.TypeInline {
				out = append(out, c)
			} else {
				addBreak()
				out = append(out, p.flatten(c)...)
			}
		}
		c = next
	}
	return out
}

// children returns the children of node.
func children(node ast.Node) []ast.Node {
	var out []ast.Node
	for c := node.FirstChild(); c != nil; c = c.NextSibling() {
		out = append(out, c)
	}
	return out
}
