package asciidoc

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
)

var update = flag.Bool("update", false, "update the golden files")

// render renders an AsciiDoc document as Glow does, in the plain notty style.
func render(t *testing.T, src string, opts Options) string {
	t.Helper()
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(styles.NoTTYStyle),
		glamour.WithWordWrap(80),
	)
	if err != nil {
		t.Fatal(err)
	}
	doc, source := Parse([]byte(src), opts)
	out, err := r.RenderNode(doc, source)
	if err != nil {
		t.Fatal(err)
	}
	// Trailing spaces pad lines to the wrap width: they don't matter.
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// TestDocuments renders the documents of testdata and compares them to their
// golden files. Run the tests with -update to update the golden files.
func TestDocuments(t *testing.T) {
	files, err := filepath.Glob("testdata/*.adoc")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".adoc")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			path, err := filepath.Abs(f)
			if err != nil {
				t.Fatal(err)
			}
			got := render(t, string(src), Options{Path: path})

			golden := filepath.Join("testdata", name+".golden")
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("rendered document differs from %s:\n%s", golden, got)
			}
		})
	}
}
