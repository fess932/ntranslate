package translate

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

//go:embed prompts/terms.txt
var termsPrompt string

// MaxCandidates caps how many new names one chapter can add to the glossary.
const MaxCandidates = 40

type termsAnswer struct {
	Terms []struct {
		EN     string `json:"en"`
		RU     string `json:"ru"`
		Kind   string `json:"kind"`
		Gender string `json:"gender"`
		About  string `json:"about"`
	} `json:"terms"`
}

var termsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"terms": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"en":     map[string]any{"type": "string"},
				"ru":     map[string]any{"type": "string"},
				"kind":   map[string]any{"type": "string"},
				"gender": map[string]any{"type": "string"},
				"about":  map[string]any{"type": "string"},
			},
			"required": []string{"en", "ru", "kind"},
		}},
	},
	"required": []string{"terms"},
}

// Terms finds the names and terms of a chapter that the glossary does not have
// yet, has the model settle their Russian forms and adds them to g, so the
// chapter and every later one use the same forms. Then the model takes a second
// look at the entries the chapter uses that nobody has checked yet, the new
// ones first, and fixes or drops the bad ones. It reports whether g changed.
func (t *Translator) Terms(ctx context.Context, paragraphs []string, g *glossary.Glossary) (bool, error) {
	dropped := t.dropOrdinary(paragraphs, g)
	added, err := t.newTerms(ctx, paragraphs, g)
	if err != nil {
		return dropped, err
	}
	checked, err := t.checkTerms(ctx, paragraphs, g, added)
	if err != nil {
		return dropped || len(added) > 0 || checked, err
	}
	described, err := t.describe(ctx, paragraphs, g)
	return dropped || len(added) > 0 || checked || described, err
}

func (t *Translator) dropOrdinary(paragraphs []string, g *glossary.Glossary) bool {
	kept := g.Entries[:0]
	dropped := false
	for _, e := range g.Entries {
		if !e.Locked && !e.IsName() && usedLowercase(e.Source, paragraphs) {
			t.logf("glossary: dropped %s → %s (%s): the chapter writes it in lowercase, an ordinary word", e.Source, e.Target, e.Kind)
			dropped = true
			continue
		}
		kept = append(kept, e)
	}
	g.Entries = kept
	return dropped
}

func (t *Translator) newTerms(ctx context.Context, paragraphs []string, g *glossary.Glossary) ([]glossary.Entry, error) {
	text := strings.Join(paragraphs, "\n")
	system, user := termsPrompt, ""
	var accept func(string) (string, bool)
	if glossary.Chinese(text) {
		system, accept = termsZhPrompt, inChapter(text, g)
		user = glossaryBlock(g.Find(text)) + "Chapter:\n" + text
		t.Report(Step{Stage: StageTerms})
	} else {
		cands := g.Candidates(paragraphs, MaxCandidates)
		if len(cands) == 0 {
			return nil, nil
		}
		want := map[string]string{}
		accept = func(s string) (string, bool) {
			src, ok := want[strings.ToLower(s)]
			delete(want, strings.ToLower(s))
			return src, ok
		}
		texts := make([]string, len(cands))
		for i, c := range cands {
			want[strings.ToLower(c.Text)] = c.Text
			texts[i] = c.Text
		}
		user = glossaryBlock(related(g, texts, nil)) + "Candidates:\n" + mustJSON(cands)
		t.Report(Step{Stage: StageTerms, Candidates: len(cands)})
	}

	var ans termsAnswer
	var err error
	for attempt := 1; attempt <= 2; attempt++ {
		var u llm.Usage
		u, err = t.Model.JSON(ctx, system, user, termsSchema, &ans)
		t.add(&Result{}, u)
		if err == nil || errors.Is(err, llm.ErrUnavailable) || ctx.Err() != nil {
			break
		}
		t.logf("terms attempt %d: %v", attempt, err)
	}
	if err != nil {
		return nil, fmt.Errorf("terms: %w", err)
	}
	var added []glossary.Entry
	for _, a := range ans.Terms {
		ru := strings.TrimSpace(a.RU)
		if ru == "" || hasLatinOnly(ru) {
			continue
		}
		src, ok := accept(strings.TrimSpace(a.EN))
		if !ok {
			continue
		}
		e := glossary.Entry{Source: src, Target: ru, Kind: a.Kind, About: strings.TrimSpace(a.About)}
		if g := strings.ToLower(strings.TrimSpace(a.Gender)); a.Kind == "person" && (g == "male" || g == "female") {
			e.Note = g
		}
		if !e.IsName() && usedLowercase(src, paragraphs) {
			t.logf("glossary: left out %s → %s (%s): the chapter also writes it in lowercase, an ordinary word", e.Source, e.Target, e.Kind)
			continue
		}
		g.Entries = append(g.Entries, e)
		added = append(added, e)
	}
	for _, e := range added {
		t.logf("glossary: %s → %s (%s)", e.Source, e.Target, e.Kind)
	}
	return added, nil
}

// inChapter accepts, once each, what the model found in a Chinese chapter: a
// form of two characters or more that the chapter has and the glossary lacks,
// at most MaxCandidates of them.
func inChapter(text string, g *glossary.Glossary) func(string) (string, bool) {
	seen := map[string]bool{}
	for _, e := range g.Entries {
		seen[e.Source] = true
	}
	taken := 0
	return func(s string) (string, bool) {
		if taken == MaxCandidates || seen[s] || utf8.RuneCountInString(s) < 2 || !strings.Contains(text, s) {
			return "", false
		}
		seen[s] = true
		taken++
		return s, true
	}
}

func usedLowercase(word string, paragraphs []string) bool {
	if strings.ContainsAny(word, " ") {
		return false
	}
	lower := strings.ToLower(word)
	if lower == word {
		return false
	}
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(lower) + `\b`)
	for _, p := range paragraphs {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

func hasLatinOnly(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return false
		}
	}
	return true
}

