package game

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

//go:embed prompts/scene.txt
var scenePrompt string

//go:embed prompts/ui.txt
var uiPrompt string

// Options say what to translate and how.
type Options struct {
	Model llm.JSONModel
	// From are folders of the same game in Russian, of any version: their
	// lines are reused where the scripts match.
	From []string
	// Force translates a game that has Russian already.
	Force bool
	// Limit stops after this many lines, to try a model; 0 means all.
	Limit int
	// Workers is how many requests run at once.
	Workers int
	// BatchLines and BatchChars cap one request.
	BatchLines, BatchChars int
	// Attempts per line, the first one included.
	Attempts int
	// Font replaces the game's fonts that have no Russian letters.
	Font string
	Log  func(format string, args ...any)
}

// Report is what came out.
type Report struct {
	Lines, Reused, Translated int
	// Left are lines that stay in English: nothing passed the checks.
	Left []Trouble
	// Doubtful are lines translated with something still looking wrong.
	Doubtful []Trouble
	Fonts    []string
	Verdict  *Verdict
	// Notes say what else was done to the game.
	Notes []string
	Took  time.Duration
}

// Trouble is a line worth looking at.
type Trouble struct {
	Where string `json:"where"`
	EN    string `json:"en"`
	RU    string `json:"ru"`
	What  string `json:"what"`
}

// unit is one line to be shown in Russian.
type unit struct {
	where, who, prev, en string
	ru                   string
	left                 bool
}

type job struct {
	Options
	game     *Game
	work     string
	memory   *Memory
	cast     Cast
	glossary *glossary.Glossary

	mu     sync.Mutex
	report Report
	todo   int
	done   int
	start  time.Time
	saved  time.Time
}

// ErrHasRussian means the game comes with a Russian translation of its own.
var ErrHasRussian = errors.New("the game has a Russian translation already")

// Translate translates the game at dir and puts the result into it. What it
// has done is kept in the folder ntranslate next to it, so a run that was stopped goes on where
// it was, and the next version of the game costs only its new lines.
func Translate(ctx context.Context, dir string, o Options) (*Report, error) {
	e, err := open(dir)
	if err != nil {
		return nil, err
	}
	o.Workers, o.Attempts = max(1, o.Workers), max(1, o.Attempts)
	if o.BatchLines <= 0 {
		o.BatchLines = 20
	}
	o.BatchLines = min(o.BatchLines, 99)
	if o.BatchChars <= 0 {
		o.BatchChars = 2500
	}
	t := &job{Options: o, work: e.work(), start: time.Now(), saved: time.Now()}
	t.logf("Reading the game…")
	if t.game, err = e.read(ctx); err != nil {
		return nil, err
	}
	scenes, ui := t.units()
	t.logf("%s: %d lines, %d choices and buttons", t.game.Title, count(scenes), len(ui))
	if !o.Force && !e.ours() {
		if n, all := t.game.russian(); n > all/2 {
			return nil, fmt.Errorf("%w: %d of %d lines; choose it in the game's settings", ErrHasRussian, n, all)
		}
	}
	if err := os.MkdirAll(t.work, 0o755); err != nil {
		return nil, err
	}
	if t.memory, err = LoadMemory(filepath.Join(t.work, "memory.json")); err != nil {
		return nil, fmt.Errorf("memory: %w", err)
	}
	if t.cast, err = loadCast(filepath.Join(t.work, "cast.json")); err != nil {
		return nil, fmt.Errorf("cast: %w", err)
	}
	if t.glossary, err = glossary.Load(filepath.Join(t.work, "glossary.json")); err != nil {
		return nil, fmt.Errorf("glossary: %w", err)
	}
	if _, ok := e.(renpyGame); ok {
		for en, ru := range engineRussian() {
			t.memory.Add(Record{Who: "#ui", EN: en, RU: ru, Human: true})
		}
	}
	for _, r := range t.game.Known {
		t.memory.Add(r)
	}
	for _, us := range scenes {
		for i := range us {
			us[i].who = t.cast.teller(us[i])
		}
	}
	names := map[string]string{}
	for _, from := range o.From {
		if err := t.learn(ctx, from, names); err != nil {
			t.logf("  %s: not usable: %v", from, err)
		}
	}

	t.cast.name(ui)
	var missing []string
	for _, us := range append(scenes, ui) {
		for i := range us {
			t.report.Lines++
			if us[i].ru == "" {
				t.recall(&us[i])
			}
			if us[i].ru == "" {
				missing = append(missing, us[i].en)
			}
		}
	}
	t.report.Reused = t.report.Lines - len(missing)
	t.logf("Translated before: %d, to translate: %d", t.report.Reused, len(missing))
	t.todo = len(missing)
	if o.Limit > 0 {
		t.todo = min(t.todo, o.Limit)
	}
	// Labels are written With Capitals, which says nothing about names.
	var spoken []string
	for _, us := range scenes {
		for _, u := range us {
			if u.ru == "" && ends(u.en) {
				spoken = append(spoken, u.en)
			}
		}
	}
	if len(missing) > 0 {
		t.logf("Characters and names…")
		if err := t.fillCast(ctx, names); err != nil {
			return nil, err
		}
		t.cast.name(ui)
		if err := t.fillGlossary(ctx, spoken); err != nil {
			return nil, err
		}
		t.logf("Translating…")
		t.start = time.Now()
		if err := t.run(ctx, scenes, ui); err != nil {
			_ = t.memory.Save(filepath.Join(t.work, "memory.json"))
			return nil, err
		}
	}
	if err := t.memory.Save(filepath.Join(t.work, "memory.json")); err != nil {
		return nil, err
	}
	if err := e.write(ctx, t, scenes, ui); err != nil {
		return nil, err
	}
	t.report.Took = time.Since(t.start)
	return &t.report, writeWhole(filepath.Join(t.work, "report.json"), []byte(mustJSON(map[string]any{
		"left_in_english": t.report.Left, "doubtful": t.report.Doubtful, "engine": t.report.Verdict,
	})+"\n"))
}

