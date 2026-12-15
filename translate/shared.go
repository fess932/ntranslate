package translate

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
)

//go:embed prompts/shared.txt
var sharedPrompt string

// MinBooks is how many books' glossaries must translate a word the same way
// before it is offered to the shared glossary.
const MinBooks = 3

// MaxShared caps how many candidates one look at the shared glossary sends.
const MaxShared = 20

type sharedItem struct {
	EN      string   `json:"en"`
	RU      string   `json:"ru"`
	InBooks []string `json:"in_books"`
}

type sharedAnswer struct {
	Terms []struct {
		EN     string `json:"en"`
		Shared bool   `json:"shared"`
		About  string `json:"about"`
	} `json:"terms"`
}

var sharedSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"terms": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"en":     map[string]any{"type": "string"},
				"shared": map[string]any{"type": "boolean"},
				"about":  map[string]any{"type": "string"},
			},
			"required": []string{"en", "shared", "about"},
		}},
	},
	"required": []string{"terms"},
}

// Promote offers the shared glossary the words that at least MinBooks of the
// books' own glossaries translate the same way and that are not names. The
// model takes the ones that mean the same in every book; the rest are
// remembered as rejected. It reports whether shared changed.
func (t *Translator) Promote(ctx context.Context, books []*glossary.Glossary, shared *glossary.Glossary) (bool, error) {
	known := map[string]bool{}
	for _, e := range shared.Entries {
		known[strings.ToLower(e.Source)] = true
	}
	for _, r := range shared.Rejected {
		known[strings.ToLower(r)] = true
	}
	type seen struct {
		source, target, kind string
		abouts               []string
	}
	agree := map[string]*seen{}
	for _, g := range books {
		inBook := map[string]bool{}
		for _, e := range g.Entries {
			key := strings.ToLower(e.Source) + "\x00" + strings.ToLower(e.Target)
			if e.Shared || e.IsName() || known[strings.ToLower(e.Source)] || inBook[key] {
				continue
			}
			inBook[key] = true
			s := agree[key]
			if s == nil {
				s = &seen{source: e.Source, target: e.Target, kind: e.Kind}
				agree[key] = s
			}
			about := e.About
			if about == "" {
				about = e.Kind
			}
			s.abouts = append(s.abouts, about)
		}
	}
	var items []sharedItem
	kinds := map[string]string{}
	for _, s := range agree {
		if len(s.abouts) >= MinBooks {
			items = append(items, sharedItem{s.source, s.target, s.abouts})
			kinds[strings.ToLower(s.source)] = s.kind
		}
	}
	if len(items) == 0 {
		return false, nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].EN < items[j].EN })
	if len(items) > MaxShared {
		items = items[:MaxShared]
	}
	var ans sharedAnswer
	u, err := t.Model.JSON(ctx, sharedPrompt, "Candidates:\n"+mustJSON(items), sharedSchema, &ans)
	t.add(&Result{}, u)
	if errors.Is(err, llm.ErrUnavailable) || ctx.Err() != nil {
		return false, err
	}
	if err != nil {
		t.logf("shared glossary skipped: %v", err)
		return false, nil
	}
	taken := map[string]string{}
	for _, a := range ans.Terms {
		if about := strings.TrimSpace(a.About); a.Shared && about != "" {
			taken[strings.ToLower(strings.TrimSpace(a.EN))] = about
		}
	}
	for _, it := range items {
		about, ok := taken[strings.ToLower(it.EN)]
		if !ok {
			shared.Rejected = append(shared.Rejected, it.EN)
			t.logf("shared glossary: left out %s → %s", it.EN, it.RU)
			continue
		}
		shared.Entries = append(shared.Entries, glossary.Entry{Source: it.EN, Target: it.RU, Kind: kinds[strings.ToLower(it.EN)], About: about, Checked: true})
		t.logf("shared glossary: %s → %s — %s", it.EN, it.RU, about)
	}
	slices.Sort(shared.Rejected)
	return true, nil
}
