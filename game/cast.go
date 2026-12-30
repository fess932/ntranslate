package game

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fess932/ntranslate/glossary"
)

//go:embed prompts/cast.txt
var castPrompt string

//go:embed prompts/terms.txt
var termsPrompt string

// Person is a speaker: how they are called and how they speak.
type Person struct {
	EN     string `json:"en"`
	RU     string `json:"ru"`
	Gender string `json:"gender"`
	Note   string `json:"note,omitempty"`
	// Locked people were set by hand; the program leaves them alone.
	Locked bool `json:"locked,omitempty"`
}

// Cast is the speakers by the variable the script knows them by. The entry
// with an empty key is the narrator, for games told by one of the characters.
type Cast map[string]Person

func loadCast(path string) (Cast, error) {
	c := Cast{}
	err := readJSON(path, &c)
	if os.IsNotExist(err) {
		return c, nil
	}
	return c, err
}

// teller is who says a line. A story told by several characters in turn has an
// entry with a pattern for the files each of them tells, such as "@02_*".
func (c Cast) teller(u unit) string {
	if u.who != "" {
		return u.who
	}
	file, _, _ := strings.Cut(u.where, ":")
	for id := range c {
		if ok, _ := path.Match(strings.TrimPrefix(id, "@"), file); ok && strings.HasPrefix(id, "@") {
			return id
		}
	}
	return ""
}

// name gives the names shown over the lines as the cast has them: asked for a
// bare name, the model may answer with a line that its owner could say.
func (c Cast) name(ui []unit) {
	ru := map[string]string{}
	for _, p := range c {
		if old, ok := ru[p.EN]; ok && old != p.RU {
			p.RU = ""
		}
		ru[p.EN] = p.RU
	}
	for i := range ui {
		if ui[i].who == "#name" && ru[ui[i].en] != "" {
			ui[i].ru = ru[ui[i].en]
		}
	}
}

type castEntry struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Known string   `json:"russian_name_in_use,omitempty"`
	Lines []string `json:"lines"`
}

// fillCast describes the speakers that have work to do and no entry yet.
func (t *job) fillCast(ctx context.Context, known map[string]string) error {
	lines := map[string][]string{}
	name := map[string]string{}
	for _, f := range t.game.Files {
		for _, it := range f.Items {
			for _, l := range spokenOf(it) {
				if l.who == "" || l.who == "extend" || l.who[0] == '#' {
					continue
				}
				name[l.who] = l.name
				if n := len(strings.Fields(l.text)); n >= 4 && n < 40 {
					lines[l.who] = append(lines[l.who], l.text)
				}
			}
		}
	}
	for who, n := range name {
		if n == "" {
			name[who] = strings.Trim(who, `"'`)
		}
	}
	var ask []castEntry
	for who, n := range name {
		if _, ok := t.cast[who]; ok {
			continue
		}
		e := castEntry{ID: who, Name: n, Known: known[who]}
		ls := lines[who]
		for i := 0; i < len(ls); i += max(1, len(ls)/8) {
			e.Lines = append(e.Lines, ls[i])
		}
		ask = append(ask, e)
	}
	sort.Slice(ask, func(i, j int) bool { return ask[i].ID < ask[j].ID })
	for len(ask) > 0 {
		some := ask[:min(8, len(ask))]
		ask = ask[len(some):]
		var ans struct {
			Cast []struct {
				ID     string `json:"id"`
				RU     string `json:"ru"`
				Gender string `json:"gender"`
				Note   string `json:"note"`
			} `json:"cast"`
		}
		schema := object(map[string]any{"cast": map[string]any{"type": "array", "minItems": len(some), "maxItems": len(some),
			"items": object(map[string]any{
				"id": str, "ru": str, "note": str,
				"gender": map[string]any{"type": "string", "enum": []string{"male", "female", "unknown"}},
			})}})
		if err := t.ask(ctx, castPrompt, mustJSON(some), schema, &ans); err != nil {
			return fmt.Errorf("cast: %w", err)
		}
		got := map[string]Person{}
		for _, a := range ans.Cast {
			got[a.ID] = Person{RU: strings.TrimSpace(a.RU), Gender: a.Gender, Note: a.Note}
		}
		for _, e := range some {
			p := got[e.ID]
			p.EN = e.Name
			if e.Known != "" {
				p.RU = e.Known
			}
			if strings.Contains(e.Name, "[") || p.RU == "" {
				p.RU = e.Name
			}
			t.cast[e.ID] = p
			t.logf("  %s → %s (%s)", p.EN, p.RU, p.Gender)
		}
	}
	return writeWhole(filepath.Join(t.work, "cast.json"), []byte(mustJSON(t.cast)+"\n"))
}

// fillGlossary settles the Russian forms of names in the lines to translate.
func (t *job) fillGlossary(ctx context.Context, lines []string) error {
	path := filepath.Join(t.work, "glossary.json")
	have := map[string]bool{}
	for _, e := range t.glossary.Entries {
		have[strings.ToLower(e.Source)] = true
	}
	for id, p := range t.cast {
		if id != "" && id[0] != '@' && !strings.ContainsAny(p.EN, "[?") && sayable(p.RU) && !have[strings.ToLower(p.EN)] {
			have[strings.ToLower(p.EN)] = true
			t.glossary.Entries = append(t.glossary.Entries, glossary.Entry{Source: p.EN, Target: p.RU, Kind: "person"})
		}
	}
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = plain(l)
	}
	cands := t.glossary.Candidates(texts, 160)
	type candidate struct {
		EN      string   `json:"en"`
		Example string   `json:"example"`
		Seen    []string `json:"translated_lines,omitempty"`
	}
	for len(cands) > 0 {
		some := cands[:min(30, len(cands))]
		cands = cands[len(some):]
		in := make([]candidate, len(some))
		want := map[string]bool{}
		for i, c := range some {
			in[i] = candidate{EN: c.Text, Example: c.Example}
			want[c.Text] = true
			for _, r := range t.memory.With(c.Text, 3) {
				in[i].Seen = append(in[i].Seen, r.EN+" → "+r.RU)
			}
		}
		var ans struct {
			Terms []struct{ EN, RU, Kind string } `json:"terms"`
		}
		schema := object(map[string]any{"terms": map[string]any{"type": "array", "maxItems": len(some),
			"items": object(map[string]any{"en": str, "ru": str, "kind": str})}})
		if err := t.ask(ctx, termsPrompt, mustJSON(in), schema, &ans); err != nil {
			t.logf("  names skipped: %v", err)
			continue
		}
		for _, a := range ans.Terms {
			ru := strings.TrimSpace(a.RU)
			if !want[a.EN] || ru == "" || have[strings.ToLower(a.EN)] {
				continue
			}
			have[strings.ToLower(a.EN)] = true
			t.glossary.Entries = append(t.glossary.Entries, glossary.Entry{Source: a.EN, Target: ru, Kind: a.Kind})
			t.logf("  %s → %s", a.EN, ru)
		}
	}
	return t.glossary.Save(path)
}
