package game

import (
	"encoding/binary"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
)

// Numbers of the tokens of a compiled script that matter here; the same in
// every Godot from 4.3 on.
const (
	gdWord, gdLiteral                          = 2, 3
	gdEqual, gdNotEqual                        = 8, 9
	gdListOpen, gdListClose                    = 73, 74
	gdBraceOpen, gdBraceClose                  = 75, 76
	gdCallOpen, gdCallClose, gdComma, gdPeriod = 77, 78, 79, 81
)

var (
	// gdInward calls take strings that are for the program, not the player.
	gdInward  = regexp.MustCompile(`(?i)log|debug|print|warn|err|assert|^(?:get_node|get_node_or_null|has_node|find_child|find_node|load|preload|exists|has|get|set|erase|connect|disconnect|emit_signal|call|call_deferred|set_deferred|has_method|has_signal|has_meta|get_meta|set_meta|get_singleton|register_singleton|open|begins_with|ends_with|contains|find|split|compile|tween_property|add_to_group|is_in_group|get_nodes_in_group|play|theme_type_variation|add_theme_\w+|get_theme_\w+|has_theme_\w+|replace|NodePath|StringName)$`)
	gdOwnName = regexp.MustCompile(`^\[?[A-Z][a-z0-9]+[A-Z_]\w*\]?(?:\.\w+(?:\(\))?)?\s*:|(?i:not found|failed to|^error\b|^warning\b|singleton|\bnode\b|===)`)
)

type gdToken struct{ kind, index, line uint32 }

// gdStrings are the strings of a compiled script that may be shown.
func gdStrings(raw []byte) ([]string, error) {
	bad := errors.New("godot: not a compiled script this program knows")
	if len(raw) < 12 || string(raw[:4]) != "GDSC" {
		return nil, bad
	}
	version, size := binary.LittleEndian.Uint32(raw[4:]), binary.LittleEndian.Uint32(raw[8:])
	if version < 100 {
		return nil, bad
	}
	b := raw[12:]
	if size > 0 {
		z, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(256<<20))
		if err != nil {
			return nil, err
		}
		defer z.Close()
		if b, err = z.DecodeAll(b, nil); err != nil {
			return nil, err
		}
	}
	at, broken := 0, false
	u32 := func() uint32 {
		if at+4 > len(b) || at < 0 {
			broken = true
			return 0
		}
		at += 4
		return binary.LittleEndian.Uint32(b[at-4:])
	}
	words, constants, lines, count := u32(), u32(), u32(), u32()
	if version == 100 {
		u32()
	}
	if int(words)+int(constants)+int(count) > len(b) {
		return nil, bad
	}
	names := make([]string, words)
	for i := range names {
		n := u32()
		var s strings.Builder
		for range n {
			if broken {
				return nil, bad
			}
			s.WriteRune(rune(u32() ^ 0xb6b6b6b6))
		}
		names[i] = s.String()
	}
	// Constants after one of an unknown kind cannot be read, nor the tokens.
	values := make([]string, constants)
	for i := range values {
		head := u32()
		wide := head&(1<<16) != 0
		switch head & 0xff {
		case 0:
		case 1:
			at += 4
		case 2, 3:
			at += 4
			if wide {
				at += 4
			}
		case 4, 21:
			n := int(u32())
			if broken || n < 0 || at+n > len(b) {
				return nil, bad
			}
			values[i] = string(b[at : at+n])
			at += (n + 3) &^ 3
		case 22:
			n := u32()
			if n&0x80000000 == 0 {
				at += int(n+3) &^ 3
				break
			}
			subs := u32()
			u32()
			for range n&0x7fffffff + subs {
				if broken {
					return nil, bad
				}
				l := int(u32())
				at += (l + 3) &^ 3
			}
		default:
			return values[:i], nil
		}
		if broken || at > len(b) {
			return nil, bad
		}
	}
	at += int(lines) * 16
	ts := make([]gdToken, 0, count)
	for range count {
		if at >= len(b) {
			return nil, bad
		}
		if b[at]&0x80 != 0 {
			v := u32()
			ts = append(ts, gdToken{v & 0x7f, v >> 8, u32()})
		} else {
			at++
			ts = append(ts, gdToken{uint32(b[at-1]), 0, u32()})
		}
	}
	if broken {
		return nil, bad
	}
	return shownIn(ts, names, values), nil
}

func shownIn(ts []gdToken, names, values []string) []string {
	var out []string
	type frame struct {
		open   uint32
		inward bool
	}
	var stack []frame
	for i, t := range ts {
		var prev, next gdToken
		if i > 0 {
			prev = ts[i-1]
		}
		if i+1 < len(ts) {
			next = ts[i+1]
		}
		switch t.kind {
		case gdCallOpen, gdListOpen, gdBraceOpen:
			f := frame{open: t.kind, inward: len(stack) > 0 && stack[len(stack)-1].inward}
			if t.kind == gdCallOpen && prev.kind == gdWord && int(prev.index) < len(names) && gdInward.MatchString(names[prev.index]) {
				f.inward = true
			}
			if t.kind == gdListOpen && (prev.kind == gdWord || prev.kind == gdListClose || prev.kind == gdCallClose) {
				f.inward = true // an index
			}
			stack = append(stack, f)
		case gdCallClose, gdListClose, gdBraceClose:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case gdLiteral:
			if int(t.index) >= len(values) || values[t.index] == "" {
				continue
			}
			if len(stack) > 0 && stack[len(stack)-1].inward {
				continue
			}
			if len(stack) == 0 && prev.line < t.line && next.line > t.line {
				continue // a string on a line of its own is a comment
			}
			if prev.kind == gdEqual || prev.kind == gdNotEqual || next.kind == gdEqual || next.kind == gdNotEqual {
				continue
			}
			if s := values[t.index]; readsAsText(s) && !gdOwnName.MatchString(s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// sceneStrings finds text among the strings of a compiled scene.
func sceneStrings(b []byte) []string {
	if len(b) < 4 || string(b[:4]) != "RSRC" {
		return nil
	}
	var out []string
	for i := 4; i+8 < len(b); i++ {
		n := int(binary.LittleEndian.Uint32(b[i:]))
		if n < 3 || n > 4000 || i+4+n > len(b) || b[i+3+n] != 0 {
			continue
		}
		s := b[i+4 : i+3+n]
		if !utf8.Valid(s) || strings.ContainsFunc(string(s), func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' }) {
			continue
		}
		if readsAsText(string(s)) {
			out = append(out, string(s))
		}
		i += 3 + n
	}
	return out
}
