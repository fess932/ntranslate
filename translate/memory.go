package translate

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fess932/ntranslate/glossary"
)

// Pair is a paragraph of the book and how its translation already put it.
type Pair struct {
	EN string `json:"en"`
	RU string `json:"ru"`
}

// Examples is how many earlier pairs each piece is shown. A 12B model gains
// from a few close examples and starts to lose from more than about ten.
const Examples = 4

// maxExampleChars leaves out paragraphs too long to be worth their tokens.
const maxExampleChars = 600

// memory finds the earlier pairs most like a piece: those sharing its rarer
// words, the names and terms of the story, weigh most.
type memory struct {
	pairs []Pair
	words [][]string
	idf   map[string]float64
}

func newMemory(pairs []Pair) *memory {
	m := &memory{idf: map[string]float64{}}
	df := map[string]int{}
	for _, p := range pairs {
		if p.EN == "" || p.RU == "" || utf8.RuneCountInString(p.EN) > maxExampleChars || utf8.RuneCountInString(p.RU) > maxExampleChars {
			continue
		}
		ws := wordSet(p.EN)
		for _, w := range ws {
			df[w]++
		}
		m.pairs = append(m.pairs, p)
		m.words = append(m.words, ws)
	}
	n := float64(len(m.pairs))
	for w, c := range df {
		m.idf[w] = math.Log(1 + n/float64(c))
	}
	return m
}

// like returns up to k pairs most like src, best first.
func (m *memory) like(src []string, k int) []Pair {
	if m == nil || len(m.pairs) == 0 || k <= 0 {
		return nil
	}
	want := map[string]bool{}
	for _, w := range wordSet(strings.Join(src, "\n")) {
		want[w] = true
	}
	type scored struct {
		i     int
		score float64
	}
	var hits []scored
	for i, ws := range m.words {
		s := 0.0
		for _, w := range ws {
			if want[w] {
				s += m.idf[w]
			}
		}
		if s > 0 {
			hits = append(hits, scored{i, s / math.Sqrt(float64(len(ws)))})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	var out []Pair
	seen := map[string]bool{}
	for _, h := range hits {
		p := m.pairs[h.i]
		if seen[p.EN] {
			continue
		}
		seen[p.EN] = true
		out = append(out, p)
		if len(out) == k {
			break
		}
	}
	return out
}

func wordSet(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		for _, w := range chineseBigrams(w) {
			if utf8.RuneCountInString(w) < 3 && !strings.ContainsFunc(w, glossary.IsCJK) || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// chineseBigrams splits a run of Chinese characters, which has no spaces
// between its words, into every pair of neighbours; any other word stays whole.
func chineseBigrams(w string) []string {
	r := []rune(w)
	if len(r) < 3 || !glossary.IsCJK(r[0]) {
		return []string{w}
	}
	out := make([]string, 0, len(r)-1)
	for i := 0; i+1 < len(r); i++ {
		out = append(out, string(r[i:i+2]))
	}
	return out
}

func examplesBlock(pairs []Pair) string {
	if len(pairs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("How this book's translation already put similar passages (keep the same wording for the same things):\n")
	for _, p := range pairs {
		fmt.Fprintf(&b, "EN: %s\nRU: %s\n\n", p.EN, p.RU)
	}
	return b.String()
}

func beforeBlock(pairs []Pair) string {
	if len(pairs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("The text just before these paragraphs, already translated (context only: do not translate or output it again):\n")
	for _, p := range pairs {
		fmt.Fprintf(&b, "EN: %s\nRU: %s\n\n", p.EN, p.RU)
	}
	return b.String()
}

// Overlap is how many paragraphs of the text before a piece it is shown.
const Overlap = 2

func tail(src, out []string, n int) []Pair {
	if len(out) != len(src) {
		return nil
	}
	start := max(0, len(src)-n)
	var pairs []Pair
	for i := start; i < len(src); i++ {
		pairs = append(pairs, Pair{EN: src[i], RU: out[i]})
	}
	return pairs
}
