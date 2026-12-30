package game

import (
	"os"
	"testing"
)

// TestListText prints what is found in a game: NTRANSLATE_LIST=<path to it>.
func TestListText(t *testing.T) {
	path := os.Getenv("NTRANSLATE_LIST")
	if path == "" {
		t.Skip("NTRANSLATE_LIST is not set")
	}
	e, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range g.Files {
		for _, it := range f.Items {
			for _, l := range it.Lines {
				n++
				t.Logf("L %s:%d (%s) %q", f.Name, it.Num, l.Who, *l.What)
			}
		}
	}
	for _, s := range g.Strings {
		t.Logf("U %s %q", s.File, s.Text)
	}
	t.Logf("%s: %d lines, %d labels, %d known", g.Title, n, len(g.Strings), len(g.Known))
}
