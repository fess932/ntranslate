// Package typo puts a translated paragraph into Russian typography whatever
// mix of quotation marks and dashes the model returned: «ёлочки» for quotes,
// a line of dialogue opening with an em dash, and no stray quotation marks.
package typo

import (
	"strings"
	"unicode"
)

// Russian fixes the typography of out, the translation of src. The original
// decides whether a paragraph is a line of dialogue: only a paragraph that
// opens with a double quotation mark in English becomes one with a dash, so
// thoughts in single quotes and system messages keep their form.
func Russian(src, out string) string {
	p := strings.TrimSpace(out)
	p = strings.ReplaceAll(p, "...", "…")
	p = dashes(p)
	p = doubleQuotes(p)
	p = dropStrayClosers(p)
	if opensWithSpeech(src) {
		p = dialogue(p)
	}
	p = singleQuotes(p)
	return p
}

// Paragraphs applies Russian to every paragraph; src and out are parallel.
func Paragraphs(src, out []string) []string {
	res := make([]string, len(out))
	for i := range out {
		s := ""
		if i < len(src) {
			s = src[i]
		}
		res[i] = Russian(s, out[i])
	}
	return res
}

func opensWithSpeech(src string) bool {
	src = strings.TrimSpace(src)
	return strings.HasPrefix(src, `"`) || strings.HasPrefix(src, "“") || strings.HasPrefix(src, "„") || strings.HasPrefix(src, "「") || strings.HasPrefix(src, "『")
}

func dashes(p string) string {
	p = strings.ReplaceAll(p, "--", "—")
	for _, d := range []string{"- ", "– "} {
		if strings.HasPrefix(p, d) {
			p = "— " + p[len(d):]
		}
	}
	p = strings.ReplaceAll(p, " - ", " — ")
	p = strings.ReplaceAll(p, " – ", " — ")
	return p
}

func isOpeningPosition(prev rune, first bool) bool {
	return first || unicode.IsSpace(prev) || strings.ContainsRune("([{—–-«/*<", prev)
}

func doubleQuotes(p string) string {
	var b strings.Builder
	prev, first := rune(0), true
	for _, r := range p {
		if r == '"' || r == '“' || r == '”' || r == '„' {
			if isOpeningPosition(prev, first) {
				r = '«'
			} else {
				r = '»'
			}
		}
		b.WriteRune(r)
		prev, first = r, false
	}
	return b.String()
}

func dropStrayClosers(p string) string {
	rs := []rune(p)
	var b strings.Builder
	depth := 0
	for _, r := range rs {
		switch r {
		case '«':
			depth++
		case '»':
			if depth == 0 {
				continue
			}
			depth--
		}
		b.WriteRune(r)
	}
	return b.String()
}

type pair struct{ open, close int }

func topLevelPairs(rs []rune) []pair {
	var pairs []pair
	depth, open := 0, -1
	for i, r := range rs {
		switch r {
		case '«':
			if depth == 0 {
				open = i
			}
			depth++
		case '»':
			if depth == 0 {
				continue
			}
			depth--
			if depth == 0 {
				pairs = append(pairs, pair{open, i})
			}
		}
	}
	return pairs
}

func dialogue(p string) string {
	rs := []rune(p)
	pairs := topLevelPairs(rs)
	if len(pairs) == 0 || pairs[0].open != 0 {
		return p
	}
	drop := map[int]bool{}
	for k, pr := range pairs {
		if k > 0 && !afterDash(rs, pr.open) {
			continue
		}
		rest := strings.TrimLeft(string(rs[pr.close+1:]), ",.")
		atEnd := strings.TrimSpace(rest) == ""
		beforeDash := strings.HasPrefix(strings.TrimLeft(rest, " "), "—")
		if !atEnd && !beforeDash {
			if k == 0 {
				return p
			}
			continue
		}
		if !atEnd && !strings.HasPrefix(string(rs[pr.close+1:]), ",") && !endsSentence(rs[pr.close-1]) {
			if k == 0 {
				return p
			}
			continue
		}
		drop[pr.open], drop[pr.close] = true, true
		if atEnd && endsSentence(rs[pr.close-1]) {
			for j := pr.close + 1; j < len(rs) && rs[j] == '.'; j++ {
				drop[j] = true
			}
		}
	}
	var b strings.Builder
	for i, r := range rs {
		if !drop[i] {
			b.WriteRune(r)
			continue
		}
		if i == 0 && r == '«' {
			b.WriteString("— ")
		}
	}
	return strings.TrimSpace(b.String())
}

func afterDash(rs []rune, i int) bool {
	before := strings.TrimRight(string(rs[:i]), " ")
	return strings.HasSuffix(before, "—")
}

func endsSentence(r rune) bool { return strings.ContainsRune(".!?…", r) }

func singleQuotes(p string) string {
	if !hasCyrillic(p) {
		return p
	}
	rs := []rune(p)
	var quotes []int
	for i, r := range rs {
		if r != '\'' && r != '‘' && r != '’' {
			continue
		}
		if i > 0 && i < len(rs)-1 && unicode.IsLetter(rs[i-1]) && unicode.IsLetter(rs[i+1]) {
			continue
		}
		quotes = append(quotes, i)
	}
	if len(quotes) == 0 || len(quotes)%2 != 0 {
		return p
	}
	for _, i := range quotes {
		if i == 0 || isOpeningPosition(rs[i-1], false) {
			rs[i] = '«'
		} else {
			rs[i] = '»'
		}
	}
	return string(rs)
}

func hasCyrillic(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return true
		}
	}
	return false
}
