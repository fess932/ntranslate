package game

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// webGame is a game of JavaScript files, alone or packed with Electron or
// NW.js. Its strings are replaced in the files; the originals are kept in the
// work folder.
type webGame struct {
	dir, root string
	docs      docs
}

func openWeb(dir string) engine {
	for _, root := range []string{"resources/app/www", "resources/app/dist", "resources/app", "package.nw", "www", "."} {
		p := filepath.Join(dir, filepath.FromSlash(root))
		if _, err := os.Stat(filepath.Join(p, "index.html")); err == nil {
			return &webGame{dir: dir, root: p}
		}
	}
	return nil
}

func (g *webGame) work() string { return filepath.Join(g.dir, "ntranslate") }
func (g *webGame) ours() bool   { return len(g.written()) > 0 }

// written tells which files hold our translation, by the hash of the file.
func (g *webGame) written() map[string]string {
	m := map[string]string{}
	_ = readJSON(filepath.Join(g.work(), "written.json"), &m)
	return m
}

func (g *webGame) original(name string) string {
	return filepath.Join(g.work(), "original", filepath.FromSlash(name))
}

func hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (g *webGame) read(context.Context) (*Game, error) {
	written := g.written()
	title := filepath.Base(g.dir)
	if raw, err := os.ReadFile(filepath.Join(g.root, "index.html")); err == nil {
		if m := regexp.MustCompile(`(?i)<title>([^<]+)</title>`).FindSubmatch(raw); m != nil {
			title = string(m[1])
		}
	}
	// A name put in by the game cannot be declined. Where it is always the
	// same, variables.json may give it: {"{anna}": "Anna"}.
	names := map[string]string{}
	if err := readJSON(filepath.Join(g.work(), "variables.json"), &names); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("variables.json: %w", err)
	}
	err := filepath.WalkDir(g.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			switch strings.ToLower(e.Name()) {
			case "node_modules", "vendor", "vendors", "lib", "libs", "ntranslate", "test", "tests":
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".js") && !strings.HasSuffix(low, ".mjs") || strings.HasSuffix(low, ".min.js") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(g.root, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if written[name] != "" && written[name] == hash(raw) {
			if raw, err = os.ReadFile(g.original(name)); err != nil {
				return fmt.Errorf("the original of %s is gone: %w", name, err)
			}
		}
		d, err := readJS(name, string(raw), names)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if len(d.lits) > 0 {
			g.docs = append(g.docs, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &Game{Dir: g.dir, Title: title, Engine: "JavaScript"}
	g.docs.list(out)
	if len(out.Files)+len(out.Strings) == 0 {
		return nil, errors.New("no text found in the scripts")
	}
	return out, nil
}

func (g *webGame) write(_ context.Context, t *job, scenes [][]unit, ui []unit) error {
	t.logf("Writing the translation…")
	type change struct{ name, was, body string }
	var changes []change
	n := 0
	err := g.docs.render(scenes, dictionary(ui), func(d *doc, body string) error {
		back, err := readJS(d.name, body, nil)
		if err != nil {
			return fmt.Errorf("%s does not read after the translation, nothing is changed: %w", d.name, err)
		}
		if a, b := shapeOf(d.src), shapeOf(body); a != b {
			return fmt.Errorf("%s is another program after the translation, nothing is changed", d.name)
		}
		n += len(back.lits)
		changes = append(changes, change{d.name, d.src, body})
		return nil
	})
	if err != nil {
		return err
	}
	written := map[string]string{}
	for _, c := range changes {
		written[c.name] = hash([]byte(c.body))
		if err := os.MkdirAll(filepath.Dir(g.original(c.name)), 0o755); err != nil {
			return err
		}
		if err := writeWhole(g.original(c.name), []byte(c.was)); err != nil {
			return err
		}
	}
	// The old list stays true for the files not replaced yet, so both are
	// kept until the end.
	if err := writeWhole(filepath.Join(g.work(), "written.json"), []byte(mustJSON(written)+"\n")); err != nil {
		return err
	}
	for _, c := range changes {
		if err := writeWhole(filepath.Join(g.root, filepath.FromSlash(c.name)), []byte(c.body)); err != nil {
			return err
		}
	}
	t.report.Notes = append(t.report.Notes, fmt.Sprintf("%d scripts changed, the originals are in %s", len(changes), filepath.Join(g.work(), "original")))
	return nil
}

// jsToken is a token as far as finding strings needs: kind 's' is a string or
// template, 'w' a word or number, 'p' a sign, 'r' a regular expression.
type jsToken struct {
	kind     byte
	text     string
	from, to int
	lit      *literal
	inner    [][]jsToken
}

var errJS = errors.New("not readable JavaScript")

// lexJS splits src[from:] into tokens until the closing brace of a template's
// expression, or the end.
func lexJS(src string, from int, inTemplate bool) ([]jsToken, int, error) {
	var out []jsToken
	depth := 0
	i := from
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//") || (i == 0 && strings.HasPrefix(src, "#!")):
			if n := strings.IndexByte(src[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(src)
			}
		case strings.HasPrefix(src[i:], "/*"):
			n := strings.Index(src[i+2:], "*/")
			if n < 0 {
				return nil, i, errJS
			}
			i += n + 4
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				} else if src[j] == '\n' {
					return nil, i, errJS
				}
				j++
			}
			if j >= len(src) {
				return nil, i, errJS
			}
			out = append(out, jsToken{kind: 's', from: i, to: j + 1, lit: &literal{from: i, to: j + 1, quote: c, value: unescapeJS(src[i+1 : j])}})
			i = j + 1
		case c == '`':
			t := jsToken{kind: 's', from: i, lit: &literal{from: i, quote: c}}
			var v strings.Builder
			j, at := i+1, i+1
			for {
				if j >= len(src) {
					return nil, i, errJS
				}
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == '`' {
					break
				}
				if strings.HasPrefix(src[j:], "${") {
					v.WriteString(unescapeJS(src[at:j]))
					ts, end, err := lexJS(src, j+2, true)
					if err != nil {
						return nil, j, err
					}
					t.inner = append(t.inner, ts)
					t.lit.exprs = append(t.lit.exprs, [2]int{j + 2, end})
					fmt.Fprintf(&v, "{v%d}", len(t.lit.exprs))
					j = end + 1
					at = j
					continue
				}
				j++
			}
			v.WriteString(unescapeJS(src[at:j]))
			t.lit.value, t.lit.to, t.to = v.String(), j+1, j+1
			out = append(out, t)
			i = j + 1
		case c == '/' && regexpFollows(out):
			j, class := i+1, false
			for j < len(src) && (src[j] != '/' || class) && src[j] != '\n' {
				switch src[j] {
				case '\\':
					j++
				case '[':
					class = true
				case ']':
					class = false
				}
				j++
			}
			if j >= len(src) || src[j] != '/' {
				return nil, i, errJS
			}
			j++
			for j < len(src) && wordByte(src[j]) {
				j++
			}
			out = append(out, jsToken{kind: 'r', text: src[i:j], from: i, to: j})
			i = j
		case wordByte(c):
			j := i
			for j < len(src) && wordByte(src[j]) {
				j++
			}
			out = append(out, jsToken{kind: 'w', text: src[i:j], from: i, to: j})
			i = j
		default:
			if c == '{' {
				depth++
			}
			if c == '}' {
				if depth == 0 && inTemplate {
					return out, i, nil
				}
				depth--
			}
			n := 1
			for _, s := range []string{"===", "!==", "...", "=>", "==", "!=", "&&", "||", "??", "?.", "<=", ">=", "++", "--"} {
				if strings.HasPrefix(src[i:], s) {
					n = len(s)
					break
				}
			}
			out = append(out, jsToken{kind: 'p', text: src[i : i+n], from: i, to: i + n})
			i += n
		}
	}
	if inTemplate {
		return nil, i, errJS
	}
	return out, i, nil
}

func wordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// regexpFollows tells whether a slash after these tokens opens a regular
// expression rather than divides.
func regexpFollows(ts []jsToken) bool {
	if len(ts) == 0 {
		return true
	}
	switch t := ts[len(ts)-1]; t.kind {
	case 's', 'r':
		return false
	case 'w':
		switch t.text {
		case "return", "typeof", "case", "in", "of", "delete", "void", "throw", "new", "else", "do":
			return true
		}
		return false
	default:
		return t.text != ")" && t.text != "]" && t.text != "}" && t.text != "++" && t.text != "--"
	}
}

// shapeOf is a program without its strings: a translation must not change it.
func shapeOf(src string) string {
	ts, _, err := lexJS(src, 0, false)
	if err != nil {
		return ""
	}
	var b strings.Builder
	var add func(ts []jsToken)
	add = func(ts []jsToken) {
		for _, t := range ts {
			b.WriteString(string(t.kind) + t.text + " ")
			for _, in := range t.inner {
				b.WriteString("${ ")
				add(in)
				b.WriteString("} ")
			}
		}
	}
	add(ts)
	return hash([]byte(b.String()))
}

var (
	speakerMark = regexp.MustCompile(`^([a-z]\w*)(?:\([^()]*\))?:\s+`)
	// command is a step of a script written as a string, with text in it.
	command    = regexp.MustCompile(`^(?:log|notify|confine|([a-z]\w*)\s+says(?:\s+\[\w+\])?)\s+`)
	quotedStep = regexp.MustCompile(`^miniscene\s+"([^"]+)"`)
	voiceMark  = regexp.MustCompile(`(?:\s*\{voice:[^{}]*\})+\s*$`)
	htmlTag    = regexp.MustCompile(`<!--.*?-->|</?[a-zA-Z][^<>]*>`)
	htmlLabel  = regexp.MustCompile(`\s(?:title|placeholder|alt|aria-label|data-tip[\w-]*)="([^"<>]*)"`)
	// inward calls take strings that are for the program, not the player.
	inward    = regexp.MustCompile(`^(?:Error|TypeError|RangeError|log|warn|error|debug|info|assert|require|import|querySelector|querySelectorAll|getElementById|getElementsByClassName|createElement|createElementNS|addEventListener|removeEventListener|dispatchEvent|CustomEvent|Event|includes|startsWith|endsWith|indexOf|has|get|matches|closest|RegExp|test|match|split|getItem|setItem|removeItem|add|remove|toggle|contains|where|cond|getContext|getAttribute|setProperty|getPropertyValue|fetch|Worker|URL)$`)
	inwardKey = regexp.MustCompile(`^(?:id|class|className|key|type|kind|src|href|image|icon|sprite|style|cssText|font|color|sound|sfx|voice|if|at|map|event|when|expression|outfit|file|path|url|flag|notFlag|is|with|viewBox|d|transform|filter|background)$`)
)

