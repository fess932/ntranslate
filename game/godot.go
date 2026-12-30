package game

import (
	"bytes"
	"context"
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

//go:embed godot.gd
var godotScript []byte

// godotGame is a game made with Godot 4. The game itself is left alone: a
// file override.cfg next to it, which the engine reads by design, loads a
// script that lays the translated data over the game's and translates labels.
type godotGame struct {
	exe  string
	pck  *pck
	docs docs
}

func openGodot(name string) (engine, error) {
	p, err := openPck(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	if p == nil {
		return nil, nil
	}
	if strings.EqualFold(filepath.Ext(name), ".pck") {
		exe := strings.TrimSuffix(name, filepath.Ext(name)) + ".exe"
		if _, err := os.Stat(exe); err != nil {
			return nil, fmt.Errorf("%s: its program is not next to it", filepath.Base(name))
		}
		name = exe
	}
	return &godotGame{exe: name, pck: p}, nil
}

func (g *godotGame) base() string {
	return strings.TrimSuffix(filepath.Base(g.exe), filepath.Ext(g.exe))
}
func (g *godotGame) work() string {
	return filepath.Join(filepath.Dir(g.exe), "ntranslate", g.base())
}
func (g *godotGame) ours() bool {
	_, err := os.Stat(filepath.Join(g.work(), "texts.json"))
	return err == nil
}

var (
	russianPath = regexp.MustCompile(`(?i)(^|[/._-])(?:ru|ru_ru|russian)([/._-])`)
	localePath  = regexp.MustCompile(`(?i)(?:^|/)(?:translations?|locales?|lang|languages?|i18n|l10n)/([a-z]{2,3}(?:[-_][a-z]{2,4})?|[a-z]+)/`)
	toolPath    = regexp.MustCompile(`(?i)^(?:addons|tools|\.godot/(?:editor|imported))/|comfyui`)
	textKey     = regexp.MustCompile(`(?i)text|title|desc|message|caption|content|narrat|label|line|dialog|hint|summary|subtitle|objective|status|activity|reaction|thought|body|note$`)
	programKey  = regexp.MustCompile(`(?i)comment|(?:^|_)(?:id|path|file|image|icon|sprite|scene|sound|music|audio|video|type|key|flag|trigger|color|font|timestamp|hair|eyes|skin_tone|bust_size)$`)
	speakerKeys = []string{"speaker", "from", "sender", "who", "character", "speaker_name", "display_name"}
)

func (g *godotGame) read(context.Context) (*Game, error) {
	out := &Game{Dir: filepath.Dir(g.exe), Title: g.base(), Engine: "Godot"}
	russian := map[string]string{} // the file that is the translation of another
	for _, n := range g.pck.names {
		if m := localePath.FindStringSubmatchIndex(n); m != nil && russianPath.MatchString(n) {
			russian[n[m[1]:]] = n
			russian[n[:m[2]]+"en"+n[m[3]:]] = n
		}
	}
	known := map[string]bool{}
	seen := map[string]bool{}
	add := func(kind, text, file string) {
		if !seen[text] {
			seen[text] = true
			out.Strings = append(out.Strings, String{Kind: kind, Text: text, File: file})
		}
	}
	for _, n := range g.pck.names {
		if path.Ext(n) != ".json" || toolPath.MatchString(n) {
			continue
		}
		if m := localePath.FindStringSubmatch(n); m != nil && m[1] != "en" {
			continue
		}
		raw, err := g.pck.read(n)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if ru := russian[n]; ru != "" {
			theirs, err := g.pck.read(ru)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", ru, err)
			}
			for _, r := range pairsOf(raw, theirs) {
				if !known[r.EN] {
					known[r.EN] = true
				}
				out.Known = append(out.Known, r)
			}
			continue
		}
		d, labels, err := readJSONDoc(n, string(raw))
		if err != nil {
			continue // not data this program understands; the game reads it as before
		}
		if len(d.lits) > 0 {
			g.docs = append(g.docs, d)
		}
		for _, l := range labels {
			add("ui", l, n)
		}
	}
	g.docs.list(out)
	for _, s := range out.Strings {
		seen[s.Text] = true
	}
	for _, n := range g.pck.names {
		var texts []string
		switch path.Ext(n) {
		case ".gdc":
			raw, err := g.pck.read(n)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
			texts, _ = gdStrings(raw)
		case ".scn", ".res":
			raw, err := g.pck.read(n)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n, err)
			}
			texts = sceneStrings(raw)
		}
		if toolPath.MatchString(n) {
			continue
		}
		for _, s := range texts {
			// What the game's own Russian covers is shown from there.
			if !known[s] {
				add("ui", s, n)
			}
		}
	}
	var unseen []string
	_ = readJSON(filepath.Join(g.work(), "unseen.json"), &unseen)
	for _, s := range unseen {
		if readsAsText(s) && !gdOwnName.MatchString(s) {
			add("ui", s, "seen in the game")
		}
	}
	return out, nil
}

