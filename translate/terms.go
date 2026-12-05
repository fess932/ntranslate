package translate

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

//go:embed prompts/terms.txt
var termsPrompt string

// MaxCandidates caps how many new names one chapter can add to the glossary.
const MaxCandidates = 40

type termsAnswer struct {
	Terms []struct {
		EN   string `json:"en"`
		RU   string `json:"ru"`
		Kind string `json:"kind"`
	} `json:"terms"`
}

var termsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"terms": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"en":   map[string]any{"type": "string"},
				"ru":   map[string]any{"type": "string"},
				"kind": map[string]any{"type": "string"},
			},
			"required": []string{"en", "ru", "kind"},
		}},
	},
	"required": []string{"terms"},
}

// Terms finds the names and terms of a chapter that the glossary does not have
// yet, has the model settle their Russian forms, and adds them to g, so the
// chapter and every later one use the same forms. It returns what it added.
func (t *Translator) Terms(ctx context.Context, paragraphs []string, g *glossary.Glossary) ([]glossary.Entry, error) {
	cands := g.Candidates(paragraphs, MaxCandidates)
	if len(cands) == 0 {
		return nil, nil
	}
	want := map[string]string{}
	words := map[string]bool{}
	for _, c := range cands {
		want[strings.ToLower(c.Text)] = c.Text
		for _, w := range strings.Fields(strings.ToLower(c.Text)) {
			words[strings.TrimSuffix(w, ".")] = true
		}
	}
	var related []glossary.Entry
	for _, e := range g.Entries {
		for _, w := range strings.Fields(strings.ToLower(e.Source)) {
			if words[strings.TrimSuffix(w, ".")] {
				related = append(related, e)
				break
			}
		}
	}
	user := glossaryBlock(related) + "Candidates:\n" + mustJSON(cands)
	t.Report(Step{Stage: StageTerms, Candidates: len(cands)})

	var ans termsAnswer
	var err error
	for attempt := 1; attempt <= 2; attempt++ {
		var u llm.Usage
		u, err = t.Model.JSON(ctx, termsPrompt, user, termsSchema, &ans)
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
		src, ok := want[strings.ToLower(strings.TrimSpace(a.EN))]
		ru := strings.TrimSpace(a.RU)
		if !ok || ru == "" || hasLatinOnly(ru) {
			continue
		}
		delete(want, strings.ToLower(src))
		e := glossary.Entry{Source: src, Target: ru, Kind: a.Kind}
		g.Entries = append(g.Entries, e)
		added = append(added, e)
	}
	for _, e := range added {
		t.logf("glossary: %s → %s (%s)", e.Source, e.Target, e.Kind)
	}
	return added, nil
}

func hasLatinOnly(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return false
		}
	}
	return true
}