// MaxChecked caps how many entries one chapter sends for a second look, so the
// check stays a short request next to the translation itself.
const MaxChecked = 40

//go:embed prompts/check.txt
var checkPrompt string

type checkItem struct {
	EN      string `json:"en"`
	RU      string `json:"ru"`
	Kind    string `json:"kind"`
	Example string `json:"example"`
}

type checkAnswer struct {
	Problems []struct {
		EN     string `json:"en"`
		Action string `json:"action"`
		RU     string `json:"ru"`
		Why    string `json:"why"`
	} `json:"problems"`
}

var checkSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"problems": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"en":     map[string]any{"type": "string"},
				"action": map[string]any{"type": "string", "enum": []string{"fix", "drop"}},
				"ru":     map[string]any{"type": "string"},
				"why":    map[string]any{"type": "string"},
			},
			"required": []string{"en", "action", "ru", "why"},
		}},
	},
	"required": []string{"problems"},
}

// checkTerms has the model look once more at the unchecked entries the chapter
// uses. The model names only what is wrong, so the answer stays short; every
// entry it was shown counts as checked afterwards. A failed check costs
// nothing but the time: the entries wait for the next chapter that uses them.
func (t *Translator) checkTerms(ctx context.Context, paragraphs []string, g *glossary.Glossary, added []glossary.Entry) (bool, error) {
	fresh := map[string]bool{}
	for _, e := range added {
		fresh[strings.ToLower(e.Source)] = true
	}
	var due []glossary.Entry
	for _, e := range g.Find(strings.Join(paragraphs, "\n")) {
		if !e.Checked && !e.Locked {
			due = append(due, e)
		}
	}
	sort.SliceStable(due, func(i, j int) bool {
		return fresh[strings.ToLower(due[i].Source)] && !fresh[strings.ToLower(due[j].Source)]
	})
	if len(due) > MaxChecked {
		due = due[:MaxChecked]
	}
	return t.checkEntries(ctx, due, paragraphs, g)
}

// CheckGlossary gives every unchecked entry its second look, MaxChecked at a
// time, for a glossary built before entries were checked. It says how many
// entries were looked at.
func (t *Translator) CheckGlossary(ctx context.Context, g *glossary.Glossary) (int, error) {
	looked := 0
	for {
		var due []glossary.Entry
		for _, e := range g.Entries {
			if !e.Checked && !e.Locked {
				due = append(due, e)
			}
			if len(due) == MaxChecked {
				break
			}
		}
		if len(due) == 0 {
			return looked, nil
		}
		checked, err := t.checkEntries(ctx, due, nil, g)
		if err != nil {
			return looked, err
		}
		if !checked {
			return looked, fmt.Errorf("glossary check: the model gave no usable answer for %q and the entries after it", due[0].Source)
		}
		looked += len(due)
	}
}

func (t *Translator) checkEntries(ctx context.Context, due []glossary.Entry, paragraphs []string, g *glossary.Glossary) (bool, error) {
	if len(due) == 0 {
		return false, nil
	}
	items := make([]checkItem, len(due))
	texts := make([]string, len(due))
	shown := map[string]bool{}
	for i, e := range due {
		items[i] = checkItem{e.Source, e.Target, e.Kind, glossary.Example(paragraphs, e.Source)}
		texts[i] = e.Source
		shown[strings.ToLower(e.Source)] = true
	}
	user := glossaryBlock(related(g, texts, shown)) + "Entries to check:\n" + mustJSON(items)

	var ans checkAnswer
	u, err := t.Model.JSON(ctx, prompt(checkPrompt, strings.Join(texts, "\n")), user, checkSchema, &ans)
	t.add(&Result{}, u)
	if errors.Is(err, llm.ErrUnavailable) || ctx.Err() != nil {
		return false, err
	}
	if err != nil {
		t.logf("glossary check skipped: %v", err)
		return false, nil
	}
	verdict := map[string]int{}
	for i, p := range ans.Problems {
		verdict[strings.ToLower(strings.TrimSpace(p.EN))] = i
	}
	kept := g.Entries[:0]
	for _, e := range g.Entries {
		key := strings.ToLower(e.Source)
		if !shown[key] {
			kept = append(kept, e)
			continue
		}
		e.Checked = true
		if i, ok := verdict[key]; ok {
			p := ans.Problems[i]
			ru := strings.TrimSpace(p.RU)
			switch {
			case p.Action == "drop":
				t.logf("glossary: dropped %s → %s: %s", e.Source, e.Target, p.Why)
				continue
			case p.Action == "fix" && ru != "" && ru != e.Target && !hasLatinOnly(ru):
				t.logf("glossary: %s → %s, was %s: %s", e.Source, ru, e.Target, p.Why)
				e.Target, e.Stems = ru, nil
			}
		}
		kept = append(kept, e)
	}
	g.Entries = kept
	return true, nil
}

// related is the part of the glossary that shares a word with texts, leaving
// out the entries in skip, so the model sees how those words were translated
// before.
func related(g *glossary.Glossary, texts []string, skip map[string]bool) []glossary.Entry {
	words := map[string]bool{}
	for _, s := range texts {
		for _, w := range strings.Fields(strings.ToLower(s)) {
			words[strings.TrimSuffix(w, ".")] = true
		}
	}
	var out []glossary.Entry
	for _, e := range g.Entries {
		if skip[strings.ToLower(e.Source)] {
			continue
		}
		for _, w := range strings.Fields(strings.ToLower(e.Source)) {
			if words[strings.TrimSuffix(w, ".")] {
				out = append(out, e)
				break
			}
		}
	}
	return out
}
