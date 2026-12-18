package asciidoc

import (
	"regexp"
	"strconv"
	"strings"
)

// backend is the name of the converter Glow stands for, for the env and
// backend attributes documents test, as in ifdef::env-glow[].
const backend = "glow"

// defaultAttributes are the attributes Asciidoctor defines for every
// document, among those that change how a document is rendered here.
var defaultAttributes = map[string]string{
	"appendix-caption":  "Appendix",
	"caution-caption":   "Caution",
	"example-caption":   "Example",
	"figure-caption":    "Figure",
	"important-caption": "Important",
	"note-caption":      "Note",
	"table-caption":     "Table",
	"tip-caption":       "Tip",
	"toc-title":         "Table of Contents",
	"untitled-label":    "Untitled",
	"version-label":     "Version",
	"warning-caption":   "Warning",
	"idprefix":          "_",
	"idseparator":       "_",
	"sectids":           "",
	"toclevels":         "2",
	"sectnumlevels":     "3",
	"attribute-missing": "skip",
	"env":               backend,
	"env-glow":          "",
	"backend":           backend,
	"basebackend":       backend,
	"doctype":           "article",
	"doctype-article":   "",
}

// characterAttributes are Asciidoctor's built-in attributes that stand for a
// character. They can't be redefined.
var characterAttributes = map[string]string{
	"amp":            "&",
	"apos":           "'",
	"asterisk":       "*",
	"backslash":      `\`,
	"backtick":       "`",
	"blank":          "",
	"brvbar":         "¦",
	"caret":          "^",
	"cpp":            "C++",
	"deg":            "°",
	"empty":          "",
	"endsb":          "]",
	"gt":             ">",
	"ldquo":          "“",
	"lsquo":          "‘",
	"lt":             "<",
	"nbsp":           " ",
	"plus":           "+",
	"pp":             "++",
	"quot":           `"`,
	"rdquo":          "”",
	"rsquo":          "’",
	"sp":             " ",
	"startsb":        "[",
	"tilde":          "~",
	"two-colons":     "::",
	"two-semicolons": ";;",
	"vbar":           "|",
	"wj":             "\u2060",
	"zwsp":           "\u200b",
}

// attributes holds the document attributes defined so far.
type attributes struct {
	values   map[string]string
	counters map[string]string
	// locked are the attributes the document can't change, those given by
	// the caller.
	locked map[string]bool
}

func newAttributes(given map[string]string) *attributes {
	a := &attributes{
		values:   map[string]string{},
		counters: map[string]string{},
		locked:   map[string]bool{},
	}
	for k, v := range defaultAttributes {
		a.values[k] = v
	}
	for k, v := range given {
		k = strings.ToLower(k)
		a.values[k] = v
		a.locked[k] = true
	}
	return a
}

// clone returns a copy of a, to evaluate a document a second time.
func (a *attributes) clone() *attributes {
	c := &attributes{
		values:   make(map[string]string, len(a.values)),
		counters: map[string]string{},
		locked:   a.locked,
	}
	for k, v := range a.values {
		c.values[k] = v
	}
	return c
}

func (a *attributes) get(name string) (string, bool) {
	name = strings.ToLower(name)
	if v, ok := characterAttributes[name]; ok {
		return v, true
	}
	v, ok := a.values[name]
	return v, ok
}

func (a *attributes) has(name string) bool {
	_, ok := a.get(name)
	return ok
}

// getOr returns the value of an attribute, or def if it is not set.
func (a *attributes) getOr(name, def string) string {
	if v, ok := a.get(name); ok {
		return v
	}
	return def
}

func (a *attributes) set(name, value string) {
	name = strings.ToLower(name)
	if a.locked[name] {
		return
	}
	a.values[name] = value
}

func (a *attributes) unset(name string) {
	name = strings.ToLower(name)
	if a.locked[name] {
		return
	}
	delete(a.values, name)
}

// attributeEntryRx matches an attribute entry, such as ":name: value",
// ":name!:" or ":!name:".
var attributeEntryRx = regexp.MustCompile(`^:(!?)(\w[\w-]*)(!?):(?:[ \t]+(.*))?$`)

// entry applies an attribute entry. It reports whether line is one.
func (a *attributes) entry(line string) bool {
	m := attributeEntryRx.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	name := m[2]
	if m[1] != "" || m[3] != "" {
		a.unset(name)
		return true
	}
	value := a.substitute(m[4])
	if strings.EqualFold(name, "leveloffset") && (strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-")) {
		// A relative offset.
		cur, _ := strconv.Atoi(a.getOr("leveloffset", "0"))
		if n, err := strconv.Atoi(value); err == nil {
			value = strconv.Itoa(cur + n)
		}
	}
	a.set(name, value)
	return true
}

// attributeRefRx matches an attribute reference, such as "{name}",
// "{counter:name}" or "{set:name:value}", escaped or not.
var attributeRefRx = regexp.MustCompile(`\\?\{(?:(counter2?|set):)?(\w[\w-]*!?)(?::([^}]*))?\}`)