// readJS finds the text for the player among the strings of a script; names
// are written in place of the variables that stand for them.
func readJS(name, src string, names map[string]string) (*doc, error) {
	ts, _, err := lexJS(src, 0, false)
	if err != nil {
		return nil, err
	}
	d := &doc{name: name, src: src, quote: quoteJS}
	speaker := ""
	// frame is an open bracket: the word before it and the key it is under.
	type frame struct {
		sign, call, key string
		items           int
	}
	var walk func(ts []jsToken, outer []frame)
	walk = func(ts []jsToken, outer []frame) {
		stack := append([]frame{}, outer...)
		key := ""
		at := func(i int) jsToken {
			if i < 0 || i >= len(ts) {
				return jsToken{}
			}
			return ts[i]
		}
		for i, t := range ts {
			if t.kind == 'p' {
				switch t.text {
				case "(", "[", "{":
					f := frame{sign: t.text, key: key}
					if at(i-1).kind == 'w' {
						f.call = at(i - 1).text
					}
					stack = append(stack, f)
					key = ""
				case ")", "]", "}":
					if len(stack) > len(outer) {
						stack = stack[:len(stack)-1]
					}
					key = ""
				case ",":
					if len(stack) > 0 {
						stack[len(stack)-1].items++
					}
					key = ""
				case ";":
					key = ""
				}
				continue
			}
			prev, next := at(i-1), at(i+1)
			isKey := next.text == ":" && next.kind == 'p' && (prev.text == "{" || prev.text == ",") && len(stack) > 0 && stack[len(stack)-1].sign == "{"
			if isKey {
				key = t.text
				if t.lit != nil {
					key = t.lit.value
				}
			}
			if t.kind != 's' {
				continue
			}
			if key == "with" && !isKey {
				speaker = t.lit.value
			}
			skip := isKey || prev.text == "from" || prev.text == "import" || prev.text == "case" || prev.text == "in" || next.text == "in"
			for _, s := range []jsToken{prev, next} {
				switch s.text {
				case "===", "!==", "==", "!=":
					skip = true
				}
			}
			if len(stack) > 0 {
				f := stack[len(stack)-1]
				// withParts looks up story modules by their original export name.
				if f.sign == "(" && f.call == "withParts" && f.items == 0 {
					skip = true
				}
				skip = skip || f.sign == "(" && inward.MatchString(f.call) || f.sign == "[" && f.call != "" && f.call != "return" && f.key == ""
			}
			for _, f := range stack {
				skip = skip || inwardKey.MatchString(f.key) || f.sign == "(" && strings.HasSuffix(f.call, "Error")
			}
			skip = skip || inwardKey.MatchString(key)
			if prev.text == "=" && at(i-2).kind == 'w' && inwardKey.MatchString(at(i-2).text) {
				skip = true
			}
			if !skip {
				for v, n := range names {
					t.lit.value = strings.ReplaceAll(t.lit.value, v, n)
				}
				who := speaker
				if n := len(stack); n > 1 && (stack[n-1].sign == "[" && stack[n-1].items == 0 && stack[n-2].key == "choose" ||
					stack[n-1].sign == "{" && key == "text" && stack[n-2].key == "choose") {
					who = "player"
				}
				t.lit.pieces = piecesOf(t.lit.value, who)
			}
			d.lits = append(d.lits, *t.lit)
			for _, in := range t.inner {
				walk(in, stack)
			}
		}
	}
	walk(ts, nil)
	d.talk = d.isTalk()
	if !d.talk {
		for i := range d.lits {
			for k := range d.lits[i].pieces {
				d.lits[i].pieces[k].who = ""
			}
		}
	}
	return d, nil
}

