// Package glossary keeps the names and terms of one book translated the same
// way in every chapter.
package glossary

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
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
	// About says what the entry is in the story, in a few words, so the
	// translator can tell it from the same word in another sense.
	About string `json:"about,omitempty"`
	// Stems are what must appear in the translation whatever the case ending;
	// derived from Target when empty.
	Stems []string `json:"stems,omitempty"`
	// Locked entries were chosen by a person; automatic passes leave them alone.
	Locked bool `json:"locked,omitempty"`
	// Checked entries have had the model's second look once and are not
	// offered to it again, so a settled form does not drift.
	Checked bool `json:"checked,omitempty"`
	// Shared entries come from the glossary common to every book and are
	// never saved into a book's own.
	Shared bool `json:"-"`
}

// Glossary is the set of entries of one book.
type Glossary struct {
	Entries []Entry `json:"entries"`
	// Rejected lists, in the shared glossary, the words the model found to
	// mean different things in different books, so they are not asked again.
	Rejected []string `json:"rejected,omitempty"`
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

// Save writes the glossary sorted by source form, without shared entries.
func (g *Glossary) Save(path string) error {
	sort.SliceStable(g.Entries, func(i, j int) bool {
		return strings.ToLower(g.Entries[i].Source) < strings.ToLower(g.Entries[j].Source)
	})
	own := Glossary{Rejected: g.Rejected}
	for _, e := range g.Entries {
		if !e.Shared {
			own.Entries = append(own.Entries, e)
		}
	}
	raw, err := json.MarshalIndent(own, "", "  ")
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
// ignoring case, except that a single capitalised word matches only where it
// is written capitalised: "King" is a title, "king-size" is not. A longer
// form wins over a shorter one it contains, so "Felix Ariel" does not also
// report "Felix" for the same words.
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
			if !wordEdge(lower, start, end) || anyTaken(taken, start, end) || !e.caseFits(text, lower, start, end) {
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

// With returns the glossary with the shared entries added, each marked
// Shared, except where the glossary has its own entry for the same word: a
// book's own sense of a word wins over the common one.
func (g *Glossary) With(shared *Glossary) *Glossary {
	out := &Glossary{Entries: append([]Entry(nil), g.Entries...), Rejected: g.Rejected}
	own := map[string]bool{}
	for _, e := range g.Entries {
		own[strings.ToLower(e.Source)] = true
	}
	for _, e := range shared.Entries {
		if !own[strings.ToLower(e.Source)] {
			e.Shared = true
			out.Entries = append(out.Entries, e)
		}
	}
	return out
}

// Occurs reports whether the entry's source form occurs in text, by the same
// rule as Find.
func (e Entry) Occurs(text string) bool {
	lower := strings.ToLower(text)
	needle := strings.ToLower(e.Source)
	if needle == "" {
		return false
	}
	for from := 0; ; {
		k := strings.Index(lower[from:], needle)
		if k < 0 {
			return false
		}
		start, end := from+k, from+k+len(needle)
		if wordEdge(lower, start, end) && e.caseFits(text, lower, start, end) {
			return true
		}
		from = start + 1
	}
}

var names = map[string]bool{"": true, "person": true, "place": true, "organization": true, "organisation": true, "creature": true, "nickname": true}

// IsName reports whether the entry names someone or something: a person,
// place, organisation, creature or nickname. Its kind unknown, it counts as one.
func (e Entry) IsName() bool { return names[e.Kind] }

func (e Entry) caseFits(text, lower string, start, end int) bool {
	if e.IsName() || strings.ContainsAny(e.Source, " -") || len(text) != len(lower) {
		return true
	}
	first, _ := utf8.DecodeRuneInString(e.Source)
	if !unicode.IsUpper(first) {
		return true
	}
	return text[start:end] == e.Source
}

func wordEdge(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		first, _ := utf8.DecodeRuneInString(s[start:])
		if isWordRune(r) && !IsCJK(r) && !IsCJK(first) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		last, _ := utf8.DecodeLastRuneInString(s[:end])
		if isWordRune(r) && !IsCJK(r) && !IsCJK(last) {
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
		if len(sources) > 1 && (len(groups) > 1 || groups[""]) && hasUnrelated(sources) && oneFormForUnrelated(es) {
			out = append(out, es)
		}
	}
	return out
}

// hasUnrelated says whether two of the sources share no word, where a plural
// or a spelling a letter or two off (Chernobyl, Chornobyl) counts as shared:
// those are one thing, Liberty and Freedom are two.
func hasUnrelated(sources map[string]bool) bool {
	var list []string
	for s := range sources {
		list = append(list, s)
	}
	for i, a := range list {
		for _, b := range list[i+1:] {
			if !related(a, b) {
				return true
			}
		}
	}
	return false
}

func related(a, b string) bool {
	if strings.ContainsFunc(a+b, IsCJK) {
		return strings.Contains(a, b) || strings.Contains(b, a)
	}
	for _, x := range englishWords(a) {
		for _, y := range englishWords(b) {
			if x == y || (len(x) > 3 && len(y) > 3 && editDistance(x, y) <= 2) {
				return true
			}
		}
	}
	return false
}

func englishWords(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !isWordRune(r) }) {
		if len(w) > 3 {
			w = strings.TrimRight(w, "s")
		}
		out = append(out, w)
	}
	return out
}

// oneFormForUnrelated says whether two entries with unrelated sources have the
// same Russian form, a case ending apart. Sharing a stem is not enough:
// Джокс and Джоксону stem alike and are two people.
func oneFormForUnrelated(es []Entry) bool {
	for i, a := range es {
		for _, b := range es[i+1:] {
			if !related(strings.ToLower(a.Source), strings.ToLower(b.Source)) && sameForm(a.Target, b.Target) {
				return true
			}
		}
	}
	return false
}

func sameForm(a, b string) bool {
	x, y := strings.Fields(strings.ToLower(a)), strings.Fields(strings.ToLower(b))
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if editDistance(x[i], y[i]) > 2 {
			return false
		}
	}
	return true
}

func editDistance(sa, sb string) int {
	a, b := []rune(sa), []rune(sb)
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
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
	if n := len(r); n >= 6 && strings.ContainsRune("еоё", r[n-2]) && !strings.ContainsRune(endings, r[n-3]) && !strings.ContainsRune(endings, r[n-1]) {
		r = r[:n-2]
	}
	return string(r)
}

// Mismatches lists pairs where a name's source sits inside another entry's
// while that entry's target lacks the name's form (other words change their
// form inside a longer term, Земля → Земная Судьба, names do not): Joxonu → Джоксону, but Joxonu's Research
// → Исследования Джохону. The first of a pair is the inner entry.
func (g *Glossary) Mismatches() [][2]Entry {
	var out [][2]Entry
	for _, inner := range g.Entries {
		stems := inner.StemsOf()
		if len(stems) == 0 || inner.Kind != "person" && inner.Kind != "nickname" {
			continue
		}
		for _, outer := range g.Entries {
			if strings.EqualFold(inner.Source, outer.Source) || !inner.Occurs(outer.Source) {
				continue
			}
			words := strings.FieldsFunc(strings.ToLower(outer.Target), func(r rune) bool { return !isWordRune(r) })
			for _, st := range stems {
				if !slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, st) }) {
					out = append(out, [2]Entry{inner, outer})
					break
				}
			}
		}
	}
	return out
}
