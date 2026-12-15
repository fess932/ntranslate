// Package glossary keeps the names and terms of one book translated the same
// way in every chapter.
package glossary

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Entry is one surface form and how it is translated. Aliases of the same
// character ("Felix", "Felix Ariel", "Mr. Ariel") are separate entries that
// share a Group, so the prompt can say they are one person.
type Entry struct {
	Source string `json:"en"`
	Target string `json:"ru"`
	Kind   string `json:"kind,omitempty"`
	Group  string `json:"group,omitempty"`
	Note   string `json:"note,omitempty"`
	// Stems are what must appear in the translation whatever the case ending;
	// derived from Target when empty.
	Stems []string `json:"stems,omitempty"`
	// Locked entries were chosen by a person; automatic passes leave them alone.
	Locked bool `json:"locked,omitempty"`
	// Checked entries have had the model's second look once and are not
	// offered to it again, so a settled form does not drift.
	Checked bool `json:"checked,omitempty"`
}

// Glossary is the set of entries of one book.
type Glossary struct {
	Entries []Entry `json:"entries"`
}

// Load reads a glossary file; a missing file is an empty glossary.
func Load(path string) (*Glossary, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Glossary{}, nil
	}
	if err != nil {
		return nil, err
	}
	var g Glossary
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// Save writes the glossary sorted by source form.
func (g *Glossary) Save(path string) error {
	sort.SliceStable(g.Entries, func(i, j int) bool {
		return strings.ToLower(g.Entries[i].Source) < strings.ToLower(g.Entries[j].Source)
	})
	raw, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Find returns the entries whose source form occurs in text as whole words,
// ignoring case. A longer form wins over a shorter one it contains, so
// "Felix Ariel" does not also report "Felix" for the same words.
func (g *Glossary) Find(text string) []Entry {
	lower := strings.ToLower(text)
	order := make([]int, len(g.Entries))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return len(g.Entries[order[a]].Source) > len(g.Entries[order[b]].Source)
	})
	taken := make([]bool, len(lower))
	var found []Entry
	for _, i := range order {
		e := g.Entries[i]
		needle := strings.ToLower(e.Source)
		if needle == "" {
			continue
		}
		hit := false
		for from := 0; ; {
			k := strings.Index(lower[from:], needle)
			if k < 0 {
				break
			}
			start, end := from+k, from+k+len(needle)
			from = start + 1
			if !wordEdge(lower, start, end) || anyTaken(taken, start, end) {
				continue
			}
			for j := start; j < end; j++ {
				taken[j] = true
			}
			hit = true
		}
		if hit {
			found = append(found, e)
		}
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].Source < found[b].Source })
	return found
}

func wordEdge(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWordRune(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if isWordRune(r) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func anyTaken(taken []bool, start, end int) bool {
	for j := start; j < end; j++ {
		if taken[j] {
			return true
		}
	}
	return false
}

// Collisions are entries for different things that translate to the same
// Russian: "Liberty" and "Freedom" both «Свобода». Entries sharing a Group
// are one name and do not count. Each collision lists its entries.
func (g *Glossary) Collisions() [][]Entry {
	byTarget := map[string][]Entry{}
	var order []string
	for _, e := range g.Entries {
		k := strings.Join(e.StemsOf(), " ")
		if k == "" {
			continue
		}
		if _, ok := byTarget[k]; !ok {
			order = append(order, k)
		}
		byTarget[k] = append(byTarget[k], e)
	}
	var out [][]Entry
	for _, k := range order {
		es := byTarget[k]
		sources, groups := map[string]bool{}, map[string]bool{}
		for _, e := range es {
			sources[strings.ToLower(e.Source)] = true
			groups[e.Group] = true
		}
		if len(sources) > 1 && (len(groups) > 1 || groups[""]) {
			out = append(out, es)
		}
	}
	return out
}

// StemsOf is what a translation must contain for the entry to count as used:
// each word of the target with its ending cut off, so every grammatical case
// matches. Феликс → феликс, Серафина → серафин, Эшфорд → эшфорд.
func (e Entry) StemsOf() []string {
	if len(e.Stems) > 0 {
		out := make([]string, len(e.Stems))
		for i, s := range e.Stems {
			out[i] = strings.ToLower(s)
		}
		return out
	}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(e.Target), func(r rune) bool { return !isWordRune(r) }) {
		out = append(out, stem(w))
	}
	return out
}

const endings = "аяоеёыиуюйьъ"

func stem(word string) string {
	r := []rune(word)
	for len(r) > 3 && strings.ContainsRune(endings, r[len(r)-1]) {
		r = r[:len(r)-1]
	}
	return string(r)
}
