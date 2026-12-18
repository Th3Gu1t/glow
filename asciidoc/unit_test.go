package asciidoc

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestIsFile(t *testing.T) {
	for name, want := range map[string]bool{
		"README.adoc":     true,
		"guide.asciidoc":  true,
		"UPPER.ADOC":      true,
		"README.md":       false,
		"signature.asc":   false,
		"adoc":            false,
		"dir/x.adoc.html": false,
	} {
		if got := IsFile(name); got != want {
			t.Errorf("IsFile(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestAttributes(t *testing.T) {
	a := newAttributes(map[string]string{"locked": "caller"})
	for _, line := range []string{
		":name: value",
		":ref: {name} and {name}",
		":locked: document",
		":gone: here",
		":gone!:",
		":!name:",
		":leveloffset: 1",
		":leveloffset: +2",
	} {
		if !a.entry(line) {
			t.Fatalf("%q is not an attribute entry", line)
		}
	}
	for name, want := range map[string]string{
		"ref":         "value and value",
		"locked":      "caller",
		"leveloffset": "3",
	} {
		if got, _ := a.get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"name", "gone"} {
		if a.has(name) {
			t.Errorf("%s is still set", name)
		}
	}
	if a.entry("not: an entry") {
		t.Error("a line that is no attribute entry was taken for one")
	}

	for in, want := range map[string]string{
		"{ref}":                    "value and value",
		"{missing}":                "{missing}",
		`\{ref}`:                   "{ref}",
		"{nbsp}{startsb}{endsb}":   "\u00a0[]",
		"{counter:c}{counter:c}":   "12",
		"{counter2:d}{d}":          "1",
		"{counter:l:x}{counter:l}": "xy",
		"{set:s:on}{s}":            "on",
		"{set:s!}{s}":              "{s}",
		"{env}{env-glow}":          "glow",
	} {
		if got := a.substitute(in); got != want {
			t.Errorf("substitute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseAttrList(t *testing.T) {
	l := parseAttrList(`quote#id.role1.role2%opt, "Author, Name", cite, cols="1,2", options="header,footer", role=extra`)
	if l.style() != "quote" || l.id != "id" {
		t.Errorf("style %q, id %q", l.style(), l.id)
	}
	if !reflect.DeepEqual(l.roles, []string{"role1", "role2", "extra"}) {
		t.Errorf("roles %q", l.roles)
	}
	for _, o := range []string{"opt", "header", "footer"} {
		if !l.option(o) {
			t.Errorf("option %s is not set", o)
		}
	}
	if got := l.pos(2, "attribution"); got != "Author, Name" {
		t.Errorf("second positional attribute %q", got)
	}
	if got := l.pos(3, "citetitle"); got != "cite" {
		t.Errorf("third positional attribute %q", got)
	}
	if got := l.named["cols"]; got != "1,2" {
		t.Errorf("cols %q", got)
	}
	if l := parseAttrList(""); len(l.positional) != 0 || l.style() != "" {
		t.Errorf("empty attribute list parsed as %+v", l)
	}
}

func TestIncludesStayInTheDocumentDirectory(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "secret.txt"), "SECRET")
	write(filepath.Join(docs, "sub", "ok.adoc"), "Included.")
	link := filepath.Join(docs, "link.txt")
	if err := os.Symlink(filepath.Join(root, "secret.txt"), link); err != nil {
		t.Skip("symbolic links are not supported:", err)
	}

	src := "include::sub/ok.adoc[]\n\ninclude::../secret.txt[]\n\ninclude::link.txt[]\n\ninclude::" +
		filepath.Join(root, "secret.txt") + "[]\n"
	out := render(t, src, Options{Path: filepath.Join(docs, "doc.adoc")})
	if !strings.Contains(out, "Included.") {
		t.Errorf("the file of a subdirectory was not included:\n%s", out)
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("a file outside the document's directory was included:\n%s", out)
	}
	if n := strings.Count(out, "Unresolved directive"); n != 3 {
		t.Errorf("expected 3 unresolved directives, got %d:\n%s", n, out)
	}

	// Without a path, as for standard input or a URL, nothing is included.
	out = render(t, "include::"+filepath.Join(docs, "sub", "ok.adoc")+"[]\n", Options{})
	if strings.Contains(out, "Included.") {
		t.Errorf("a document without a path included a file:\n%s", out)
	}
}

func TestIncludeDepth(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "self.adoc")
	if err := os.WriteFile(path, []byte("Self.\n\ninclude::self.adoc[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := render(t, "include::self.adoc[]\n", Options{Path: filepath.Join(dir, "doc.adoc")})
	if n := strings.Count(out, "Self."); n != maxIncludeDepth {
		t.Errorf("expected %d inclusions, got %d", maxIncludeDepth, n)
	}
}

func TestSelectLines(t *testing.T) {
	lines := []string{"1", "2", "3", "4", "5"}
	for spec, want := range map[string]string{
		"2":       "2",
		"2..3":    "2 3",
		"1;4..-1": "1 4 5",
		"4..":     "4 5",
		"1,3":     "1 3",
		"9":       "",
	} {
		if got := strings.Join(selectLines(lines, spec), " "); got != want {
			t.Errorf("selectLines(%q) = %q, want %q", spec, got, want)
		}
	}
}

func TestSelectTags(t *testing.T) {
	lines := strings.Split("a\n// tag::x[]\nx\n// tag::y[]\ny\n// end::y[]\n// end::x[]\nb", "\n")
	for spec, want := range map[string]string{
		"x":     "x y",
		"y":     "y",
		"x;!y":  "x",
		"*":     "x y",
		"**":    "a x y b",
		"**;!x": "a b",
	} {
		if got := strings.Join(selectTags(lines, spec), " "); got != want {
			t.Errorf("selectTags(%q) = %q, want %q", spec, got, want)
		}
	}
}

func TestLayout(t *testing.T) {
	cells := []cell{
		{content: "a", colspan: 2, rowspan: 1},
		{content: "b", colspan: 1, rowspan: 2},
		{content: "c", colspan: 1, rowspan: 1},
		{content: "d", colspan: 1, rowspan: 1},
	}
	var got []string
	for _, row := range layout(cells, 3) {
		var r []string
		for _, c := range row {
			if c.covered {
				r = append(r, "-")
			} else {
				r = append(r, c.content)
			}
		}
		got = append(got, strings.Join(r, ""))
	}
	if want := []string{"a-b", "cd-"}; !reflect.DeepEqual(got, want) {
		t.Errorf("layout = %q, want %q", got, want)
	}
}

func TestSplitKeys(t *testing.T) {
	for in, want := range map[string][]string{
		"Ctrl+C":   {"Ctrl", "C"},
		"Ctrl++":   {"Ctrl", "+"},
		"Ctrl,+":   {"Ctrl", "+"},
		"F11":      {"F11"},
		" Alt + X": {"Alt", "X"},
	} {
		if got := splitKeys(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitKeys(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCallouts(t *testing.T) {
	got := callouts([]string{
		"a <1>",
		"b // <2>",
		"c # <3> <4>",
		"d <!--5-->",
		`e \<6>`,
		"f <.>",
		"g <i>",
	})
	want := []string{"a ①", "b // ②", "c # ③ ④", "d ⑤", "e <6>", "f ①", "g <i>"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("callouts = %q, want %q", got, want)
	}
}

func TestGenerateID(t *testing.T) {
	p := &parser{attrs: newAttributes(nil), ids: map[string]int{}}
	for _, tt := range []struct{ title, id string }{
		{"A Section", "_a_section"},
		{"A Section", "_a_section_2"},
		{"Glow & *AsciiDoc*: v1.0", "_glow_asciidoc_v1_0"},
		{"Café-crème", "_café_crème"},
	} {
		if got := p.generateID(tt.title); got != tt.id {
			t.Errorf("generateID(%q) = %q, want %q", tt.title, got, tt.id)
		}
	}
}