// readJSONDoc finds text in a file of data: sentences are replaced in the
// file, and short labels, which the game may also use as names of things, are
// only translated when shown.
func readJSONDoc(name, src string) (*doc, []string, error) {
	d := &doc{name: name, src: src, quote: quoteJSON}
	dec := json.NewDecoder(strings.NewReader(src))
	type frame struct {
		object bool
		key    string
		wait   bool // the next string is a key
		who    map[string]string
		lits   []int
		prefix string
	}
	var stack []frame
	var labels []string
	done := func() {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, k := range speakerKeys {
			if w := f.who[k]; w != "" {
				for _, i := range f.lits {
					d.lits[i].pieces[0].who = strings.ToLower(w)
				}
				break
			}
		}
		if len(stack) > 0 {
			stack[len(stack)-1].wait = stack[len(stack)-1].object
		}
	}
	for {
		before := int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			if len(stack) == 0 && dec.InputOffset() > 0 && !dec.More() {
				break
			}
			return nil, nil, err
		}
		top := func() *frame {
			if len(stack) == 0 {
				return &frame{}
			}
			return &stack[len(stack)-1]
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				key := top().key
				stack = append(stack, frame{object: v == '{', wait: v == '{', key: key, who: map[string]string{}})
			default:
				done()
			}
			continue
		case string:
			f := top()
			if f.object && f.wait {
				f.key, f.wait = v, false
				continue
			}
			f.wait = f.object
			if f.object {
				for _, k := range speakerKeys {
					if f.key == k && len(v) < 40 {
						f.who[k] = v
					}
				}
			}
			if programKey.MatchString(f.key) || !readsAsText(v) {
				continue
			}
			if n := len(strings.Fields(v)); n < 3 && !textKey.MatchString(f.key) || n < 2 {
				labels = append(labels, v)
				continue
			}
			end := int(dec.InputOffset())
			start := before + strings.IndexByte(src[before:], '"')
			d.lits = append(d.lits, literal{from: start, to: end, value: v, pieces: []piece{{0, len(v), ""}}})
			f.lits = append(f.lits, len(d.lits)-1)
		default:
			top().wait = top().object
		}
	}
	d.talk = d.isTalk()
	return d, labels, nil
}

// pairsOf reads a file and its Russian translation side by side.
func pairsOf(en, ru []byte) []Record {
	var a, b any
	if json.Unmarshal(bytes.TrimPrefix(en, []byte("\ufeff")), &a) != nil || json.Unmarshal(bytes.TrimPrefix(ru, []byte("\ufeff")), &b) != nil {
		return nil
	}
	var out []Record
	var walk func(a, b any, who string)
	walk = func(a, b any, who string) {
		switch x := a.(type) {
		case map[string]any:
			y, ok := b.(map[string]any)
			if !ok {
				return
			}
			who := ""
			for _, k := range speakerKeys {
				if s, ok := x[k].(string); ok && who == "" {
					who = strings.ToLower(s)
				}
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if !programKey.MatchString(k) {
					walk(x[k], y[k], who)
				}
			}
		case []any:
			y, ok := b.([]any)
			if !ok || len(x) != len(y) {
				return
			}
			for i := range x {
				walk(x[i], y[i], who)
			}
		case string:
			y, ok := b.(string)
			if !ok || !sayable(x) || !cyrillic(y) {
				return
			}
			for _, f := range inspect(x, y, nil, Person{}) {
				if f.fatal {
					return
				}
			}
			out = append(out, Record{Who: who, EN: x, RU: y, Human: true})
		}
	}
	walk(a, b, "")
	return out
}

