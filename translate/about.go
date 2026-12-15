package translate

import (
	"context"
	_ "embed"
	"errors"
	"strings"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

//go:embed prompts/about.txt
var aboutPrompt string

// MaxDescribed caps how many entries one chapter sends for a note, so a
// glossary built before entries had notes gets them a few at a time.
const MaxDescribed = 20

type aboutItem struct {
	EN      string `json:"en"`
	RU      string `json:"ru"`
	Kind    string `json:"kind"`
	Example string `json:"example"`
}

type aboutAnswer struct {
	Notes []struct {
		EN    string `json:"en"`
		About string `json:"about"`
	} `json:"notes"`
}

var aboutSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"notes": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"en":    map[string]any{"type": "string"},
				"about": map[string]any{"type": "string"},
			},
			"required": []string{"en", "about"},
		}},
	},
	"required": []string{"notes"},
}

// describe has the model write what each entry the chapter uses is in the
// story, for the entries that have no note yet. A failed answer costs only
// the time: the entries wait for the next chapter that uses them.
func (t *Translator) describe(ctx context.Context, paragraphs []string, g *glossary.Glossary) (bool, error) {
	var items []aboutItem
	for _, e := range g.Find(strings.Join(paragraphs, "\n")) {
		if e.About == "" && len(items) < MaxDescribed {
			items = append(items, aboutItem{e.Source, e.Target, e.Kind, glossary.Example(paragraphs, e.Source)})
		}
	}
	if len(items) == 0 {
		return false, nil
	}
	var ans aboutAnswer
	u, err := t.Model.JSON(ctx, prompt(aboutPrompt, strings.Join(paragraphs, "\n")), "Entries:\n"+mustJSON(items), aboutSchema, &ans)
	t.add(&Result{}, u)
	if errors.Is(err, llm.ErrUnavailable) || ctx.Err() != nil {
		return false, err
	}
	if err != nil {
		t.logf("glossary notes skipped: %v", err)
		return false, nil
	}
	notes := map[string]string{}
	for _, n := range ans.Notes {
		if a := strings.TrimSpace(n.About); a != "" {
			notes[strings.ToLower(strings.TrimSpace(n.EN))] = a
		}
	}
	changed := false
	for i, e := range g.Entries {
		if a, ok := notes[strings.ToLower(e.Source)]; ok && e.About == "" {
			g.Entries[i].About = a
			changed = true
		}
	}
	t.logf("glossary: %d notes written for %d entries", len(notes), len(items))
	return changed, nil
}
