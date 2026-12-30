package game

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fess932/ntranslate/check"
	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/typo"
)

// token is what the engine reads and a translator must not touch: [name],
// {i}, {w=0.5}, %(name)s, %d, <b> and line breaks; [[ and {{ are escaped brackets.
var token = regexp.MustCompile(`\[\[|\{\{|\[[^\[\]]*(?:\[[^\[\]]*\][^\[\]]*)*\]|\{[^{}]*\}|%\(\w+\)[sd]|%[.\d]*[sdf]\b|%%|</?(?:b|i|u|em|strong|small|span|br|a|p|code|kbd|sup|sub)\b[^<>]*>|\n`)

func tokens(s string) []string { return token.FindAllString(s, -1) }

// plain is the text without anything the engine reads.
func plain(s string) string { return token.ReplaceAllString(s, " ") }

var link = regexp.MustCompile(`^\s*(?:(?:https?://|www\.)\S+|[A-Za-z]:\\[^\n]*)\s*$`)

// sayable tells whether there is anything to translate in s.
func sayable(s string) bool {
	if link.MatchString(s) {
		return false
	}
	for _, r := range plain(s) {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// tidy puts Russian typography into a line, leaving tokens alone.
func tidy(src, out string) string {
	var held []string
	masked := token.ReplaceAllStringFunc(strings.TrimSpace(out), func(t string) string {
		held = append(held, t)
		return string(rune(0xE000 + len(held) - 1))
	})
	masked = typo.Russian("", masked)
	if !strings.HasPrefix(strings.TrimSpace(src), "-") && !strings.HasPrefix(strings.TrimSpace(src), "—") {
		masked = strings.TrimPrefix(masked, "— ")
	}
	var b strings.Builder
	for _, r := range masked {
		if i := int(r) - 0xE000; i >= 0 && i < len(held) {
			b.WriteString(held[i])
			continue
		}
		b.WriteRune(r)
	}
	s := b.String()
	if lead := src[:len(src)-len(strings.TrimLeft(src, " \n"))]; lead != "" {
		s = lead + s
	}
	if trail := src[len(strings.TrimRight(src, " \n")):]; trail != "" && strings.TrimSpace(src) != "" {
		s += trail
	}
	return s
}

// fault is something wrong with a translated line. A fatal one would break
// the game or show rubbish: such a line stays in English if it is not fixed.
type fault struct {
	text  string
	fatal bool
}

var chatter = regexp.MustCompile(`(?i)не могу (?:помочь|перевести|выполнить)|как (?:ии|языковая модель)|вот перевод|as an ai|i can(?:no|')t (?:help|assist|translate)|перевод:|примечани[ея] переводчика`)

// inspect finds what is wrong with ru as the translation of en, said by c.
func inspect(en, ru string, terms []glossary.Entry, c Person) []fault {
	var fs []fault
	fatal := func(f string, a ...any) { fs = append(fs, fault{fmt.Sprintf(f, a...), true}) }
	soft := func(f string, a ...any) { fs = append(fs, fault{fmt.Sprintf(f, a...), false}) }

	if a, b := counted(tokens(en)), counted(tokens(ru)); a != b {
		fatal("must keep exactly these codes, unchanged: %s", strings.Join(visible(tokens(en)), " "))
	} else if order(en) != order(ru) {
		fatal("text tags open and close in the wrong order")
	}
	pe, pr := strings.TrimSpace(plain(en)), strings.TrimSpace(plain(ru))
	if strings.ContainsAny(pr, "[]{}") && !strings.ContainsAny(pe, "[]{}") {
		fatal("stray brackets [ ] { }")
	}
	for _, p := range check.Translation([]string{pe}, []string{pr}, terms) {
		switch {
		case strings.Contains(p.Text, "empty"), strings.Contains(p.Text, "characters"):
			fatal("%s", p.Text)
		case strings.Contains(p.Text, "dangling dash") && endsWithDash(pe):
		default:
			soft("%s", p.Text)
		}
	}
	if chatter.MatchString(pr) && !chatter.MatchString(pe) && !strings.Contains(strings.ToLower(pe), "translat") {
		fatal("a remark of the translator instead of the translation")
	}
	if loops(pr) && !loops(pe) {
		fatal("the same words repeated over and over")
	}
	if utf8.RuneCountInString(pr) > 4*utf8.RuneCountInString(pe)+40 {
		fatal("far longer than the original")
	}
	if ends(pe) && !ends(pr) {
		soft("breaks off: the original ends its sentence")
	}
	if w := mixed(pr); w != "" {
		soft("Latin and Russian letters mixed in one word: %s", w)
	}
	if a, b := numbers(pe), numbers(pr); a != b && a != "" {
		soft("numbers differ: %s", a)
	}
	if m := bothGenders.FindString(pr); m != "" {
		soft("%q gives both genders: choose one", m)
	}
	if g := wrongGender(pr, c.Gender); g != "" {
		soft("%s is %s, but the line says %q about themselves", c.EN, c.Gender, g)
	}
	return fs
}

// ends tells whether a line comes to an end rather than being cut off.
func ends(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(strings.TrimRight(s, " \"'”’»)*"))
	return strings.ContainsRune(".!?…~", r)
}

func endsWithDash(s string) bool { return strings.HasSuffix(s, "-") || strings.HasSuffix(s, "—") }

func counted(ts []string) string {
	ts = append([]string(nil), ts...)
	sort.Strings(ts)
	return strings.Join(ts, "\x00")
}

// order is the sequence of paired text tags, which must stay nested.
func order(s string) string {
	var open []string
	for _, t := range tokens(s) {
		if !strings.HasPrefix(t, "{") || t == "{{" {
			continue
		}
		name := strings.Trim(t, "{}")
		if strings.HasPrefix(name, "/") {
			if len(open) == 0 || open[len(open)-1] != name[1:] {
				return "broken"
			}
			open = open[:len(open)-1]
			continue
		}
		name, _, _ = strings.Cut(name, "=")
		if strings.Contains(s, "{/"+name+"}") {
			open = append(open, name)
		}
	}
	if len(open) > 0 {
		return "broken"
	}
	return "nested"
}

func visible(ts []string) []string {
	if len(ts) == 0 {
		return []string{"(none)"}
	}
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = strings.ReplaceAll(t, "\n", `\n`)
	}
	return out
}

// loops finds a word five times running, or a group of words four times.
func loops(s string) bool {
	ws := strings.Fields(strings.ToLower(s))
	for size, times := range map[int]int{1: 5, 2: 4, 3: 4, 4: 3, 5: 3, 6: 3} {
		same := 0
		for i := size; i < len(ws); i++ {
			if ws[i] != ws[i-size] {
				same = 0
				continue
			}
			if same++; same >= size*(times-1) {
				return true
			}
		}
	}
	count, last := 0, rune(0)
	for _, r := range s {
		if r == last && unicode.IsLetter(r) {
			if count++; count > 25 {
				return true
			}
			continue
		}
		count, last = 0, r
	}
	return false
}

func mixed(s string) string {
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		latin, cyrillic := false, false
		for _, r := range w {
			latin = latin || unicode.Is(unicode.Latin, r)
			cyrillic = cyrillic || unicode.Is(unicode.Cyrillic, r)
		}
		if latin && cyrillic {
			return w
		}
	}
	return ""
}