const overrideMark = "; ntranslate"

func (g *godotGame) write(ctx context.Context, t *job, scenes [][]unit, ui []unit) error {
	t.logf("Writing the translation…")
	files := map[string][]byte{}
	sums := map[string]string{}
	var names []string
	err := g.docs.render(scenes, dictionary(ui), func(d *doc, body string) error {
		if body == d.src {
			return nil
		}
		if !json.Valid([]byte(body)) {
			return fmt.Errorf("%s is broken after the translation, nothing is changed", d.name)
		}
		names = append(names, d.name)
		files[d.name] = []byte(body)
		sum := md5.Sum([]byte(body))
		sums[d.name] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		return err
	}
	texts := dictionary(ui)
	for _, us := range scenes {
		for _, u := range us {
			if u.ru != "" && u.ru != u.en && texts[u.en] == "" {
				texts[u.en] = u.ru
			}
		}
	}
	script := filepath.Join(filepath.Dir(g.work()), "godot.gd")
	override := filepath.Join(filepath.Dir(g.exe), "override.cfg")
	was, wasErr := os.ReadFile(override)
	kept := string(was)
	if i := strings.Index(kept, overrideMark); i >= 0 {
		kept = kept[:i]
	}
	section := "autoload_prepend"
	if strings.Contains(kept, "[autoload_prepend]") {
		section = "autoload"
	}
	body := strings.TrimRight(kept, "\r\n") + "\n\n" + overrideMark + ": shows the game in Russian; delete from here on to undo\n[" + section + "]\n\nNtranslate=\"*" + filepath.ToSlash(script) + "\"\n"
	for _, f := range []struct {
		name string
		raw  []byte
	}{
		{filepath.Join(g.work(), "patch.pck"), writePck(files, names)},
		{filepath.Join(g.work(), "patched.json"), []byte(mustJSON(sums))},
		{filepath.Join(g.work(), "texts.json"), []byte(mustJSON(texts))},
		{script, godotScript},
		{override, []byte(strings.TrimLeft(body, "\n"))},
	} {
		if err := writeWhole(f.name, f.raw); err != nil {
			return err
		}
	}
	t.logf("Checking it with the game's engine…")
	v, err := g.check(ctx)
	if err != nil {
		if wasErr != nil {
			_ = os.Remove(override)
		} else {
			_ = writeWhole(override, was)
		}
		return fmt.Errorf("the game does not take the translation and is as it was: %w", err)
	}
	t.report.Notes = append(t.report.Notes, v)
	return nil
}

// check starts the game without a window and with empty saves, and has the
// script say what the game now reads.
func (g *godotGame) check(ctx context.Context) (string, error) {
	tmp, err := os.MkdirTemp("", "ntranslate-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out := filepath.Join(tmp, "check.json")
	cmd := exec.CommandContext(ctx, g.exe, "--headless")
	cmd.Dir = filepath.Dir(g.exe)
	cmd.Env = append(os.Environ(), "NTRANSLATE_CHECK="+filepath.ToSlash(out), "APPDATA="+tmp, "XDG_DATA_HOME="+tmp)
	said, runErr := cmd.CombinedOutput()
	var v struct {
		Patched      bool
		Files, Texts int
		Shown        int
		Bad          []string
	}
	if err := readJSON(out, &v); err != nil {
		return "", errors.Join(fmt.Errorf("it did not load the script: %.1500s", said), runErr)
	}
	if !v.Patched || len(v.Bad) > 0 {
		return "", fmt.Errorf("data not taken: %s", strings.Join(v.Bad, "; "))
	}
	return fmt.Sprintf("the game's engine loads it: %d files of data, %d of %d other texts", v.Files, v.Shown, v.Texts), nil
}