func count(scenes [][]unit) int {
	n := 0
	for _, s := range scenes {
		n += len(s)
	}
	return n
}

// units lists the lines, script by script, and the text outside dialogue.
func (t *job) units() (scenes [][]unit, ui []unit) {
	for _, f := range t.game.Files {
		var us []unit
		prev := ""
		for _, it := range f.Items {
			for _, l := range spokenOf(it) {
				us = append(us, unit{where: fmt.Sprintf("%s:%d", f.Name, it.Num), who: l.who, prev: prev, en: l.text})
				prev = l.text
			}
		}
		scenes = append(scenes, us)
	}
	for _, s := range t.game.Strings {
		ui = append(ui, unit{where: fmt.Sprintf("%s:%d", s.File, s.Num), who: "#" + s.Kind, en: s.Text})
	}
	return scenes, ui
}

func (t *job) recall(u *unit) {
	if !sayable(u.en) {
		u.ru = u.en
		return
	}
	if r, ok := t.memory.Known(u.who, u.prev, u.en); ok {
		u.ru = r.RU
	}
}

// russian counts the lines the game itself has in Russian.
func (g *Game) russian() (n, all int) {
	for _, f := range g.Files {
		for _, it := range f.Items {
			for _, l := range spokenOf(it) {
				if !sayable(l.text) {
					continue
				}
				all++
				if cyrillic(l.russian) {
					n++
				}
			}
		}
	}
	return n, all
}

