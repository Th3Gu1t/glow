package asciidoc

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// maxIncludeDepth is the maximum nesting of includes, as in Asciidoctor.
const maxIncludeDepth = 64

// splitLines splits a document into lines, without their trailing
// whitespace.
func splitLines(src string) []string {
	src = strings.TrimPrefix(src, "\uFEFF")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.TrimSuffix(src, "\n")
	if src == "" {
		return nil
	}
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	return lines
}

// A preprocessor runs the preprocessor directives of a document: includes and
// conditionals. Like Asciidoctor's, it works on lines, before blocks are
// parsed, and runs the directives of delimited blocks as well.
type preprocessor struct {
	attrs *attributes
	// root is the directory files can be included from, with its
	// subdirectories. Empty, files can't be included.
	root string
}

type conditional struct {
	name string
	// skip reports whether the lines up to the conditional's end are
	// skipped.
	skip bool
}

var (
	includeRx     = regexp.MustCompile(`^(\\)?include::([^\[\s][^\[]*)\[(.*)\]$`)
	conditionalRx = regexp.MustCompile(`^(\\)?(ifn?def|ifeval|endif)::([^\[\s]*)\[(.*)\]$`)
	evalRx        = regexp.MustCompile(`^(.+?)[ \t]*(==|!=|<=|>=|<|>)[ \t]*(.+)$`)
	tagDirRx      = regexp.MustCompile(`\b(tag|end)::(\S+?)\[\](?:$|[ \r])`)
)

// process runs the directives of the lines of file, included depth times.
func (pp *preprocessor) process(lines []string, file string, depth int) []string {
	var out []string
	var stack []conditional
	skipping := func() bool { return len(stack) > 0 && stack[len(stack)-1].skip }

	for _, line := range lines {
		if m := conditionalRx.FindStringSubmatch(line); m != nil {
			var emitted []string
			stack, emitted = pp.conditional(stack, line, m)
			out = append(out, emitted...)
			continue
		}
		if skipping() {
			continue
		}

		if m := includeRx.FindStringSubmatch(line); m != nil {
			if m[1] != "" {
				out = append(out, line[1:])
				continue
			}
			out = append(out, pp.include(file, m[2], m[3], depth)...)
			continue
		}

		pp.attrs.entry(line)
		out = append(out, line)
	}
	return out
}

// conditional runs the conditional directive of line, whose match is m, and
// returns the conditionals stack and the lines it adds to the document.
func (pp *preprocessor) conditional(stack []conditional, line string, m []string) ([]conditional, []string) {
	skipping := len(stack) > 0 && stack[len(stack)-1].skip
	escaped, kind, target, content := m[1] != "", m[2], m[3], m[4]
	switch {
	case escaped && skipping:
		return stack, nil
	case escaped:
		return stack, []string{line[1:]}
	case kind == "endif":
		if len(stack) > 0 {
			stack = stack[:len(stack)-1]
		}
		return stack, nil
	case skipping:
		// Only to match its endif.
		return append(stack, conditional{name: target, skip: true}), nil
	case kind == "ifeval" && target != "":
		// Not a valid directive.
		return stack, []string{line}
	}

	var ok bool
	switch kind {
	case "ifdef":
		ok = pp.defined(target)
	case "ifndef":
		ok = !pp.defined(target)
	default:
		ok = pp.eval(content)
	}
	if kind != "ifeval" && content != "" {
		// A single line conditional.
		if ok {
			return stack, []string{content}
		}
		return stack, nil
	}
	return append(stack, conditional{name: target, skip: !ok}), nil
}

// defined evaluates the target of ifdef: attributes separated by commas, any
// of which must be set, or by plus signs, all of which must be.
func (pp *preprocessor) defined(target string) bool {
	if strings.Contains(target, ",") {
		for _, name := range strings.Split(target, ",") {
			if pp.attrs.has(name) {
				return true
			}
		}
		return false
	}
	for _, name := range strings.Split(target, "+") {
		if !pp.attrs.has(name) {
			return false
		}
	}
	return true
}

// eval evaluates the expression of ifeval, such as "{level} > 1" or
// "\"{backend}\" == \"html5\"".
func (pp *preprocessor) eval(expr string) bool {
	m := evalRx.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return false
	}
	value := func(s string) string {
		return unquote(strings.TrimSpace(pp.attrs.substitute(strings.TrimSpace(s))))
	}
	lhs, op, rhs := value(m[1]), m[2], value(m[3])

	var cmp int
	l, errl := strconv.ParseFloat(lhs, 64)
	r, errr := strconv.ParseFloat(rhs, 64)
	switch {
	case errl == nil && errr == nil:
		switch {
		case l < r:
			cmp = -1
		case l > r:
			cmp = 1
		}
	default:
		cmp = strings.Compare(lhs, rhs)
	}
	switch op {
	case "==":
		return cmp == 0
	case "!=":
		return cmp != 0
	case "<":
		return cmp < 0
	case "<=":
		return cmp <= 0
	case ">":
		return cmp > 0
	default:
		return cmp >= 0
	}
}

