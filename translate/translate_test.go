package translate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

type scripted struct {
	answers []any
	users   []string
}

func (s *scripted) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	s.users = append(s.users, user)
	if len(s.answers) == 0 {
		return llm.Usage{}, errors.New("no answer scripted")
	}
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

func TestAMissedGlossaryTermAloneIsKeptWithoutRetrying(t *testing.T) {
	m := &scripted{answers: []any{map[string]any{"paragraphs": []string{"Он встал.", "Король нахмурился."}}}}
	g := &glossary.Glossary{Entries: []glossary.Entry{{Source: "Felix Ariel", Target: "Феликс Ариэль"}}}
	res, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{"Felix Ariel stood up.", "The king frowned."}, Glossary: g})
	if err != nil {
		t.Fatal(err)
	}
	if res.Calls != 1 || len(res.Problems) != 1 || !res.Problems[0].Glossary() {
		t.Fatalf("problems %v after %d calls", res.Problems, res.Calls)
	}
}

func TestKeepsBestAttemptWhenNoneIsClean(t *testing.T) {
	m := &scripted{answers: []any{
		map[string]any{"paragraphs": []string{"Он встал с crew cut.", "Король —"}},
		map[string]any{"paragraphs": []string{"Он встал.", "Король —"}},
		map[string]any{"paragraphs": []string{"Он встал с crew cut.", "Король —"}},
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
		merged,
		map[string]any{"paragraphs": []string{"Он встал."}},
		map[string]any{"paragraphs": []string{"Король нахмурился.", "Ушёл."}},
	}}
	res, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{"He stood up.", "The king frowned.", "Left."}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Он встал.", "Король нахмурился.", "Ушёл."}
	if strings.Join(res.Paragraphs, "|") != strings.Join(want, "|") || res.Calls != 3 {
		t.Fatalf("got %v after %d calls", res.Paragraphs, res.Calls)
	}
}

type looping struct {
	loops  func(user string) bool
	limits []llm.Limits
}

func (l *looping) JSON(ctx context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	l.limits = append(l.limits, llm.LimitsOf(ctx))
	if l.loops(user) {
		return llm.Usage{}, fmt.Errorf("%w after 900 tokens", llm.ErrTruncated)
	}
	var src []string
	_ = json.Unmarshal([]byte(user[strings.LastIndex(user, "):\n")+3:]), &src)
	ru := make([]string, len(src))
	for i, p := range src {
		ru[i] = "RU " + p
	}
	raw, _ := json.Marshal(map[string]any{"paragraphs": ru})
	return llm.Usage{}, json.Unmarshal(raw, out)
}

