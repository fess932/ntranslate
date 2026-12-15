package glossary

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Candidate is a capitalised run of words that may be a name or a term of the
// story, with a sentence it was seen in so a model can tell which it is.
type Candidate struct {
	Text    string `json:"en"`
	Example string `json:"example"`
}

var nameRun = regexp.MustCompile(`(?:(?:Mr|Mrs|Ms|Dr|St)\.\s+)?[A-Z][a-z]+(?:['’-][A-Za-z]+)*(?:\s+(?:[A-Z][a-z]+(?:['’-][A-Za-z]+)*|\d+\b))*`)

var functionWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or but so if as at by for from in into of on to with
		he she it they we you i his her its their our your my me him them us this that these those there then
		when while where why how what who whom which whose after before however although though because since
		until unless yes no oh ah well not just still even also only now here once suddenly finally meanwhile
		instead besides moreover unfortunately fortunately anyway everything everyone nothing nobody someone
		something all some any every each both either neither one two three first last next mister miss sir lady
		chapter god heaven internet hello hey hi okay ok dear`) {
		functionWords[w] = true
	}
}

// Candidates finds names and terms in the paragraphs that the glossary does not
// have yet, most frequent first, at most limit of them. A capitalised word
// that only ever starts a sentence is taken for an ordinary word.
func (g *Glossary) Candidates(paragraphs []string, limit int) []Candidate {
	known := map[string]bool{}
	for _, e := range g.Entries {
		known[strings.ToLower(e.Source)] = true
	}
	lowerWords := map[string]bool{}
	for _, p := range paragraphs {
		for _, w := range strings.FieldsFunc(p, func(r rune) bool { return !unicode.IsLetter(r) }) {
			if r, _ := utf8.DecodeRuneInString(w); unicode.IsLower(r) {
				lowerWords[w] = true
			}
		}
	}
	midSentence := map[string]bool{}
	for _, p := range paragraphs {
		for _, loc := range nameRun.FindAllStringIndex(p, -1) {
			if !startsSentence(p, loc[0]) {
				for _, w := range strings.Fields(p[loc[0]:loc[1]]) {
					midSentence[w] = true
				}
			}
		}
	}
	type seen struct {
		Candidate
		count, order int
	}
	found := map[string]*seen{}
	for _, p := range paragraphs {
		for _, loc := range nameRun.FindAllStringIndex(p, -1) {
			if insideWord(p, loc[0]) {
				continue
			}
			text := p[loc[0]:loc[1]]
			words := strings.Fields(text)
			if startsSentence(p, loc[0]) && !midSentence[words[0]] {
				first := strings.ToLower(words[0])
				switch {
				case len(words) > 1:
					words = words[1:]
				case functionWords[first] || lowerWords[first] || strings.HasSuffix(first, "ly") || !addressed(p, loc[1]):
					continue
				}
			}
			for len(words) > 0 && functionWords[strings.ToLower(words[0])] {
				words = words[1:]
			}
			if len(words) == 0 || !unicode.IsUpper(firstRune(words[0])) {
				continue
			}
			text = strings.Join(words, " ")
			text = strings.TrimSuffix(strings.TrimSuffix(text, "'s"), "’s")
			key := strings.ToLower(text)
			if known[key] || functionWords[key] || utf8.RuneCountInString(text) < 2 {
				continue
			}
			if s, ok := found[key]; ok {
				s.count++
				continue
			}
			found[key] = &seen{Candidate{text, example(p, loc[0])}, 1, len(found)}
		}
	}
	list := make([]*seen, 0, len(found))
	for _, s := range found {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].order < list[j].order
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	out := make([]Candidate, len(list))
	for i, s := range list {
		out[i] = s.Candidate
	}
	return out
}

// Example returns a sentence of the paragraphs in which source occurs as whole
// words, or "" when it does not occur.
func Example(paragraphs []string, source string) string {
	needle := strings.ToLower(source)
	for _, p := range paragraphs {
		lower := strings.ToLower(p)
		for from := 0; needle != ""; {
			k := strings.Index(lower[from:], needle)
			if k < 0 {
				break
			}
			start := from + k
			if wordEdge(lower, start, start+len(needle)) {
				return example(p, start)
			}
			from = start + 1
		}
	}
	return ""
}

func insideWord(p string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(p[:at])
	return at > 0 && (unicode.IsLetter(r) || r == '-' || r == '\'')
}

func addressed(p string, end int) bool {
	r, _ := utf8.DecodeRuneInString(p[end:])
	return r == ',' || r == '?' || r == '!'
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func startsSentence(p string, at int) bool {
	before := strings.TrimRightFunc(p[:at], unicode.IsSpace)
	if before == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(before)
	return strings.ContainsRune(".!?…:\"“'‘*<(«—", r)
}

var abbreviation = regexp.MustCompile(`(?:Mr|Mrs|Ms|Dr|St)$`)

// sentenceEnd reports the length of the sentence end at byte i, 0 if none.
func sentenceEnd(p string, i int) int {
	r, n := utf8.DecodeRuneInString(p[i:])
	if !strings.ContainsRune(".!?。！？", r) || r == '.' && abbreviation.MatchString(p[:i]) {
		return 0
	}
	return n
}

func example(p string, at int) string {
	start := 0
	for i := at - 1; i >= 0; i-- {
		if n := sentenceEnd(p, i); n > 0 {
			start = i + n
			break
		}
	}
	end := len(p)
	for i := at; i < len(p); i++ {
		if n := sentenceEnd(p, i); n > 0 {
			end = i + n
			break
		}
	}
	s := strings.TrimSpace(p[start:end])
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return s
}