// learn takes the lines of another build of the game that is in Russian,
// either as a translation or with the Russian text put into the scripts.
func (t *job) learn(ctx context.Context, dir string, names map[string]string) error {
	t.logf("Learning from %s…", dir)
	if old, err := LoadMemory(filepath.Join(dir, "ntranslate", "memory.json")); err == nil {
		for _, r := range old.records {
			t.memory.Add(r)
		}
	}
	g, err := Extract(ctx, dir)
	if err != nil {
		return err
	}
	before := t.memory.Len()
	add := func(who, prev, en, ru string) {
		if !sayable(en) || !cyrillic(ru) {
			return
		}
		for _, f := range inspect(en, ru, nil, Person{}) {
			if f.fatal {
				return
			}
		}
		t.memory.Add(Record{Who: who, Prev: prev, EN: en, RU: ru, Human: true})
	}
	if n, all := g.russian(); n > all/2 {
		for _, f := range g.Files {
			prev := ""
			for _, it := range f.Items {
				for _, l := range spokenOf(it) {
					add(l.who, prev, l.text, l.russian)
					prev = l.text
				}
			}
		}
		for _, s := range g.Strings {
			add("#"+s.Kind, "", s.Text, s.Russian)
			if s.Var != "" && cyrillic(s.Russian) {
				names[s.Var] = s.Russian
			}
		}
		t.logf("  %d lines", t.memory.Len()-before)
		return nil
	}
	theirs := map[string]File{}
	for _, f := range g.Files {
		theirs[f.Name] = f
	}
	for _, f := range t.game.Files {
		b, ok := theirs[f.Name]
		if !ok {
			continue
		}
		lines, choices := align(f, b)
		for _, p := range lines {
			add(p.a.who, p.a.prev, p.a.text, p.b.text)
		}
		for _, p := range choices {
			add("#choice", "", p[0], p[1])
		}
	}
	vars := map[string]string{}
	for _, s := range g.Strings {
		if s.Var != "" {
			vars[s.Var] = s.Text
		}
	}
	for _, s := range t.game.Strings {
		if ru := vars[s.Var]; s.Var != "" && cyrillic(ru) {
			names[s.Var] = ru
			add("#name", "", s.Text, ru)
		}
	}
	t.logf("  %d lines", t.memory.Len()-before)
	return nil
}

// batch is a stretch of a script with lines to translate in it.
type batch struct {
	all   []unit
	lines []*unit
	from  int
	to    int
	ui    bool
}

const (
	contextBefore = 8
	contextAfter  = 3
	// apart is how many translated lines in a row end a batch.
	apart = 12
)

func (t *job) batches(us []unit, ui bool) []batch {
	var out []batch
	var cur batch
	size, last := 0, 0
	flush := func() {
		if len(cur.lines) > 0 {
			out = append(out, cur)
		}
		cur, size = batch{}, 0
	}
	for i := range us {
		u := &us[i]
		if u.ru != "" {
			continue
		}
		if len(cur.lines) == t.BatchLines || size+len(u.en) > t.BatchChars || (!ui && i-last > apart) {
			flush()
		}
		if len(cur.lines) == 0 {
			cur = batch{all: us, from: i, ui: ui}
		}
		cur.lines = append(cur.lines, u)
		cur.to, last = i, i
		size += len(u.en)
	}
	flush()
	return out
}

// run translates scripts side by side, each one from its beginning, so every
// batch sees the translation of the lines before it.
func (t *job) run(ctx context.Context, scenes [][]unit, ui []unit) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	queue := make(chan []batch)
	var wg sync.WaitGroup
	for range t.Workers {
		wg.Go(func() {
			for bs := range queue {
				for _, b := range bs {
					if ctx.Err() != nil || (t.Limit > 0 && t.progress() >= t.Limit) {
						break
					}
					if err := t.batch(ctx, b); err != nil {
						cancel(err)
						break
					}
				}
			}
		})
	}
	work := [][]batch{}
	for _, us := range scenes {
		work = append(work, t.batches(us, false))
	}
	sort.SliceStable(work, func(i, j int) bool { return len(work[i]) > len(work[j]) })
	for _, b := range t.batches(ui, true) {
		work = append(work, []batch{b})
	}
	for _, bs := range work {
		if len(bs) > 0 {
			queue <- bs
		}
	}
	close(queue)
	wg.Wait()
	return context.Cause(ctx)
}

func (t *job) progress() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

// try is the best translation of a line so far.
type try struct {
	ru     string
	faults []fault
}

func (a try) worse(b try) bool {
	af, bf := fatals(a.faults), fatals(b.faults)
	if (af > 0) != (bf > 0) {
		return af > 0
	}
	return len(a.faults) > len(b.faults)
}

func fatals(fs []fault) int {
	n := 0
	for _, f := range fs {
		if f.fatal {
			n++
		}
	}
	return n
}