// include returns the lines of the file target, included from file.
func (pp *preprocessor) include(file, target, attrlist string, depth int) []string {
	target = pp.attrs.substitute(target)
	attrs := parseAttrList(attrlist)
	unresolved := []string{fmt.Sprintf("Unresolved directive in %s - include::%s[%s]",
		filepath.Base(file), target, attrlist)}

	if pp.root == "" || depth >= maxIncludeDepth || strings.Contains(target, "://") {
		return unresolved
	}
	path := target
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(file), path)
	}
	if !pp.inRoot(path) {
		return unresolved
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if attrs.option("optional") {
			return nil
		}
		return unresolved
	}

	lines := splitLines(string(b))
	if v := attrs.named["lines"]; v != "" {
		lines = selectLines(lines, v)
	} else if v := firstNonEmpty(attrs.named["tags"], attrs.named["tag"]); v != "" {
		lines = selectTags(lines, v)
	}
	if v, ok := attrs.named["indent"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			lines = reindent(lines, n)
		}
	}

	offset, hasOffset := attrs.named["leveloffset"]
	var restore string
	if hasOffset {
		old, wasSet := pp.attrs.get("leveloffset")
		restore = directivePrefix + ":leveloffset!:"
		if wasSet {
			restore = directivePrefix + ":leveloffset: " + old
		}
		pp.attrs.entry(":leveloffset: " + offset)
		offset, _ = pp.attrs.get("leveloffset")
	}

	out := pp.process(lines, path, depth+1)
	if hasOffset {
		pp.attrs.entry(strings.TrimPrefix(restore, directivePrefix))
		out = append([]string{directivePrefix + ":leveloffset: " + offset}, out...)
		out = append(out, restore)
	}
	return out
}

// inRoot reports whether path is in the directory files can be included
// from, links resolved.
func (pp *preprocessor) inRoot(path string) bool {
	root, err := filepath.EvalSymlinks(pp.root)
	if err != nil {
		return false
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		// Missing: reported as unresolved, or skipped if optional.
		return true
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// selectLines returns the lines of the ranges of spec, such as "1..5;10",
// from 1, -1 standing for the last line.
func selectLines(lines []string, spec string) []string {
	var out []string
	for _, r := range strings.FieldsFunc(spec, func(r rune) bool { return r == ';' || r == ',' }) {
		r = strings.TrimSpace(r)
		from, to, isRange := strings.Cut(r, "..")
		start, err := strconv.Atoi(from)
		if err != nil {
			continue
		}
		end := start
		if isRange {
			end, err = strconv.Atoi(to)
			if err != nil || to == "" || end == -1 {
				end = len(lines)
			}
		}
		for i := max(start, 1); i <= end && i <= len(lines); i++ {
			out = append(out, lines[i-1])
		}
	}
	return out
}

// selectTags returns the lines of the tagged regions of spec, such as "a;b",
// without the tag directives. "**" selects all lines, "*" the lines of all
// the regions, and "!a" excludes the region a.
func selectTags(lines []string, spec string) []string {
	include := map[string]bool{}
	exclude := map[string]bool{}
	all, anyTag := false, false
	for _, t := range strings.FieldsFunc(spec, func(r rune) bool { return r == ';' || r == ',' }) {
		t = strings.TrimSpace(t)
		switch {
		case t == "**":
			all = true
		case t == "*":
			anyTag = true
		case strings.HasPrefix(t, "!"):
			exclude[t[1:]] = true
		case t != "":
			include[t] = true
		}
	}

	var out []string
	var open []string
	for _, line := range lines {
		if m := tagDirRx.FindStringSubmatch(line); m != nil {
			if m[1] == "tag" {
				open = append(open, m[2])
			} else if n := len(open); n > 0 {
				open = open[:n-1]
			}
			continue
		}
		selected := all
		for _, t := range open {
			switch {
			case exclude[t]:
				selected = false
			case include[t] || anyTag:
				selected = true
			}
		}
		if selected {
			out = append(out, line)
		}
	}
	return out
}

// reindent removes the common indentation of lines and indents them by n
// spaces.
func reindent(lines []string, n int) []string {
	lines = dedent(lines)
	pad := strings.Repeat(" ", n)
	out := make([]string, len(lines))
	for i, l := range lines {
		if l != "" {
			l = pad + l
		}
		out[i] = l
	}
	return out
}

// dedent removes the indentation lines share.
func dedent(lines []string) []string {
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " \t"))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	if indent <= 0 {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) >= indent {
			out[i] = l[indent:]
		} else {
			out[i] = strings.TrimLeft(l, " \t")
		}
	}
	return out
}
