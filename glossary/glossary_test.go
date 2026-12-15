package glossary

import (
	"path/filepath"
	"reflect"
	"strings"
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

func TestCollisionsFindTwoThingsWithOneTranslation(t *testing.T) {
	g := &Glossary{Entries: []Entry{
		{Source: "Liberty", Target: "Свобода"},
		{Source: "Freedom", Target: "Свобода"},
		{Source: "freedom", Target: "свобода"},
		{Source: "Felix", Target: "Феликс", Group: "felix"},
		{Source: "Mr. Felix", Target: "Феликс", Group: "felix"},
		{Source: "Freedom System", Target: "Система Свободы"},
		{Source: "Basilisk", Target: "Василиск"},
		{Source: "Basilisks", Target: "Василиск"},
		{Source: "Chernobyl", Target: "Чернобыль"},
		{Source: "Chornobyl", Target: "Чернобыль"},
		{Source: "Fire Breath", Target: "Огненное Дыхание"},
		{Source: "Flame Breath", Target: "Огненное Дыхание"},
		{Source: "Jox", Target: "Джокс"},
		{Source: "Joxonu", Target: "Джоксону"},
	}}
	got := g.Collisions()
	if len(got) != 1 || len(got[0]) != 3 || got[0][0].Source != "Liberty" {
		t.Fatalf("collisions %+v, want Liberty and Freedom only", got)
	}
}

func TestACapitalisedWordMatchesOnlyWhereItIsCapitalised(t *testing.T) {
	g := &Glossary{Entries: []Entry{{Source: "King", Target: "Король", Kind: "title"}, {Source: "Fine", Target: "Изящный", Kind: "other"}, {Source: "Felix", Target: "Феликс", Kind: "person"}}}
	if got := g.Find("He slept on a king-size bed. \"Meh, fine.\" felix said."); len(got) != 1 || got[0].Source != "Felix" {
		t.Errorf("found %v, want only Felix", got)
	}
	if got := g.Find("The King spoke."); len(got) != 1 || got[0].Source != "King" {
		t.Errorf("found %v, want King", got)
	}
	if (Entry{Source: "King", Kind: "title"}).Occurs("a king-size bed") || !(Entry{Source: "King", Kind: "title"}).Occurs("Long live the King!") {
		t.Error("Occurs disagrees with Find")
	}
}

func TestABooksOwnSenseWinsAndSharedEntriesStayOutOfItsFile(t *testing.T) {
	own := &Glossary{Entries: []Entry{{Source: "Level", Target: "Ступень", Kind: "system"}}}
	shared := &Glossary{Entries: []Entry{{Source: "Level", Target: "Уровень", Kind: "system"}, {Source: "Quest", Target: "Квест", Kind: "system"}}}
	g := own.With(shared)
	if len(g.Entries) != 2 || g.Entries[0].Target != "Ступень" || !g.Entries[1].Shared {
		t.Fatalf("merged %+v", g.Entries)
	}
	path := filepath.Join(t.TempDir(), "glossary.json")
	if err := g.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Entries) != 1 || back.Entries[0].Source != "Level" {
		t.Errorf("saved %+v, want only the book's own Level", back.Entries)
	}
}

func TestAFleetingVowelStillMatches(t *testing.T) {
	for _, form := range []string{"уровень", "уровня", "уровнем", "уровне"} {
		if st := stem("уровень"); !strings.Contains(form, st) {
			t.Errorf("stem %q is not in %q", st, form)
		}
	}
	if st := stem("феликс"); st != "феликс" {
		t.Errorf("stem of a name changed: %q", st)
	}
}

func TestMismatchesFindANameSpelledTwoWays(t *testing.T) {
	g := &Glossary{Entries: []Entry{
		{Source: "Joxonu", Target: "Джоксону", Kind: "person"},
		{Source: "Joxonu's Research", Target: "Исследования Джохону"},
		{Source: "Jox", Target: "Джокс", Kind: "person"},
		{Source: "Taylor Jox", Target: "Тейлор Джокс", Kind: "person"},
		{Source: "Freedom", Target: "Свобода"},
		{Source: "Freedom System", Target: "Система Свободы"},
		{Source: "Magic", Target: "Магия"},
		{Source: "Magic Research Book", Target: "Магическая книга исследований"},
		{Source: "Earth", Target: "Земля", Kind: "place"},
		{Source: "Earth Fate", Target: "Земная Судьба"},
	}}
	got := g.Mismatches()
	if len(got) != 1 || got[0][0].Source != "Joxonu" || got[0][1].Source != "Joxonu's Research" {
		t.Fatalf("mismatches %+v", got)
	}
}