// substitute replaces the attribute references of s by their values.
// References to missing attributes are left as they are.
func (a *attributes) substitute(s string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	return attributeRefRx.ReplaceAllStringFunc(s, func(ref string) string {
		if ref[0] == '\\' {
			return ref[1:]
		}
		m := attributeRefRx.FindStringSubmatch(ref)
		directive, name, arg := m[1], m[2], m[3]
		switch directive {
		case "counter", "counter2":
			v := a.counter(name, arg)
			if directive == "counter2" {
				return ""
			}
			return v
		case "set":
			if strings.HasSuffix(name, "!") {
				a.unset(strings.TrimSuffix(name, "!"))
			} else {
				a.set(name, arg)
			}
			return ""
		}
		if m[3] != "" {
			// Not a reference this syntax allows.
			return ref
		}
		if v, ok := a.get(name); ok {
			return v
		}
		switch a.getOr("attribute-missing", "skip") {
		case "drop", "drop-line":
			return ""
		}
		return ref
	})
}

// counter increments the counter name and returns its new value. A counter
// starts at 1, or at start, which can be a number or a letter.
func (a *attributes) counter(name, start string) string {
	v, ok := a.counters[name]
	switch {
	case !ok && start == "":
		v = "1"
	case !ok:
		v = start
	default:
		if n, err := strconv.Atoi(v); err == nil {
			v = strconv.Itoa(n + 1)
		} else if r := []rune(v); len(r) == 1 {
			v = string(r[0] + 1)
		}
	}
	a.counters[name] = v
	a.values[name] = v
	return v
}

// attrList is a parsed attribute list, such as the "[source,go]" line above a
// block.
type attrList struct {
	positional []string
	named      map[string]string
	id         string
	roles      []string
	options    map[string]bool
}

func newAttrList() *attrList {
	return &attrList{named: map[string]string{}, options: map[string]bool{}}
}

// style returns the block style, the first positional attribute.
func (l *attrList) style() string {
	if l == nil {
		return ""
	}
	if s, ok := l.named["style"]; ok {
		return s
	}
	if len(l.positional) > 0 {
		return l.positional[0]
	}
	return ""
}

// pos returns the positional attribute at index i (from 1), or the named
// attribute name if it is set.
func (l *attrList) pos(i int, name string) string {
	if l == nil {
		return ""
	}
	if v, ok := l.named[name]; ok {
		return v
	}
	if i-1 < len(l.positional) {
		return l.positional[i-1]
	}
	return ""
}

func (l *attrList) option(name string) bool {
	return l != nil && l.options[name]
}

func (l *attrList) hasRole(name string) bool {
	if l == nil {
		return false
	}
	for _, r := range l.roles {
		if r == name {
			return true
		}
	}
	return false
}

// merge adds the attributes of o to l, o's winning.
func (l *attrList) merge(o *attrList) {
	if len(o.positional) > 0 {
		l.positional = o.positional
	}
	for k, v := range o.named {
		l.named[k] = v
	}
	if o.id != "" {
		l.id = o.id
	}
	l.roles = append(l.roles, o.roles...)
	for k := range o.options {
		l.options[k] = true
	}
}

// parseAttrList parses the content of an attribute list, without its
// brackets.
func parseAttrList(s string) *attrList {
	l := newAttrList()
	for i, f := range splitAttrs(s) {
		name, value, isNamed := cutNamed(f)
		if isNamed {
			value = unquote(value)
			switch name {
			case "id":
				l.id = value
			case "role", "roles":
				l.roles = append(l.roles, strings.Fields(value)...)
			case "opts", "options":
				for _, o := range strings.Split(value, ",") {
					if o = strings.TrimSpace(o); o != "" {
						l.options[o] = true
					}
				}
			default:
				l.named[name] = value
			}
			continue
		}
		f = unquote(f)
		if i == 0 && f != "" && strings.ContainsAny(f, "#.%") && !strings.ContainsAny(f, " ") {
			f = l.shorthand(f)
		}
		l.positional = append(l.positional, f)
	}
	return l
}

// shorthand applies the shorthand syntax of the first positional attribute,
// "style#id.role%option", and returns the style.
func (l *attrList) shorthand(s string) string {
	end := strings.IndexAny(s, "#.%")
	style := s[:end]
	s = s[end:]
	for s != "" {
		mark := s[0]
		s = s[1:]
		end := strings.IndexAny(s, "#.%")
		if end < 0 {
			end = len(s)
		}
		v := s[:end]
		s = s[end:]
		switch mark {
		case '#':
			l.id = v
		case '.':
			l.roles = append(l.roles, v)
		case '%':
			l.options[v] = true
		}
	}
	return style
}

// splitAttrs splits an attribute list at its commas, outside quotes.
func splitAttrs(s string) []string {
	var fields []string
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote && s[i-1] != '\\' {
				quote = 0
			}
		case c == '"' || c == '\'':
			if strings.TrimSpace(s[start:i]) == "" || strings.HasSuffix(strings.TrimSpace(s[start:i]), "=") {
				quote = c
			}
		case c == ',':
			fields = append(fields, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if last := strings.TrimSpace(s[start:]); last != "" || len(fields) > 0 {
		fields = append(fields, last)
	}
	return fields
}

var namedAttrRx = regexp.MustCompile(`^(\w[\w-]*)[ \t]*=[ \t]*(.*)$`)

func cutNamed(f string) (string, string, bool) {
	if f == "" || f[0] == '"' || f[0] == '\'' {
		return "", "", false
	}
	m := namedAttrRx.FindStringSubmatch(f)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		q := string(s[0])
		return strings.ReplaceAll(s[1:len(s)-1], `\`+q, q)
	}
	return s
}
