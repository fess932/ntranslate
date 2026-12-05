package glossary

import (
	"reflect"
	"testing"
)

func sources(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Source)
	}
	return out
}

func TestFindWholeWordsLongestFirst(t *testing.T) {
	g := &Glossary{Entries: []Entry{
		{Source: "Felix", Target: "Феликс"},
		{Source: "Felix Ariel", Target: "Феликс Ариэль"},
		{Source: "Ari", Target: "Ари"},
		{Source: "isekai", Target: "исекай"},
	}}
	got := sources(g.Find("Felix Ariel woke up. He wanted to be isekai'd."))
	want := []string{"Felix Ariel", "isekai"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	got = sources(g.Find("felix laughed, and Felix Ariel frowned"))
	want = []string{"Felix", "Felix Ariel"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestStemsMatchEveryCase(t *testing.T) {
	cases := map[string][]string{
		"Феликс Ариэль": {"феликс", "ариэл"},
		"Серафина":      {"серафин"},
		"исекай":        {"исек"},
		"Ли":            {"ли"},
	}
	for target, want := range cases {
		if got := (Entry{Target: target}).StemsOf(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", target, got, want)
		}
	}
}
