package renpy

import (
	"fmt"
	"strings"
)

// spoken is one line of dialogue in script order.
type spoken struct {
	who, name, text string
	russian         string
	// prev is the line before it in the script.
	prev string
}

// run is either an anchor or the unbroken dialogue between two anchors.
type run struct {
	key     string
	lines   []spoken
	choices []string
}

func runs(f File) []run {
	var out []run
	var cur []spoken
	prev := ""
	flush := func() {
		if len(cur) == 0 {
			return
		}
		who := make([]string, len(cur))
		for i, l := range cur {
			who[i] = l.who
		}
		out = append(out, run{key: "\x00" + strings.Join(who, "\x00"), lines: cur})
		cur = nil
	}
	for _, it := range f.Items {
		if len(it.Lines) == 0 {
			flush()
			out = append(out, run{key: fmt.Sprint(it.Anchor, len(it.Choices)), choices: it.Choices})
			continue
		}
		for _, l := range spokenOf(it) {
			l.prev, prev = prev, l.text
			cur = append(cur, l)
		}
	}
	flush()
	return out
}

func spokenOf(it Item) []spoken {
	var out []spoken
	for i, l := range it.Lines {
		if l.What == nil {
			continue
		}
		s := spoken{who: l.Who, name: l.Name, text: *l.What}
		if i < len(it.Russian) && len(it.Russian) == len(it.Lines) && it.Russian[i] != nil {
			s.russian = *it.Russian[i]
		}
		out = append(out, s)
	}
	return out
}

// pair is a line of one build and the same line of another.
type pair struct{ a, b spoken }

// align finds the lines of a in b, another version of the same script in
// another language. The text cannot be compared, so the statements around it
// are: dialogue is paired only where a whole run between two anchors has the
// same speakers in the same order, never by position alone.
func align(a, b File) (lines []pair, choices [][2]string) {
	ra, rb := runs(a), runs(b)
	for _, m := range lcs(ra, rb) {
		x, y := ra[m[0]], rb[m[1]]
		for i := range x.lines {
			lines = append(lines, pair{x.lines[i], y.lines[i]})
		}
		for i := range x.choices {
			choices = append(choices, [2]string{x.choices[i], y.choices[i]})
		}
	}
	return lines, choices
}

// lcs is the longest common subsequence of runs, as index pairs.
func lcs(a, b []run) [][2]int {
	n, m := len(a), len(b)
	w := m + 1
	t := make([]int32, (n+1)*w)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i].key == b[j].key {
				t[i*w+j] = t[(i+1)*w+j+1] + 1
			} else {
				t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
			}
		}
	}
	var out [][2]int
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[i].key == b[j].key:
			out = append(out, [2]int{i, j})
			i, j = i+1, j+1
		case t[(i+1)*w+j] >= t[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return out
}
