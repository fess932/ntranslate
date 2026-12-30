package game

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

func ptr(s string) *string { return &s }

func line(id, who, what string) Item {
	code := `"` + mark + `"`
	if who != "" {
		code = who + " " + code
	}
	return Item{ID: id, Lines: []Line{{Code: code, What: ptr(what), Who: who, Name: who}}}
}

func TestInspect(t *testing.T) {
	woman := Person{EN: "Kat", Gender: "female"}
	terms := []glossary.Entry{{Source: "Kat", Target: "Кэт"}}
	for _, c := range []struct {
		name, en, ru string
		fatal, soft  bool
	}{
		{"fine", "Hi, [player_name]! {i}Really?{/i}", "Привет, [player_name]! {i}Правда?{/i}", false, false},
		{"variable translated", "Hi, [player_name]!", "Привет, [имя]!", true, false},
		{"tag lost", "{i}Really?{/i}", "Правда?", true, false},
		{"tags crossed", "{i}{b}No{/b}{/i}", "{i}{b}Нет{/i}{/b}", true, false},
		{"line break lost", "One.\nTwo.", "Раз. Два.", true, false},
		{"empty", "Fine.", "", true, false},
		{"chinese", "Fine.", "好的.", true, false},
		{"loop", "Yes, please, go on.", "да да да да да да да", true, false},
		{"refusal", "Fuck me.", "Извините, я не могу перевести этот текст.", true, false},
		{"english left", "It fits our arrangement.", "Это подходит нашему arrangement.", false, true},
		{"glossary", "Kat smiles.", "Катя улыбается.", false, true},
		{"her own gender", "I did it.", "Я сделал это.", false, true},
		{"both genders", "I am glad.", "Рад(а).", false, true},
		{"both genders with a slash", "I did it.", "Это сделал/а я.", false, true},
		{"cut off", "She winks and leaves.", "Она подмигивает", false, true},
		{"numbers", "Room 214.", "Комната 241.", false, true},
		{"moans may repeat", "ah ah ah ah ah ah", "ах ах ах ах ах ах", false, false},
	} {
		fatal, soft := false, false
		for _, f := range inspect(c.en, c.ru, terms, woman) {
			if f.fatal {
				fatal = true
			} else {
				soft = true
			}
		}
		if fatal != c.fatal || (soft != c.soft && !c.fatal) {
			t.Errorf("%s: fatal %v soft %v: %v", c.name, fatal, soft, inspect(c.en, c.ru, terms, woman))
		}
	}
}

func TestTidyKeepsTheEdges(t *testing.T) {
	if got := tidy("\n{b}Copied.{/b} ", "{b}Скопировано.{/b}"); got != "\n{b}Скопировано.{/b} " {
		t.Errorf("%q", got)
	}
}

func TestWrongGender(t *testing.T) {
	for _, c := range []struct {
		ru, gender string
		wrong      bool
	}{
		{"Да, я немного увлеклась.", "male", true}, {"Да, я немного увлеклась.", "female", false},
		{"Я не хотел.", "female", true}, {"Он видел, как она пришла.", "male", false}, {"Я не хотел.", "unknown", false},
	} {
		if got := wrongGender(c.ru, c.gender); (got != "") != c.wrong {
			t.Errorf("%s %s: %q", c.gender, c.ru, got)
		}
	}
}

func TestBegins(t *testing.T) {
	for _, c := range []struct {
		en, echo string
		want     bool
	}{
		{"She winks at you.", "She winks at", true},
		{"{i}She winks{/i}", "She winks", true},
		{"She winks at you.", "Kat looks at you", false},
		{"Huh?", "Huh?", true},
		{"She winks at you.", "", false},
		{"...", "", true},
		{"Are you sure?", "(choice) Are you sure?", true},
		{"MMMnnhhhh... mwah~", "MMnnhhhhh... mwah", true},
	} {
		if begins(c.en, c.echo) != c.want {
			t.Errorf("%q / %q: want %v", c.en, c.echo, c.want)
		}
	}
}