func TestAPieceTheModelLoopsOnIsCutShortThenSplitDownToSentences(t *testing.T) {
	m := &looping{loops: func(user string) bool {
		return strings.Contains(user, "Loop here.") && strings.Contains(user, "Fine too.") || strings.Contains(user, "Loop here. Fine too.")
	}}
	tr := New(m)
	res, err := tr.Translate(context.Background(), Chapter{Paragraphs: []string{"Before.", "Loop here. Fine too."}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Paragraphs, "|") != "RU Before.|RU Loop here. RU Fine too." {
		t.Errorf("got %q", res.Paragraphs)
	}
	if len(m.limits) < 4 || m.limits[0].MaxTokens == 0 || m.limits[0].NoRepeats || m.limits[1].NoRepeats || !m.limits[3].NoRepeats || m.limits[3].Temperature == 0 {
		t.Errorf("limits per attempt: %+v", m.limits)
	}
}

func TestALongRunOfOneLetterIsCutToThreeBothWays(t *testing.T) {
	m := &scripted{answers: []any{map[string]any{"paragraphs": []string{"«КАААААААААААРРРРРГХ!» — взревел дракон. Ммм, ххх."}}}}
	res, err := New(m).Translate(context.Background(), Chapter{Paragraphs: []string{`"KAAAAAAAARRRRRRRRGGGGGGGGGHHHHH!" the dragon roared. Mmm, Aaa, Book.`}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.users[0], `KAAARRRGGGHHH!`) || !strings.Contains(m.users[0], "Book") {
		t.Errorf("sent: %s", m.users[0])
	}
	if res.Paragraphs[0] != "— КАААРРРГХ! — взревел дракон. Ммм, ххх." {
		t.Errorf("got %q", res.Paragraphs[0])
	}
}

func TestSentencesOf(t *testing.T) {
	got := sentencesOf("He came. Did he? Yes! Then… nothing. Mr.Smith left")
	if strings.Join(got, "|") != "He came.|Did he?|Yes!|Then…|nothing.|Mr.Smith left" {
		t.Errorf("got %q", got)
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

func TestCheckGlossaryGoesThroughEveryUncheckedEntryInBatches(t *testing.T) {
	var answers []any
	for range 3 {
		answers = append(answers, map[string]any{"problems": []map[string]string{}})
	}
	answers[0] = map[string]any{"problems": []map[string]string{{"en": "Learner", "action": "fix", "ru": "Ученик", "why": "meaning"}}}
	m := &scripted{answers: answers}
	g := &glossary.Glossary{Entries: []glossary.Entry{
		{Source: "Florida Man", Target: "человек из Флориды", Locked: true},
		{Source: "Felix", Target: "Феликс", Checked: true},
	}}
	g.Entries = append(g.Entries, glossary.Entry{Source: "Learner", Target: "Быстрообучающийся"})
	for i := range MaxChecked + 5 {
		g.Entries = append(g.Entries, glossary.Entry{Source: fmt.Sprintf("Term %d", i), Target: fmt.Sprintf("Термин %d", i)})
	}
	looked, err := New(m).CheckGlossary(context.Background(), g)
	if err != nil || looked != MaxChecked+6 || len(m.users) != 2 {
		t.Fatalf("looked %d in %d requests, err %v", looked, len(m.users), err)
	}
	for _, e := range g.Entries {
		if !e.Checked && !e.Locked {
			t.Errorf("left unchecked: %+v", e)
		}
		if e.Source == "Learner" && e.Target != "Ученик" {
			t.Errorf("not fixed: %+v", e)
		}
		if e.Source == "Florida Man" && (e.Checked || e.Target != "человек из Флориды") {
			t.Errorf("a locked entry was touched: %+v", e)
		}
	}
	if strings.Contains(strings.Join(m.users, ""), `"en": "Florida Man"`) {
		t.Error("a locked entry was sent for checking")
	}
}

func TestMemoryPicksThePairsSharingRareWords(t *testing.T) {
	m := newMemory([]Pair{
		{EN: "He walked home.", RU: "Он пошёл домой."},
		{EN: "The Liberty Scanner beeped at him.", RU: "Сканер Свободы пискнул."},
		{EN: "He walked to the shop.", RU: "Он пошёл в магазин."},
		{EN: strings.Repeat("long ", 200), RU: "длинный"},
	})
	got := m.like([]string{"The Liberty Scanner found nothing, so he walked on."}, 1)
	if len(got) != 1 || got[0].RU != "Сканер Свободы пискнул." {
		t.Fatalf("picked %+v; the pair sharing the rare words must come first", got)
	}
	if len(m.pairs) != 3 {
		t.Errorf("kept %d pairs; a paragraph too long to be worth its tokens is left out", len(m.pairs))
	}
}

type promptRecorder struct{ users []string }

func (r *promptRecorder) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	r.users = append(r.users, user)
	i := strings.LastIndex(user, "):\n")
	var src []string
	if err := json.Unmarshal([]byte(user[i+3:]), &src); err != nil {
		return llm.Usage{}, err
	}
	for k := range src {
		src[k] = "ру " + src[k]
	}
	raw, _ := json.Marshal(map[string]any{"paragraphs": src})
	return llm.Usage{}, json.Unmarshal(raw, out)
}

func TestEachPieceSeesExamplesTheTextBeforeItAndTheStory(t *testing.T) {
	rec := &promptRecorder{}
	tr := New(rec)
	tr.PieceChars, tr.Attempts = 30, 1
	_, err := tr.Translate(context.Background(), Chapter{
		Paragraphs: []string{"Felix bought a Garand rifle.", "Then he went to sleep."},
		Context:    "Феликс (он) попал в мир магов.",
		Memory:     []Pair{{EN: "The Garand jammed.", RU: "Гаранд заклинило."}},
		Before:     []Pair{{EN: "End of the last chapter.", RU: "Конец прошлой главы."}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.users) != 2 {
		t.Fatalf("%d requests, want one per piece", len(rec.users))
	}
	first, second := rec.users[0], rec.users[1]
	for _, want := range []string{"Феликс (он) попал", "RU: Гаранд заклинило.", "RU: Конец прошлой главы."} {
		if !strings.Contains(first, want) {
			t.Errorf("the first piece is not shown %q:\n%s", want, first)
		}
	}
	if !strings.Contains(second, "EN: Felix bought a Garand rifle.\nRU: ру Felix bought a Garand rifle.") || strings.Contains(second, "Конец прошлой главы") {
		t.Errorf("the second piece must see the piece before it, not the last chapter:\n%s", second)
	}
}

func TestEveryPieceAttemptIsLogged(t *testing.T) {
	var lines []string
	tr := New(&promptRecorder{})
	tr.PieceChars, tr.Attempts = 30, 2
	tr.Log = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	if _, err := tr.Translate(context.Background(), Chapter{Paragraphs: []string{"Felix bought a rifle.", "Then he slept."}}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"piece 1/2 attempt 1: ", "piece 2/2 attempt 2 failed after", "of 1 paragraphs", "1 problems: paragraph 1: English left untranslated"} {
		if !strings.Contains(joined, want) {
			t.Errorf("log lacks %q:\n%s", want, joined)
		}
	}
}

func TestAWordTheChapterAlsoWritesInLowercaseIsNotATerm(t *testing.T) {
	m := &scripted{answers: []any{
		map[string]any{"terms": []map[string]string{
			{"en": "King", "ru": "Король", "kind": "title"},
			{"en": "Felix", "ru": "Феликс", "kind": "person"},
			{"en": "Mana", "ru": "Мана", "kind": "system"},
		}},
		map[string]any{"problems": []any{}},
		map[string]any{"notes": []map[string]string{{"en": "Felix", "about": "the hero from Florida"}}},
	}}
	g := &glossary.Glossary{Entries: []glossary.Entry{
		{Source: "Fine", Target: "Изящный", Kind: "other"},
		{Source: "Bed", Target: "Кровать", Kind: "item", Locked: true},
	}}
	paragraphs := []string{"\"Meh, fine.\" The King frowned at Felix.", "He slept on a king-size bed and felix snored.", "Then the Mana flowed."}
	if _, err := New(m).Terms(context.Background(), paragraphs, g); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range g.Entries {
		got = append(got, e.Source)
	}
	if strings.Join(got, ",") != "Bed,Felix,Mana" {
		t.Errorf("glossary %v, want the locked Bed, Felix and Mana", got)
	}
	if e := g.Entries[1]; e.Source != "Felix" || e.About != "the hero from Florida" {
		t.Errorf("Felix has no note: %+v", e)
	}
	if block := glossaryBlock(g.Entries); !strings.Contains(block, "Felix → Феликс (person) — the hero from Florida") {
		t.Errorf("the note is not in the prompt:\n%s", block)
	}
}

func TestWordsThreeBooksAgreeOnReachTheSharedGlossary(t *testing.T) {
	book := func(level string) *glossary.Glossary {
		return &glossary.Glossary{Entries: []glossary.Entry{
			{Source: "Level", Target: level, Kind: "system", About: "a stage of strength"},
			{Source: "Felix", Target: "Феликс", Kind: "person"},
			{Source: "Guild", Target: "Гильдия", Kind: "organisation"},
			{Source: "Aura", Target: "Аура", Kind: "system"},
		}}
	}
	books := []*glossary.Glossary{book("Уровень"), book("Уровень"), book("Уровень"), book("Ступень")}
	m := &scripted{answers: []any{map[string]any{"terms": []map[string]any{
		{"en": "Level", "shared": true, "about": "a stage of a character's strength"},
		{"en": "Aura", "shared": false, "about": ""},
	}}}}
	shared := &glossary.Glossary{}
	changed, err := New(m).Promote(context.Background(), books, shared)
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	if !strings.Contains(m.users[0], `"en": "Level"`) || strings.Contains(m.users[0], "Felix") || strings.Contains(m.users[0], "Guild") {
		t.Errorf("candidates sent:\n%s", m.users[0])
	}
	if len(shared.Entries) != 1 || shared.Entries[0].Target != "Уровень" || shared.Entries[0].Kind != "system" {
		t.Errorf("shared %+v", shared.Entries)
	}
	if strings.Join(shared.Rejected, ",") != "Aura" {
		t.Errorf("rejected %v", shared.Rejected)
	}
	if changed, _ := New(m).Promote(context.Background(), books, shared); changed || len(m.users) != 1 {
		t.Errorf("asked again: changed %v after %d calls", changed, len(m.users))
	}
}

func TestAnswerTokensFitChinese(t *testing.T) {
	zh := mustJSON([]string{strings.Repeat("他走进房间，看见一只黑狗。", 300)})
	if got := answerTokens(zh); got < utf8.RuneCountInString(zh)+512 {
		t.Errorf("Chinese budget %d for %d runes: a Russian answer runs about a token per character", got, utf8.RuneCountInString(zh))
	}
	en := mustJSON([]string{strings.Repeat("He walked into the room and saw a black dog. ", 100)})
	if got := answerTokens(en); got != utf8.RuneCountInString(en)*3/4+512 {
		t.Errorf("English budget changed: %d", got)
	}
}
