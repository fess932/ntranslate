package glossary

import (
	"os"
	"strings"
	"testing"
)

func TestCandidatesFromAChapter(t *testing.T) {
	raw, err := os.ReadFile("../out/florida/00001.en.txt")
	if err != nil {
		t.Skip("no sample chapter")
	}
	paragraphs := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n\n")[1:]
	g := &Glossary{Entries: []Entry{{Source: "Felix", Target: "Феликс"}}}
	got := map[string]bool{}
	for _, c := range g.Candidates(paragraphs, 60) {
		got[c.Text] = true
		t.Logf("%s | %s", c.Text, c.Example)
	}
	for _, want := range []string{"Felix Ariel", "Jessica", "Blenderaria Star System", "Mixa 7", "Heavenly Fate Crystal", "Leo"} {
		if !got[want] {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{"Felix", "Everything", "Unfortunately", "When Felix", "The"} {
		if got[not] {
			t.Errorf("%q is not a candidate", not)
		}
	}
}

func TestCandidatesSkipSentenceStarts(t *testing.T) {
	g := &Glossary{}
	got := g.Candidates([]string{"Suddenly the sky fell. Felix ran to Ashford with Mr. Ariel."}, 0)
	var names []string
	for _, c := range got {
		names = append(names, c.Text)
	}
	if strings.Join(names, ",") != "Ashford,Mr. Ariel" {
		t.Fatalf("got %v", names)
	}
}
