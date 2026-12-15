package translate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

type scripted struct {
	answers []any
	users   []string
}

func (s *scripted) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	s.users = append(s.users, user)
	a := s.answers[0]
	s.answers = s.answers[1:]
	raw, _ := json.Marshal(a)
	return llm.Usage{Completion: 10}, json.Unmarshal(raw, out)
}

func TestRetriesWithTheProblemsUntilClean(t *testing.T) {
	m := &scripted{answers: []any{
		map[string]any{"paragraphs": []string{"Феликс встал.", "Король — "}},
		map[string]any{"paragraphs": []string{"Феликс Ариэль встал.", "Король нахмурился."}},
	}}
	tr := New(m)
	g := &glossary.Glossary{Entries: []glossary.Entry{{Source: "Felix Ariel", Target: "Феликс Ариэль"}}}
	res, err := tr.Translate(context.Background(), Chapter{
		Paragraphs: []string{"Felix Ariel stood up.", "The king frowned."},
		Glossary:   g,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) != 0 || res.Calls != 2 {
		t.Fatalf("problems %v after %d calls", res.Problems, res.Calls)
	}
	if !strings.Contains(m.users[0], "Felix Ariel → Феликс Ариэль") {
		t.Errorf("glossary not in the prompt:\n%s", m.users[0])
	}
	if !strings.Contains(m.users[1], "dangling dash") || !strings.Contains(m.users[1], `"Felix Ariel" must be translated`) {
		t.Errorf("retry does not name the problems:\n%s", m.users[1])
	}
}

func TestKeepsBestAttemptWhenNoneIsClean(t *testing.T) {
	m := &scripted{answers: []any{
		map[string]any{"paragraphs": []string{"один", "два", "три"}},
		map[string]any{"paragraphs": []string{"Он встал с crew cut.", "Король —"}},
		map[string]any{"paragraphs": []string{"Он встал.", "Король —"}},
	}}
	res, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{"He stood up.", "The king frowned."}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Paragraphs[0] != "Он встал." || len(res.Problems) != 1 {
		t.Fatalf("got %v with %v", res.Paragraphs, res.Problems)
	}
}

func TestSplitKeepsParagraphsWhole(t *testing.T) {
	ps := split([]string{"aaaa", "bbbb", "cccccccccc", "d"}, 8)
	if len(ps) != 3 || len(ps[2]) != 1 || ps[1][0] != "cccccccccc" && ps[2][0] != "d" {
		t.Fatalf("got %v", ps)
	}
}

func TestPieceThatLosesAParagraphIsTranslatedInHalves(t *testing.T) {
	merged := map[string]any{"paragraphs": []string{"Он встал. Король нахмурился.", "Ушёл."}}
	m := &scripted{answers: []any{
		merged, merged, merged,
		map[string]any{"paragraphs": []string{"Он встал."}},
		map[string]any{"paragraphs": []string{"Король нахмурился.", "Ушёл."}},
	}}
	res, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{"He stood up.", "The king frowned.", "Left."}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Он встал.", "Король нахмурился.", "Ушёл."}
	if strings.Join(res.Paragraphs, "|") != strings.Join(want, "|") || res.Calls != 5 {
		t.Fatalf("got %v after %d calls", res.Paragraphs, res.Calls)
	}
}

func TestTermsCheckFixesDropsAndSettles(t *testing.T) {
	m := &scripted{answers: []any{
		map[string]any{"terms": []map[string]string{
			{"en": "Commander Cornelia", "ru": "Командор Коронелия", "kind": "person"},
			{"en": "Darling", "ru": "Дорогой", "kind": "title"},
		}},
		map[string]any{"problems": []map[string]string{
			{"en": "Commander Cornelia", "action": "fix", "ru": "Командор Корнелия", "why": "transcription"},
			{"en": "Darling", "action": "drop", "ru": "", "why": "ordinary word"},
		}},
	}}
	g := &glossary.Glossary{Entries: []glossary.Entry{
		{Source: "Ashford", Target: "Эшфорд"},
		{Source: "Felix", Target: "Феликс", Checked: true},
	}}
	chapter := []string{"Then Commander Cornelia looked at Felix and Ashford.", "\"Darling, wait!\" she said."}
	changed, err := New(m).Terms(context.Background(), chapter, g)
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	got := map[string]glossary.Entry{}
	for _, e := range g.Entries {
		got[e.Source] = e
	}
	if e := got["Commander Cornelia"]; e.Target != "Командор Корнелия" || !e.Checked {
		t.Errorf("not fixed: %+v", e)
	}
	if _, ok := got["Darling"]; ok {
		t.Error("ordinary word kept")
	}
	if !got["Ashford"].Checked {
		t.Error("an old unchecked entry the chapter uses was not checked")
	}
	if strings.Contains(m.users[1], `"en": "Felix"`) {
		t.Errorf("a checked entry was sent again:\n%s", m.users[1])
	}
	if strings.Index(m.users[1], "Commander Cornelia") > strings.Index(m.users[1], `"en": "Ashford"`) {
		t.Errorf("new entries are not checked first:\n%s", m.users[1])
	}
}