// batch translates the lines of b together, then asks again only for those
// that did not pass, telling what is wrong with each.
func (t *job) batch(ctx context.Context, b batch) error {
	best := map[*unit]try{}
	ask := b.lines
	for attempt := 1; attempt <= t.Attempts && len(ask) > 0; attempt++ {
		size := len(ask)
		if attempt > 1 {
			size = retryLines
		}
		if attempt > 2 {
			size = 1
		}
		got := map[*unit]string{}
		for part := range slices.Chunk(ask, size) {
			if err := t.collect(ctx, b, part, best, got); err != nil {
				return err
			}
		}
		tries := map[*unit]try{}
		var en, ru []string
		var in []*unit
		for _, u := range ask {
			text, ok := got[u]
			if !ok {
				continue
			}
			text = tidy(u.en, strings.ReplaceAll(text, `\n`, "\n"))
			fs := inspect(u.en, text, t.terms(u.en, true), t.cast[u.who])
			if w := latinWord.FindString(plain(text)); w != "" && u.who == "#choice" {
				fs = append(fs, fault{"English left untranslated: " + w, false})
			}
			tries[u] = try{text, fs}
			en, ru, in = append(en, u.en), append(ru, text), append(in, u)
		}
		for _, i := range shifted(en, ru) {
			for _, k := range []int{i - 1, i} {
				x := tries[in[k]]
				x.faults = append(x.faults, fault{"the same translation as the neighbouring line, which says something else", false})
				tries[in[k]] = x
			}
		}
		var again []*unit
		for _, u := range ask {
			n, ok := tries[u]
			if old, had := best[u]; ok && (!had || old.worse(n)) {
				best[u] = n
			}
			if x, had := best[u]; !had || len(x.faults) > 0 {
				again = append(again, u)
			}
		}
		ask = again
	}
	t.keep(b, best)
	return nil
}

var latinWord = regexp.MustCompile(`[A-Za-z]{4,}`)

// retryLines is how many lines are asked for at once when they went wrong in
// a large batch.
const retryLines = 8

// collect asks for lines and puts the answers into got. When no answer can be
// used at all, it asks for each half apart.
func (t *job) collect(ctx context.Context, b batch, ask []*unit, best map[*unit]try, got map[*unit]string) error {
	some, err := t.request(ctx, b, ask, best)
	if err == nil {
		maps.Copy(got, some)
		return nil
	}
	if ctx.Err() != nil || errors.Is(err, llm.ErrUnavailable) || errors.Is(err, llm.ErrNoModel) {
		return err
	}
	t.logf("  %s: %v", ask[0].where, err)
	if len(ask) < 2 {
		return nil
	}
	half := len(ask) / 2
	if err := t.collect(ctx, b, ask[:half], best, got); err != nil {
		return err
	}
	return t.collect(ctx, b, ask[half:], best, got)
}

func (t *job) keep(b batch, best map[*unit]try) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, u := range b.lines {
		t.done++
		x, ok := best[u]
		what := make([]string, len(x.faults))
		for i, f := range x.faults {
			what[i] = f.text
		}
		if !ok {
			what = []string{"the model gave no answer"}
		}
		trouble := Trouble{u.where, u.en, x.ru, strings.Join(what, "; ")}
		if !ok || fatals(x.faults) > 0 {
			u.left = true
			t.report.Left = append(t.report.Left, trouble)
			continue
		}
		if len(x.faults) > 0 {
			t.report.Doubtful = append(t.report.Doubtful, trouble)
		}
		u.ru = x.ru
		t.report.Translated++
		t.memory.Add(Record{Who: u.who, Prev: u.prev, EN: u.en, RU: u.ru})
	}
	left := "…"
	if t.done > 0 {
		left = (time.Since(t.start) * time.Duration(max(0, t.todo-t.done)) / time.Duration(t.done)).Round(time.Second).String()
	}
	t.logf("  %d / %d, about %s left", t.done, t.todo, left)
	if time.Since(t.saved) > 20*time.Second {
		t.saved = time.Now()
		if err := t.memory.Save(filepath.Join(t.work, "memory.json")); err != nil {
			t.logf("  not saved: %v", err)
		}
	}
}

