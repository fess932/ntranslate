package game

import (
	"fmt"
	"strings"
)

// piece is a stretch of a literal's value that is shown to the player.
type piece struct {
	from, to int
	who      string
}

// literal is a string in a source file. value is what it stands for, with
// {v1}, {v2} for the expressions inside a template.
type literal struct {
	from, to int
	quote    byte
	value    string
	exprs    [][2]int
	pieces   []piece
}

// doc is a file of a game whose strings are replaced in place.
type doc struct {
	name string
	src  string
	lits []literal
	// talk files are read in order, as scenes; the strings of the others are
	// labels, each on its own.
	talk  bool
	quote func(q byte, s string) string
}

// texts calls f for every piece of text, in order.
func (d *doc) texts(f func(i int, p piece, text string)) {
	i := 0
	for _, l := range d.lits {
		for _, p := range l.pieces {
			f(i, p, l.value[p.from:p.to])
			i++
		}
	}
}

// isTalk tells sentences, which are read in order, from labels.
func (d *doc) isTalk() bool {
	said, all := 0, 0
	d.texts(func(_ int, _ piece, s string) {
		all++
		if s = strings.TrimRight(s, "\"'”’»*~)"); strings.HasSuffix(s, "…") || strings.ContainsAny(s[max(0, len(s)-1):], ".!?") {
			said++
		}
	})
	return all > 0 && said*10 >= all*6
}

// file lists the text of a talk file as a script.
func (d *doc) file() File {
	f := File{Name: d.name}
	d.texts(func(i int, p piece, text string) {
		f.Items = append(f.Items, Item{ID: fmt.Sprint(i), Num: 1 + strings.Count(d.src[:d.at(i)], "\n"), Lines: []Line{{What: &text, Who: p.who}}})
	})
	return f
}

func (d *doc) at(i int) int {
	for _, l := range d.lits {
		if i < len(l.pieces) {
			return l.from
		}
		i -= len(l.pieces)
	}
	return 0
}

// translated is the source with the text replaced; ru gives the translation
// of piece i, or "" to leave it.
func (d *doc) translated(ru func(i int, text string) string) string {
	first := make([]int, len(d.lits))
	n := 0
	for i, l := range d.lits {
		first[i] = n
		n += len(l.pieces)
	}
	next := 0
	var part func(from, to int) string
	part = func(from, to int) string {
		var b strings.Builder
		at := from
		for next < len(d.lits) && d.lits[next].from < to {
			l, k := d.lits[next], first[next]
			next++
			b.WriteString(d.src[at:l.from])
			inner := make([]string, len(l.exprs))
			for i, e := range l.exprs {
				inner[i] = part(e[0], e[1])
			}
			b.WriteString(d.literal(l, inner, func(i int, s string) string { return ru(k+i, s) }))
			at = l.to
		}
		b.WriteString(d.src[at:to])
		return b.String()
	}
	return part(0, len(d.src))
}

func (d *doc) literal(l literal, inner []string, ru func(i int, text string) string) string {
	var v strings.Builder
	at, changed := 0, false
	for i, p := range l.pieces {
		text := l.value[p.from:p.to]
		v.WriteString(l.value[at:p.from])
		if r := ru(i, text); r != "" && r != text {
			text, changed = r, true
		}
		v.WriteString(text)
		at = p.to
	}
	v.WriteString(l.value[at:])
	if !changed {
		var b strings.Builder
		at := l.from
		for i, e := range l.exprs {
			b.WriteString(d.src[at:e[0]] + inner[i])
			at = e[1]
		}
		b.WriteString(d.src[at:l.to])
		return b.String()
	}
	s := d.quote(l.quote, v.String())
	for i := range inner {
		s = strings.ReplaceAll(s, fmt.Sprintf("{v%d}", i+1), "${"+inner[i]+"}")
	}
	return s
}

// docs are the files of a game with text in them, and what was found in each.
type docs []*doc

// list fills in the text of g.
func (ds docs) list(g *Game) {
	seen := map[string]bool{}
	for _, d := range ds {
		if d.talk {
			g.Files = append(g.Files, d.file())
			continue
		}
		d.texts(func(i int, _ piece, text string) {
			if !seen[text] {
				seen[text] = true
				g.Strings = append(g.Strings, String{Kind: "ui", Text: text, File: d.name, Num: 1 + strings.Count(d.src[:d.at(i)], "\n")})
			}
		})
	}
}

// render gives every file with its translation, in the order list used.
func (ds docs) render(scenes [][]unit, ui map[string]string, put func(d *doc, body string) error) error {
	k := 0
	for _, d := range ds {
		var us []unit
		if d.talk {
			us = scenes[k]
			k++
		}
		body := d.translated(func(i int, text string) string {
			if d.talk {
				return us[i].ru
			}
			return ui[text]
		})
		if err := put(d, body); err != nil {
			return err
		}
	}
	return nil
}

func dictionary(ui []unit) map[string]string {
	m := map[string]string{}
	for _, u := range ui {
		if u.ru != "" && u.ru != u.en {
			m[u.en] = u.ru
		}
	}
	return m
}