var digits = regexp.MustCompile(`\d{2,}`)

func numbers(s string) string {
	n := digits.FindAllString(s, -1)
	sort.Strings(n)
	return strings.Join(n, " ")
}

var aboutSelf = regexp.MustCompile(`(?i)(?:^|[^\p{L}])я\s+(?:(?:не|уже|бы|так|просто|всегда|никогда|тоже|только|даже|ещё|и|же|вообще|наконец|немного|слишком|чуть|сам|сама|правда|действительно|очень)\s+){0,3}(\p{L}{2,}?)(л|лся|ла|лась)(?:[^\p{L}]|$)`)

// bothGenders is a way out for a translator who does not know who speaks.
var bothGenders = regexp.MustCompile(`\p{L}{2,}(?:\(-?(?:а|ла|ась|лась|на|ая|я|ка|ица|ей|ой)\)|/-?(?:а|ла|ась|лась|на|ая|ка))(?:[^\p{L}]|$)`)

// wrongGender finds "я сделал" said by a woman, or "я сделала" by a man.
func wrongGender(ru, gender string) string {
	if gender != "female" && gender != "male" {
		return ""
	}
	for _, m := range aboutSelf.FindAllStringSubmatch(ru, -1) {
		female := strings.HasPrefix(strings.ToLower(m[2]), "ла")
		if female != (gender == "female") {
			return strings.TrimSpace(strings.Trim(m[0], " .,!?…"))
		}
	}
	return ""
}

// shifted finds neighbours given one and the same translation although they
// differ in the original: the sign of a batch whose lines slid by one.
func shifted(en, ru []string) []int {
	var out []int
	for i := 1; i < len(en); i++ {
		if en[i] != en[i-1] && ru[i] == ru[i-1] && len(strings.Fields(ru[i])) >= 3 {
			out = append(out, i)
		}
	}
	return out
}
