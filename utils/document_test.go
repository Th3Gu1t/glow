package utils

import (
	"strings"
	"testing"

	"charm.land/glamour/v2"
)

func TestIsDocumentFile(t *testing.T) {
	for name, want := range map[string]bool{
		"README.md":      true,
		"README":         true,
		"README.adoc":    true,
		"guide.asciidoc": true,
		"main.go":        false,
		"key.asc":        false,
	} {
		if got := IsDocumentFile(name); got != want {
			t.Errorf("IsDocumentFile(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestRenderDocument(t *testing.T) {
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle("notty"))
	if err != nil {
		t.Fatal(err)
	}
	const src = "NOTE: Rendered as *AsciiDoc*."

	out, err := RenderDocument(r, "doc.adoc", "", src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Note") || strings.Contains(out, "NOTE:") {
		t.Errorf("an AsciiDoc document was not rendered as AsciiDoc:\n%s", out)
	}

	out, err = RenderDocument(r, "doc.md", "", src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "NOTE:") {
		t.Errorf("a Markdown document was not rendered as Markdown:\n%s", out)
	}
}
