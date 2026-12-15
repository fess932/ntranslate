package translate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

type withSystem struct {
	scripted
	systems []string
}

func (s *withSystem) JSON(ctx context.Context, system, user string, schema map[string]any, out any) (llm.Usage, error) {
	s.systems = append(s.systems, system)
	return s.scripted.JSON(ctx, system, user, schema, out)
}

func TestAChineseChapterGetsTheChinesePrompts(t *testing.T) {
	m := &withSystem{scripted: scripted{answers: []any{
		map[string]any{"terms": []map[string]string{
			{"en": "林动", "ru": "Линь Дун", "kind": "person", "gender": "male"},
			{"en": "青阳镇", "ru": "посёлок Цинъян", "kind": "place"},
			{"en": "萧炎", "ru": "Сяо Янь", "kind": "person"},
			{"en": "林", "ru": "Линь", "kind": "person"},
			{"en": "林动", "ru": "Линь Дун", "kind": "person"},
		}},
		map[string]any{"problems": []any{}},
		map[string]any{"notes": []any{}},
		map[string]any{"paragraphs": []string{"Линь Дун вышел из посёлка Цинъян и оглянулся на родные улицы.", "— Пойдём, — сказал он."}},
	}}}
	tr := New(m)
	paragraphs := []string{"林动走出了青阳镇，回头看了一眼熟悉的街道。", "“走吧。”他说道。"}
	g := &glossary.Glossary{}
	if _, err := tr.Terms(context.Background(), paragraphs, g); err != nil {
		t.Fatal(err)
	}
	if len(g.Entries) != 2 || g.Entries[0].Source != "林动" || g.Entries[0].Note != "male" || g.Entries[1].Source != "青阳镇" {
		t.Fatalf("glossary %+v: only names of two characters or more that the chapter has, once each", g.Entries)
	}
	res, err := tr.Translate(context.Background(), Chapter{Paragraphs: paragraphs, Glossary: g})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) != 0 {
		t.Fatalf("problems %v", res.Problems)
	}
	if m.systems[0] != termsZhPrompt || !strings.Contains(m.users[0], "Chapter:\n林动走出了青阳镇") {
		t.Errorf("terms were not asked of the chapter with the Chinese prompt:\n%s", m.users[0])
	}
	if !strings.Contains(m.systems[1], "a Chinese web novel") || !strings.Contains(m.systems[1], "Palladius") {
		t.Errorf("check prompt not retold for Chinese:\n%s", m.systems[1])
	}
	if m.systems[3] != translateZhPrompt || !strings.Contains(m.users[3], "林动 → Линь Дун") {
		t.Errorf("translation not asked with the Chinese prompt and glossary:\n%s", m.users[3])
	}
}

func TestAnEnglishChapterKeepsTheEnglishPrompt(t *testing.T) {
	m := &withSystem{scripted: scripted{answers: []any{map[string]any{"paragraphs": []string{"Он встал."}}}}}
	if _, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{"He stood up."}}); err != nil {
		t.Fatal(err)
	}
	if m.systems[0] != translatePrompt {
		t.Fatal("English chapter got another prompt")
	}
}

func TestMemoryFindsChineseByCharacterPairs(t *testing.T) {
	m := newMemory([]Pair{
		{EN: "林动走出了青阳镇。", RU: "Линь Дун вышел из посёлка Цинъян."},
		{EN: "天色已晚，雨下个不停。", RU: "Стемнело, дождь не прекращался."},
	})
	got := m.like([]string{"林动又回到了青阳镇。"}, 1)
	if len(got) != 1 || got[0].RU != "Линь Дун вышел из посёлка Цинъян." {
		raw, _ := json.Marshal(got)
		t.Fatalf("like %s", raw)
	}
}

func TestSentencesOfChinese(t *testing.T) {
	if got := sentencesOf("天色已晚。林动走了！他去哪？"); len(got) != 3 || got[1] != "林动走了！" {
		t.Fatalf("%q", got)
	}
}