func TestAlignPairsOnlyWhatMatches(t *testing.T) {
	en := File{Items: []Item{{Anchor: "Label a"}, line("1", "kat", "Hi"), line("2", "", "She waves."), {Anchor: "Scene x"},
		line("3", "kat", "New line"), line("4", "kat", "Bye"), {Anchor: "menu", Choices: []string{"Go"}}, line("5", "mc", "Ok")}}
	ru := File{Items: []Item{{Anchor: "Label a"}, line("1", "kat", "Привет"), line("2", "", "Она машет."), {Anchor: "Scene x"},
		line("4", "kat", "Пока"), {Anchor: "menu", Choices: []string{"Идти"}}, line("5", "mc", "Ладно")}}
	lines, choices := align(en, ru)
	got := []string{}
	for _, p := range lines {
		got = append(got, p.a.text+"="+p.b.text)
	}
	if s := strings.Join(got, " "); s != "Hi=Привет She waves.=Она машет. Ok=Ладно" {
		t.Fatal(s)
	}
	if len(choices) != 1 || choices[0] != [2]string{"Go", "Идти"} {
		t.Fatal(choices)
	}
}

func TestMemory(t *testing.T) {
	m := NewMemory()
	m.Add(Record{Who: "kat", Prev: "a", EN: "Sure?", RU: "Уверен?"})
	m.Add(Record{Who: "kat", EN: "I brought the red umbrella for you", RU: "Я принесла тебе красный зонт"})
	if _, ok := m.Known("kat", "b", "Sure?"); ok {
		t.Error("a short line was reused in another place")
	}
	if _, ok := m.Known("kat", "b", "I brought the red umbrella for you"); !ok {
		t.Error("a long line was not reused")
	}
	if got := m.Similar([]string{"Where is my red umbrella?"}, 3); len(got) != 1 || !strings.Contains(got[0].RU, "зонт") {
		t.Errorf("similar: %v", got)
	}
}

func TestQuotingSurvivesTheScript(t *testing.T) {
	if got := say("a  \"b\"\n\\"); got != `"a \ \"b\"\n\\"` {
		t.Error(got)
	}
	if got := scriptName("../../x/a_ren.py"); got != filepath.Join("x", "a.rpy") {
		t.Error(got)
	}
}

// model answers by the scene it is shown; spoil may damage an answer.
type model struct {
	spoil func(call int, n, en string) (echo, ru string)
	calls int
}

var numbered = regexp.MustCompile(`(?m)^\[(\d\d)\] \([^)]*\) (.*)$`)

func (m *model) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	m.calls++
	ans := map[string]map[string]string{}
	for _, x := range numbered.FindAllStringSubmatch(user, -1) {
		echo, ru := m.spoil(m.calls, x[1], x[2])
		ans[x[1]] = map[string]string{"en": echo, "ru": ru}
	}
	raw, _ := json.Marshal(ans)
	return llm.Usage{}, json.Unmarshal(raw, out)
}

func newJob(t *testing.T, m llm.JSONModel) *job {
	return &job{Options: Options{Model: m, Workers: 1, Attempts: 3, BatchLines: 20, BatchChars: 2500}, work: t.TempDir(),
		memory: NewMemory(), cast: Cast{"kat": {EN: "Kat", RU: "Кэт", Gender: "female"}}, glossary: &glossary.Glossary{}}
}

func TestSlidAnswersAreAskedAgain(t *testing.T) {
	ru := map[string]string{"One apple": "Одно яблоко", "Two pears": "Две груши", "Three plums": "Три сливы"}
	m := &model{spoil: func(call int, n, en string) (string, string) {
		if call == 1 && n != "01" {
			return "One apple", ru["One apple"]
		}
		return en, "Кэт: " + ru[en]
	}}
	us := []unit{{who: "kat", en: "One apple"}, {who: "kat", en: "Two pears"}, {who: "kat", en: "Three plums"}}
	j := newJob(t, m)
	if err := j.run(context.Background(), [][]unit{us}, nil); err != nil {
		t.Fatal(err)
	}
	for _, u := range us {
		if u.ru != ru[u.en] {
			t.Errorf("%q → %q", u.en, u.ru)
		}
	}
	if m.calls != 2 {
		t.Errorf("%d calls", m.calls)
	}
}