// piecesOf finds what is shown of a string: without the mark of the speaker
// before it, the sound after it, and the tags of a piece of a page.
func piecesOf(v, who string) []piece {
	from, to := 0, len(v)
	if m := speakerMark.FindStringSubmatchIndex(v); m != nil {
		who, from = v[m[2]:m[3]], m[1]
	}
	if m := quotedStep.FindStringSubmatchIndex(v); m != nil {
		from, to = m[2], m[3]
	} else if m := command.FindStringSubmatchIndex(v); m != nil {
		if from = m[1]; m[2] >= 0 {
			who = v[m[2]:m[3]]
		}
	}
	if m := voiceMark.FindStringIndex(v[from:to]); m != nil {
		to = from + m[0]
	}
	var out []piece
	add := func(a, b int) {
		for a < b && strings.ContainsRune(" \n\t\r", rune(v[a])) {
			a++
		}
		for a < b && strings.ContainsRune(" \n\t\r", rune(v[b-1])) {
			b--
		}
		if a < b && readsAsText(v[a:b]) {
			out = append(out, piece{a, b, who})
		}
	}
	tags := htmlTag.FindAllStringIndex(v, -1)
	if len(tags) == 0 {
		if !strings.Contains(v, `="`) {
			add(from, to)
		}
		return out
	}
	at := from
	for _, t := range tags {
		add(at, max(at, t[0]))
		for _, m := range htmlLabel.FindAllStringSubmatchIndex(v[t[0]:t[1]], -1) {
			add(t[0]+m[2], t[0]+m[3])
		}
		at = t[1]
	}
	add(at, max(at, to))
	return out
}

func unescapeJS(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\n':
		case 'u', 'x':
			hexa, end := "", i
			switch {
			case strings.HasPrefix(s[i:], "u{"):
				if n := strings.IndexByte(s[i:], '}'); n > 0 {
					hexa, end = s[i+2:i+n], i+n
				}
			case s[i] == 'u' && i+4 < len(s):
				hexa, end = s[i+1:i+5], i+4
			case s[i] == 'x' && i+2 < len(s):
				hexa, end = s[i+1:i+3], i+2
			}
			var r rune
			if _, err := fmt.Sscanf(hexa, "%x", &r); err != nil {
				b.WriteByte(s[i])
				continue
			}
			i = end
			if r >= 0xD800 && r < 0xDC00 && strings.HasPrefix(s[i+1:], `\u`) && i+6 < len(s) {
				var low rune
				if _, err := fmt.Sscanf(s[i+3:i+7], "%x", &low); err == nil {
					r, i = 0x10000+(r-0xD800)<<10+(low-0xDC00), i+6
				}
			}
			b.WriteRune(r)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func quoteJS(q byte, s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`, string(q), `\`+string(q))
	if q == '`' {
		r = strings.NewReplacer(`\`, `\\`, "`", "\\`", "${", `\${`)
	}
	return string(q) + r.Replace(s) + string(q)
}

func quoteJSON(_ byte, s string) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	return strings.TrimSpace(b.String())
}
