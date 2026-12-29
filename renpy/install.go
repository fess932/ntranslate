package renpy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/image/font/sfnt"
)

const (
	language = "russian"
	mark     = "@@NT@@"
	// switchName turns the translation on; it also marks the folder as ours.
	switchName = "ntranslate_switch.rpy"
)

func folder(dir string) string { return filepath.Join(dir, "game", "tl", language) }

func isOurs(dir string) bool {
	_, err := os.Stat(filepath.Join(folder(dir), switchName))
	return err == nil
}

// install writes the translation into the game and has the engine load it. If
// the engine refuses, the game is put back as it was.
func (t *job) install(ctx context.Context, scenes [][]unit, ui []unit) error {
	t.logf("Writing the translation…")
	dir := folder(t.game.Dir)
	next, old := filepath.Join(t.work, "next"), filepath.Join(t.work, "previous")
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	for i, f := range t.game.Files {
		if body := scriptOf(f, scenes[i]); body != "" {
			if err := put(filepath.Join(next, scriptName(f.Name)), body); err != nil {
				return err
			}
		}
	}
	if err := put(filepath.Join(next, "ntranslate_strings.rpy"), stringsOf(ui)); err != nil {
		return err
	}
	body, err := t.switchOf(next)
	if err != nil {
		return err
	}
	if err := put(filepath.Join(next, switchName), body); err != nil {
		return err
	}

	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	had := false
	if _, err := os.Stat(dir); err == nil {
		if err := os.Rename(dir, old); err != nil {
			return err
		}
		had = true
	}
	back := func() {
		_ = os.RemoveAll(next)
		_ = os.Rename(dir, next)
		if had {
			_ = os.Rename(old, dir)
		}
	}
	if err := os.Rename(next, dir); err != nil {
		back()
		return err
	}
	t.logf("Checking it with the game's engine…")
	v, err := Verify(ctx, t.game.Dir, language)
	if err != nil {
		back()
		return fmt.Errorf("the engine does not accept the translation, the game is as it was (see %s): %w", next, err)
	}
	t.report.Verdict = v
	return nil
}

func put(name, body string) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, []byte("\ufeff"+body), 0o644)
}

// scriptName is where the translation of a script goes, inside our folder
// whatever the name says.
func scriptName(name string) string {
	name = strings.TrimPrefix(path.Clean("/"+name), "/")
	name = strings.TrimSuffix(strings.TrimSuffix(name, path.Ext(name)), "_ren")
	return filepath.FromSlash(name) + ".rpy"
}

func scriptOf(f File, us []unit) string {
	var b strings.Builder
	k := 0
	for _, it := range f.Items {
		var lines []string
		changed := false
		for _, l := range it.Lines {
			if l.What == nil {
				lines = append(lines, l.Code)
				continue
			}
			u := us[k]
			k++
			text := u.en
			if u.ru != "" {
				text = u.ru
			}
			changed = changed || text != u.en
			lines = append(lines, strings.Replace(l.Code, `"`+mark+`"`, say(text), 1))
		}
		if !changed {
			continue
		}
		fmt.Fprintf(&b, "# %s:%d\ntranslate %s %s:\n\n", f.Name, it.Num, language, it.ID)
		for _, l := range lines {
			b.WriteString("    " + l + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func stringsOf(ui []unit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "translate %s strings:\n\n", language)
	any := false
	for _, u := range ui {
		if u.ru == "" || u.ru == u.en {
			continue
		}
		any = true
		fmt.Fprintf(&b, "    # %s\n    old \"%s\"\n    new \"%s\"\n\n", u.where, quote(u.en), quote(u.ru))
	}
	if !any {
		return ""
	}
	return b.String()
}

// say writes text the way a say statement holds it, where a run of spaces
// would otherwise be read as one.
func say(s string) string {
	s = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`).Replace(s)
	var b strings.Builder
	prev := rune(0)
	for _, r := range s {
		if r == ' ' && prev == ' ' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
		prev = r
	}
	return `"` + b.String() + `"`
}

func quote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`,
		"\a", `\a`, "\b", `\b`, "\f", `\f`, "\v", `\v`).Replace(s)
}

// switchOf makes Russian the language of the game, and replaces the fonts
// that would show empty boxes instead of Russian letters.
func (t *job) switchOf(next string) (string, error) {
	var b strings.Builder
	b.WriteString("# Made by ntranslate. Delete the folder tl/" + language + " to have the game in English again.\n\n")
	fmt.Fprintf(&b, "init 999 python:\n    config.language = \"%s\"\n", language)
	var bad []string
	for _, f := range t.game.Fonts {
		if !hasRussian(f.Data) && hasLatin(f.Data) {
			bad = append(bad, f.Name)
		}
	}
	t.report.Fonts = bad
	if len(bad) == 0 {
		return b.String(), nil
	}
	instead := "DejaVuSans.ttf"
	if t.Font != "" {
		raw, err := os.ReadFile(t.Font)
		if err != nil {
			return "", err
		}
		if !hasRussian(raw) {
			return "", fmt.Errorf("the font %s has no Russian letters", t.Font)
		}
		name := "ntranslate_font" + strings.ToLower(filepath.Ext(t.Font))
		if err := os.WriteFile(filepath.Join(next, name), raw, 0o644); err != nil {
			return "", err
		}
		instead = "tl/" + language + "/" + name
	}
	b.WriteString("\n    # These fonts have no Russian letters.\n    for _font in [\n")
	for _, f := range bad {
		fmt.Fprintf(&b, "        \"%s\",\n", quote(f))
	}
	b.WriteString("    ]:\n        for _bold in (False, True):\n            for _italic in (False, True):\n")
	fmt.Fprintf(&b, "                config.font_replacement_map[_font, _bold, _italic] = (\"%s\", _bold, _italic)\n", instead)
	return b.String(), nil
}

func hasRussian(font []byte) bool { return hasLetters(font, "АЖЯабжщъыэюяё") }
func hasLatin(font []byte) bool   { return hasLetters(font, "AZaz") }

func hasLetters(font []byte, letters string) bool {
	var f *sfnt.Font
	var err error
	if bytes.HasPrefix(font, []byte("ttcf")) {
		c, cerr := sfnt.ParseCollection(font)
		if cerr != nil {
			return false
		}
		f, err = c.Font(0)
	} else {
		f, err = sfnt.Parse(font)
	}
	if err != nil {
		return false
	}
	var buf sfnt.Buffer
	for _, r := range letters {
		if g, err := f.GlyphIndex(&buf, r); err != nil || g == 0 {
			return false
		}
	}
	return true
}
