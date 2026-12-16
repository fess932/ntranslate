// Package check finds the mechanical faults a small model makes when it
// translates: lost or merged paragraphs, English left untranslated, Chinese
// characters, glossary names spelled another way, stray punctuation.
package check

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fess932/ntranslate/glossary"
)

// Problem is one fault, tied to a paragraph (1-based) when it has one.
type Problem struct {
	Paragraph int
	Text      string
}

func (p Problem) String() string {
	if p.Paragraph == 0 {
		return p.Text
	}
	return fmt.Sprintf("paragraph %d: %s", p.Paragraph, p.Text)
}

// Glossary tells a missed glossary term apart from the other problems. A
// retry seldom fixes it: Russian prose says "он" where Chinese repeats a name.
func (p Problem) Glossary() bool {
	return strings.HasPrefix(p.Text, "glossary:")
}

// Translation checks out against src; terms are the glossary entries found in src.
func Translation(src, out []string, terms []glossary.Entry) []Problem {
	if len(out) != len(src) {
		return []Problem{{Text: fmt.Sprintf("expected exactly %d paragraphs, got %d", len(src), len(out))}}
	}
	var ps []Problem
	for i := range src {
		n := i + 1
		s, t := strings.TrimSpace(src[i]), strings.TrimSpace(out[i])
		if s != "" && t == "" {
			ps = append(ps, Problem{n, "empty translation"})
			continue
		}
		if hasCJK(t) {
			ps = append(ps, Problem{n, "contains Chinese/Japanese/Korean characters"})
		}
		if left := untranslated(s, t, terms); len(left) > 0 {
			ps = append(ps, Problem{n, "English left untranslated: " + strings.Join(left, ", ")})
		}
		if p, ok := lengthOff(s, t); ok {
			ps = append(ps, Problem{n, p})
		}
		if strings.ContainsAny(t, "\"“”„") {
			ps = append(ps, Problem{n, "English quotation marks: use «» for quotes and an em dash to open a line of dialogue"})
		}
		if strings.Count(t, "«") != strings.Count(t, "»") {
			ps = append(ps, Problem{n, "unbalanced quotation marks «»"})
		}
		if endsWithDash(t) && !isSeparator(t) && !endsWithDash(strings.TrimRight(s, `"'”’`)) {
			ps = append(ps, Problem{n, "ends with a dangling dash"})
		}
		ps = append(ps, termProblems(n, s, t, terms)...)
	}
	return ps
}

// Terms checks only that out uses the glossary's forms for terms. A
// translation whose paragraphs no longer line up with src is checked as one
// text.
func Terms(src, out []string, terms []glossary.Entry) []Problem {
	if len(out) != len(src) {
		return termProblems(0, strings.Join(src, "\n\n"), strings.Join(out, "\n\n"), terms)
	}
	var ps []Problem
	for i := range src {
		ps = append(ps, termProblems(i+1, src[i], out[i], terms)...)
	}
	return ps
}

func termProblems(n int, src, out string, terms []glossary.Entry) []Problem {
	var ps []Problem
	lowT := strings.ToLower(out)
	for _, e := range terms {
		if !e.Occurs(src) {
			continue
		}
		for _, st := range e.StemsOf() {
			if !strings.Contains(lowT, st) {
				ps = append(ps, Problem{n, fmt.Sprintf("glossary: %q must be translated as %q where it is that name or term", e.Source, e.Target)})
				break
			}
		}
	}
	return ps
}

func endsWithDash(s string) bool {
	return strings.HasSuffix(s, "—") || strings.HasSuffix(s, "–") || strings.HasSuffix(s, "-")
}

// isSeparator reports a line of dashes, stars or the like that marks a scene
// break, such as "---" translated as "— — —".
func isSeparator(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	}) == ""
}

func hasCJK(s string) bool { return strings.ContainsFunc(s, glossary.IsCJK) }

// untranslated lists Latin words in the translation that are not allowed to
// stay Latin. Allowed: anything containing a digit or a symbol (SD9, S&W),
// all-caps abbreviations, capitalised names copied from the source, and
// glossary targets written in Latin.
func untranslated(src, out string, terms []glossary.Entry) []string {
	allowed := map[string]bool{}
	for _, e := range terms {
		for _, w := range latinWords(e.Target) {
			allowed[strings.ToLower(w)] = true
		}
	}
	srcWords := map[string]bool{}
	for _, w := range latinWords(src) {
		srcWords[w] = true
	}
	var left []string
	seen := map[string]bool{}
	for _, w := range latinWords(out) {
		if seen[w] || allowed[strings.ToLower(w)] || keepsLatin(w) {
			continue
		}
		first, _ := utf8.DecodeRuneInString(w)
		if unicode.IsUpper(first) && srcWords[w] {
			continue
		}
		seen[w] = true
		left = append(left, w)
	}
	return left
}

func keepsLatin(w string) bool {
	if w == "x" {
		return true
	}
	upper := true
	for _, r := range w {
		if unicode.IsDigit(r) || (!unicode.IsLetter(r)) {
			return true
		}
		if !unicode.IsUpper(r) {
			upper = false
		}
	}
	return upper && utf8.RuneCountInString(w) > 1
}

func latinWords(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(".,;:!?\"'«»()[]—–*…“”‘’", r)
	}) {
		f = strings.Trim(f, "-")
		latin := false
		for _, r := range f {
			if r < unicode.MaxASCII && unicode.IsLetter(r) {
				latin = true
				break
			}
		}
		if latin {
			out = append(out, f)
		}
	}
	return out
}

func lengthOff(src, out string) (string, bool) {
	ls, lt := utf8.RuneCountInString(src), utf8.RuneCountInString(out)
	if ls < 60 {
		return "", false
	}
	ratio := float64(lt) / float64(ls)
	short, long := 0.55, 2.2
	if glossary.Chinese(src) {
		// one Chinese character is about three Russian letters
		short, long = 1.5, 8
	}
	switch {
	case ratio < short:
		return fmt.Sprintf("translation is much shorter than the original (%.0f%%): something is probably missing", ratio*100), true
	case ratio > long:
		return fmt.Sprintf("translation is much longer than the original (%.0f%%): something was probably added", ratio*100), true
	}
	return "", false
}

func containsWord(text, word string) bool {
	for from := 0; ; {
		k := strings.Index(text[from:], word)
		if k < 0 {
			return false
		}
		start, end := from+k, from+k+len(word)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (start == 0 || !isWord(before)) && (end == len(text) || !isWord(after)) {
			return true
		}
		from = start + 1
	}
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