func TestABrokenLineStaysEnglish(t *testing.T) {
	m := &model{spoil: func(_ int, _, en string) (string, string) { return en, "Привет, [имя]" }}
	us := []unit{{who: "kat", en: "Hello, [player_name]"}}
	j := newJob(t, m)
	if err := j.run(context.Background(), [][]unit{us}, nil); err != nil {
		t.Fatal(err)
	}
	if us[0].ru != "" || len(j.report.Left) != 1 || j.memory.Len() != 0 {
		t.Errorf("%+v %+v", us[0], j.report)
	}
	f := File{Name: "a.rpy", Items: []Item{line("x", "kat", "Hello, [player_name]")}}
	if s := scriptOf(f, us); s != "" {
		t.Errorf("an untranslated line was written: %s", s)
	}
}

func TestLabelsAreNotPartOfTheTranslation(t *testing.T) {
	j := newJob(t, nil)
	for _, c := range [][3]string{
		{"Go", "(выбор) Идти", "Идти"}, {"(Leave)", "(Уйти) сейчас", "(Уйти) сейчас"}, {"Hi", "Кэт: Привет", "Привет"},
		{"One thing: no", "Одно: нет", "Одно: нет"},
	} {
		if got := j.unnamed(&unit{who: "kat", en: c[0]}, c[1]); got != c[2] {
			t.Errorf("%q: %q", c[1], got)
		}
	}
}

func TestEngineStrings(t *testing.T) {
	ru := engineRussian()
	if len(ru) < 300 || ru["Are you sure?"] == "" || ru["{#month_short}Feb"] == "" {
		t.Errorf("%d strings, %q", len(ru), ru["Are you sure?"])
	}
	for en, r := range ru {
		if counted(tokens(en)) != counted(tokens(r)) {
			t.Logf("codes differ: %q %q", en, r)
		}
	}
}

// TestRealGame runs a game's own engine: NTRANSLATE_GAME=<folder of a copy>.
func TestRealGame(t *testing.T) {
	dir := os.Getenv("NTRANSLATE_GAME")
	if dir == "" {
		t.Skip("NTRANSLATE_GAME is not set")
	}
	g, err := Extract(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Files) == 0 || len(g.Strings) == 0 {
		t.Fatal("nothing extracted")
	}
	buttons, names := 0, 0
	for _, s := range g.Strings {
		if s.Kind == "ui" && !s.Common {
			buttons++
		}
		if s.Kind == "ui" && strings.Contains(s.File, ".rpy") && regexp.MustCompile(`\.(png|jpg|webp|ogg|wav|mp3)$`).MatchString(s.Text) {
			t.Errorf("a file name taken for text: %q", s.Text)
		}
		if s.Kind == "name" {
			names++
		}
	}
	if buttons < 10 {
		t.Errorf("only %d texts found in the game's screens", buttons)
	}
	if names == 0 {
		t.Error("no characters found")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "game", helperName+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestUnnamed(t *testing.T) {
	j := &job{cast: Cast{"t": {EN: "[tName]", RU: "[tName]"}, "a": {EN: "Aoi", RU: "Аой"}}}
	for _, c := range []struct{ who, en, ru, want string }{
		{"t", "Why?", "[tName] Почему?", "Почему?"},
		{"t", "Why?", "[tName]: Почему?", "Почему?"},
		{"t", "I am [tName].", "[tName] — это я.", "[tName] — это я."},
		{"a", "Why?", "Аой: Почему?", "Почему?"},
	} {
		if got := j.unnamed(&unit{who: c.who, en: c.en}, c.ru); got != c.want {
			t.Errorf("%q: got %q, want %q", c.ru, got, c.want)
		}
	}
}

func TestLinkIsNotText(t *testing.T) {
	if sayable("https://example.com/my-game") || sayable(`C:\Games\My Game`) || !sayable("See https://example.com now") {
		t.Error("a bare link or path has nothing to translate")
	}
}

func TestNamesComeFromTheCast(t *testing.T) {
	c := Cast{
		"b": {EN: "Blair", RU: "Блейр"},
		"x": {EN: "Guard", RU: "Охранник"}, "y": {EN: "Guard", RU: "Охранница"},
	}
	ui := []unit{{who: "#name", en: "Blair"}, {who: "#ui", en: "Blair"}, {who: "#name", en: "Guard"}, {who: "#name", en: "Piper"}}
	c.name(ui)
	if ui[0].ru != "Блейр" || ui[1].ru != "" || ui[2].ru != "" || ui[3].ru != "" {
		t.Errorf("got %+v", ui)
	}
}
