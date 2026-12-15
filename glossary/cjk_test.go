package glossary

import "testing"

func TestChineseNamesAreFoundWithoutSpaces(t *testing.T) {
	g := &Glossary{Entries: []Entry{
		{Source: "林动", Target: "Линь Дун"},
		{Source: "林动哥", Target: "брат Линь Дун"},
		{Source: "青阳镇", Target: "посёлок Цинъян"},
		{Source: "Felix", Target: "Феликс"},
	}}
	got := g.Find("林动走出了青阳镇，林动哥笑道：“Felixx来了。”")
	var names []string
	for _, e := range got {
		names = append(names, e.Source)
	}
	if len(names) != 3 || names[0] != "林动" || names[1] != "林动哥" || names[2] != "青阳镇" {
		t.Fatalf("found %v", names)
	}
	if !(Entry{Source: "Lin"}).Occurs("见到Lin了") || (Entry{Source: "Lin"}).Occurs("Linda") {
		t.Fatal("a Latin name beside Chinese characters is at a word edge, inside a Latin word it is not")
	}
}

func TestChinese(t *testing.T) {
	for text, want := range map[string]bool{
		"林动走出了青阳镇。":       true,
		"“Level 3！”林动喊道。": true,
		"Felix stood up.": false,
		"Level 3 林":       false,
		"……":              false,
	} {
		if Chinese(text) != want {
			t.Errorf("Chinese(%q) = %v", text, !want)
		}
	}
}

func TestChineseNamesSharingACharacterAreTwoPeople(t *testing.T) {
	g := &Glossary{Entries: []Entry{
		{Source: "林动", Target: "Линь Дун"},
		{Source: "凌动", Target: "Линь Дун"},
		{Source: "林动哥", Target: "Линь Дун"},
	}}
	if c := g.Collisions(); len(c) != 1 || len(c[0]) != 3 {
		t.Fatalf("collisions %v", c)
	}
}

func TestExampleEndsAtAChineseFullStop(t *testing.T) {
	ps := []string{"天色已晚。林动走出了青阳镇。他回头看了一眼！"}
	if got := Example(ps, "林动"); got != "林动走出了青阳镇。" {
		t.Fatalf("example %q", got)
	}
}