// request asks the model for the lines in ask, showing the scene around them.
func (t *job) request(ctx context.Context, b batch, ask []*unit, best map[*unit]try) (map[*unit]string, error) {
	number := map[*unit]string{}
	props := map[string]any{}
	texts := make([]string, len(ask))
	for i, u := range ask {
		number[u] = fmt.Sprintf("%02d", i+1)
		props[number[u]] = object(map[string]any{"en": str, "ru": str})
		texts[i] = u.en
	}
	from, to := b.from, b.to
	if !b.ui {
		from, to = max(0, from-contextBefore), min(len(b.all)-1, to+contextAfter)
	}
	var scene, faults strings.Builder
	first, last := to, from
	for i := from; i <= to; i++ {
		if _, ok := number[&b.all[i]]; ok {
			first, last = min(first, i), max(last, i)
		}
	}
	if first > from && !b.ui {
		scene.WriteString("Before (do not translate):\n")
	}
	speakers := map[string]bool{}
	shown := map[string]bool{}
	for i := from; i <= to; i++ {
		u := &b.all[i]
		n, asked := number[u]
		if !asked && (b.ui || !near(b, number, i)) {
			continue
		}
		if i == first {
			fmt.Fprintf(&scene, "\nTranslate %d lines, [01] to [%02d]:\n", len(ask), len(ask))
		}
		if i == last+1 {
			scene.WriteString("\nAfter (do not translate):\n")
		}
		speakers[u.who] = true
		shown[u.en] = true
		ru := u.ru
		if ru == "" {
			ru = best[u].ru
		}
		switch {
		case asked && b.ui:
			fmt.Fprintf(&scene, "[%s] %s\n", n, flat(u.en))
		case asked:
			fmt.Fprintf(&scene, "[%s] (%s) %s\n", n, t.speaker(u.who), flat(u.en))
		case ru != "":
			fmt.Fprintf(&scene, "= (%s) %s → %s\n", t.speaker(u.who), flat(u.en), flat(ru))
		default:
			fmt.Fprintf(&scene, "= (%s) %s\n", t.speaker(u.who), flat(u.en))
		}
		if x, had := best[u]; asked && had && len(x.faults) > 0 {
			fmt.Fprintf(&faults, "[%s] was: %s\n", n, flat(x.ru))
			for _, f := range x.faults {
				fmt.Fprintf(&faults, "  - %s\n", f.text)
			}
		}
	}
	var user strings.Builder
	joined := strings.Join(texts, "\n")
	if people := t.people(speakers, joined); people != "" {
		user.WriteString("Characters:\n" + people + "\n")
	}
	if terms := t.terms(scene.String(), false); len(terms) > 0 {
		user.WriteString("Glossary:\n")
		for _, e := range terms {
			fmt.Fprintf(&user, "- %s → %s\n", e.Source, e.Target)
		}
		user.WriteString("\n")
	}
	similar := t.memory.Similar(texts, 12+len(shown))
	n := 0
	for _, r := range similar {
		if !b.ui && (shown[r.EN] || r.Who == "#ui") {
			continue
		}
		if n == 0 {
			user.WriteString("Similar lines translated before:\n")
		}
		fmt.Fprintf(&user, "- (%s) %s → %s\n", t.speaker(r.Who), flat(r.EN), flat(r.RU))
		if n++; n == 12 {
			break
		}
	}
	if n > 0 {
		user.WriteString("\n")
	}
	user.WriteString("Scene. " + scene.String())
	if faults.Len() > 0 {
		user.WriteString("\nYour earlier translation of these lines has problems. Translate them again without them:\n" + faults.String())
	}
	prompt := scenePrompt
	if b.ui {
		prompt = uiPrompt
	}
	var ans map[string]struct{ EN, RU string }
	if err := t.ask(ctx, prompt, user.String(), object(props), &ans); err != nil {
		return nil, err
	}
	out := map[*unit]string{}
	slid := 0
	for u, n := range number {
		a, ok := ans[n]
		if !ok {
			continue
		}
		if !begins(u.en, a.EN) {
			slid++
			continue
		}
		out[u] = t.unnamed(u, a.RU)
	}
	if slid > 0 {
		t.logf("  %s: %d answers were for another line, asking again", ask[0].where, slid)
	}
	return out, nil
}

// begins tells whether the model, asked to repeat the first words of a line,
// repeated those of en. If not, its translation belongs to another line.
func begins(en, echo string) bool {
	if strings.HasPrefix(echo, "(") && !strings.HasPrefix(en, "(") {
		_, echo, _ = strings.Cut(echo, ")")
	}
	a, b := letters(plain(en)), letters(plain(echo))
	if a == "" {
		return true
	}
	n := min(len(a), len(b), 12)
	return n >= min(len(a), 3) && a[:n] == b[:n]
}

// letters is s without anything but letters and digits, a drawn out letter
// written once: no model counts the letters of a moan.
func letters(s string) string {
	var b strings.Builder
	last := rune(0)
	for _, r := range strings.ToLower(s) {
		if r == last {
			continue
		}
		if last = r; r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// unnamed drops the speaker's name a model may put before what they say.
func (t *job) unnamed(u *unit, ru string) string {
	if strings.HasPrefix(ru, "(") && !strings.HasPrefix(strings.TrimSpace(plain(u.en)), "(") {
		if _, rest, ok := strings.Cut(ru, ") "); ok {
			ru = rest
		}
	}
	// A speaker named by a variable is put there as the variable itself.
	if name := t.cast[u.who].EN; strings.HasPrefix(name, "[") && !strings.Contains(u.en, name) {
		ru = strings.TrimLeft(strings.TrimPrefix(ru, name), ": ")
	}
	i := strings.Index(ru, ": ")
	if i < 0 || strings.Contains(u.en, ":") {
		return ru
	}
	head := strings.Trim(ru[:i], " «»\"()")
	p := t.cast[u.who]
	for _, name := range []string{p.EN, p.RU, u.who, "narrator", "рассказчик"} {
		if name != "" && strings.EqualFold(head, name) {
			return ru[i+2:]
		}
	}
	return ru
}

// near tells whether line i is close enough to a line asked for to be shown.
func near(b batch, number map[*unit]string, i int) bool {
	for k := max(0, i-contextAfter); k <= min(len(b.all)-1, i+contextBefore); k++ {
		if _, ok := number[&b.all[k]]; ok {
			return true
		}
	}
	return false
}

func flat(s string) string { return strings.ReplaceAll(s, "\n", `\n`) }

func (t *job) speaker(who string) string {
	switch {
	case who == "":
		return "narrator"
	case strings.HasPrefix(who, "#"):
		return who[1:]
	}
	if p, ok := t.cast[who]; ok && p.EN != "" {
		return p.EN
	}
	return who
}

// people describes those who speak in the scene or are named in its lines.
func (t *job) people(speakers map[string]bool, text string) string {
	var ids []string
	for id, p := range t.cast {
		if speakers[id] || (len(p.EN) > 2 && strings.Contains(text, p.EN)) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var b strings.Builder
	for _, id := range ids {
		p := t.cast[id]
		fmt.Fprintf(&b, "- %s → %s, %s", p.EN, p.RU, p.Gender)
		if p.Note != "" {
			b.WriteString(", " + p.Note)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// everyday are names that are ordinary words too: at the start of a sentence
// they may be either.
var everyday = regexp.MustCompile(`^(?:Will|May|Mark|Grace|Rose|Hope|Faith|Joy|Art|Bill|Summer|Dawn|Chance|Angel|Kitty|Orc|Coworker)$`)

// terms are the glossary entries that text names, capital letters and all; a
// strict search leaves out words that may be no name at all.
func (t *job) terms(text string, strict bool) []glossary.Entry {
	text = plain(text)
	var out []glossary.Entry
	for _, e := range t.glossary.Find(text) {
		if !strings.Contains(text, e.Source) || (strict && everyday.MatchString(e.Source)) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (t *job) ask(ctx context.Context, system, user string, schema map[string]any, out any) error {
	// A model caught in a loop is cut off here; no honest answer is so long.
	ctx = llm.WithLimits(ctx, llm.Limits{MaxTokens: 5000})
	_, err := t.Model.JSON(ctx, system, user, schema, out)
	return err
}

func (t *job) logf(format string, args ...any) {
	if t.Log != nil {
		t.Log(format, args...)
	}
}

var str = map[string]any{"type": "string"}

func object(props map[string]any) map[string]any {
	need := make([]string, 0, len(props))
	for k := range props {
		need = append(need, k)
	}
	sort.Strings(need)
	return map[string]any{"type": "object", "properties": props, "required": need, "additionalProperties": false}
}

func mustJSON(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", " ")
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return strings.TrimRight(b.String(), "\n")
}

func cyrillic(s string) bool {
	for _, r := range s {
		if r >= 'А' && r <= 'я' || r == 'ё' || r == 'Ё' {
			return true
		}
	}
	return false
}
