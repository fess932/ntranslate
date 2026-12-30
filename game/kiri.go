package game

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/encoding/japanese"
)

var shiftJIS = japanese.ShiftJIS

// kiriGame is a visual novel on KiriKiri 2 with the KAG scripts. The engine
// reads patch.xp3, patch2.xp3 and so on over its own files, so the
// translation is one more patch and nothing of the game is changed.
type kiriGame struct {
	dir   string
	docs  docs
	files map[string]string // every script in use, by its lower-case name
	named map[string]string // the name as the archive has it
	names map[string]bool   // speakers
}

// errNoEnglish means the game speaks only Japanese.
var errNoEnglish = errors.New("the text of the game is Japanese; only games with an English patch can be translated")

func openKiri(dir string) engine {
	if _, err := os.Stat(filepath.Join(dir, "data.xp3")); err != nil {
		return nil
	}
	return &kiriGame{dir: dir}
}

func (g *kiriGame) work() string { return filepath.Join(g.dir, "ntranslate") }
func (g *kiriGame) ours() bool   { return g.patch() != "" }

// patch is the name of the archive written before, if any.
func (g *kiriGame) patch() string {
	var m struct{ Patch string }
	if readJSON(filepath.Join(g.work(), "patch.json"), &m) != nil || m.Patch == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(g.dir, m.Patch)); err != nil {
		return ""
	}
	return m.Patch
}

// archives lists the archives in the order the engine lays them over each
// other, without the one written here.
func (g *kiriGame) archives() (list []string, next string) {
	for _, n := range []string{"data", "others", "sysimage", "scenario", "src", "system", "patch"} {
		if _, err := os.Stat(filepath.Join(g.dir, n+".xp3")); err == nil {
			list = append(list, n+".xp3")
		}
	}
	ours := g.patch()
	if len(list) == 0 || list[len(list)-1] != "patch.xp3" {
		return list, "patch.xp3"
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("patch%d.xp3", i)
		if _, err := os.Stat(filepath.Join(g.dir, n)); err != nil || n == ours {
			return list, n
		}
		list = append(list, n)
	}
}

func (g *kiriGame) read(context.Context) (*Game, error) {
	g.files, g.named, g.names, g.docs = map[string]string{}, map[string]string{}, map[string]bool{}, nil
	list, _ := g.archives()
	for _, a := range list {
		if err := g.load(filepath.Join(g.dir, a)); err != nil {
			return nil, err
		}
	}
	game := &Game{Title: filepath.Base(g.dir)}
	latin, kana := 0, 0
	for _, name := range g.scripts() {
		src := g.files[name]
		var d *doc
		if path.Ext(name) == ".ks" {
			d = g.readKAG(g.named[name], src)
		} else {
			d = readTJS(g.named[name], src)
		}
		if len(d.lits) == 0 {
			continue
		}
		var keep []literal
		for _, l := range d.lits {
			if japaneseText(l.value) {
				kana++
				continue
			}
			latin++
			keep = append(keep, l)
		}
		if d.lits = keep; len(keep) > 0 {
			g.docs = append(g.docs, d)
		}
	}
	if kana > latin {
		return nil, errNoEnglish
	}
	g.docs.list(game)
	return game, nil
}

func (g *kiriGame) load(archive string) error {
	es, f, err := readXp3File(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, e := range es {
		name := strings.ToLower(path.Base(strings.ReplaceAll(e.name, "\\", "/")))
		if ext := path.Ext(name); ext != ".ks" && ext != ".tjs" {
			continue
		}
		raw, err := readXp3(f, e)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(archive), err)
		}
		s, err := kiriText(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", e.name, err)
		}
		g.files[name], g.named[name] = s, path.Base(strings.ReplaceAll(e.name, "\\", "/"))
	}
	return nil
}

func (g *kiriGame) scripts() []string {
	var out []string
	for n := range g.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func japaneseText(s string) bool {
	s = kagTag.ReplaceAllString(s, "")
	n := 0
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) && r != 'ー' {
			n++
		}
	}
	return n > 0 && n*5 > utf8.RuneCountInString(s)
}

var (
	kagTag     = regexp.MustCompile(`\[(?:[^\[\]"']|"[^"]*"|'[^']*')*\]`)
	kagSpeaker = regexp.MustCompile(`^\[\w+\s[^\]]*\bname\s*=\s*"([^"]+)"`)
	kagLabel   = regexp.MustCompile(`\btext\s*=\s*("[^"&][^"]*")`)
	kagBreak   = regexp.MustCompile(`\s*\[r\]\s*`)
	kagEffect  = regexp.MustCompile(`^\[(?:ef|macro|eval|if|elsif|image|position|se|bgm|bg|ev|char)\b`)
	wide       = strings.NewReplacer("　", " ", "。", ".", "、", ", ", "！", "!", "？", "?", "，", ", ", "．", ".", "ー", "~", "〜", "~", "～", "~", "：", ":", "（", "(", "）", ")", "……", "…", "っ", "", "・", "-")
	spaces     = regexp.MustCompile(` {2,}`)
	dots       = regexp.MustCompile(`([.!?…])\.$`)
)

// kagEnglish is a line as an English book has it; fan patches keep Japanese
// punctuation.
func kagEnglish(s string) string {
	s = kagBreak.ReplaceAllString(s, " ")
	s = wide.Replace(s)
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if strings.HasPrefix(s, "「") || strings.HasPrefix(s, "『") {
		s = s[len("「"):]
	}
	if n := len(s) - len("」"); strings.HasSuffix(s, "」") && !strings.Contains(s, "「") || strings.HasSuffix(s, "』") && !strings.Contains(s, "『") {
		s = strings.TrimSpace(s[:n])
	}
	return dots.ReplaceAllString(s, "$1")
}

// readKAG finds the lines and choices of a script. A line of a script is a
// comment (;), a label (*), a command (@ or [..]) or text.
func (g *kiriGame) readKAG(name, src string) *doc {
	d := &doc{name: name, src: src, talk: true, quote: kagQuote}
	if strings.Contains(src, "[macro ") {
		return d
	}
	who, at, inScript := "", 0, false
	open := -1 // the literal a following line of text belongs to
	for _, line := range strings.SplitAfter(src, "\n") {
		from := at
		at += len(line)
		bare := strings.TrimSpace(line)
		switch {
		case strings.Contains(bare, "[iscript]"), strings.HasPrefix(bare, "@iscript"):
			inScript = true
		case strings.Contains(bare, "[endscript]"), strings.HasPrefix(bare, "@endscript"):
			inScript = false
			continue
		}
		if inScript || bare == "" || strings.HasPrefix(bare, ";") {
			continue
		}
		if bare[0] == '*' || bare[0] == '@' {
			open = -1
			continue
		}
		if m := kagSpeaker.FindStringSubmatch(bare); m != nil && !kagEffect.MatchString(bare) {
			who = m[1]
			if strings.EqualFold(who, "narration") || strings.EqualFold(who, "narrator") {
				who = ""
			} else {
				g.names[who] = true
			}
		}
		// Tags before and after the text stay where they are.
		lead := len(line) - len(strings.TrimLeft(line, " \t"))
		start, end := from+lead, from+len(strings.TrimRight(line, " \t\r\n"))
		for {
			m := kagTag.FindStringIndex(src[start:end])
			if m == nil || m[0] != 0 {
				break
			}
			tag := src[start : start+m[1]]
			if l := kagLabel.FindStringSubmatchIndex(tag); l != nil && strings.Contains(tag, "link") {
				d.add(literal{from: start + l[2], to: start + l[3], quote: '"', value: kagEnglish(tag[l[2]+1 : l[3]-1])}, "#choice")
			}
			open = -1
			start += m[1]
		}
		for {
			tail := kagTag.FindAllStringIndex(src[start:end], -1)
			if len(tail) == 0 || tail[len(tail)-1][1] != end-start {
				break
			}
			end = start + tail[len(tail)-1][0]
		}
		if start >= end {
			continue
		}
		text := kagEnglish(src[start:end])
		if !sayable(text) {
			open = -1
			continue
		}
		if open >= 0 {
			l := &d.lits[open]
			l.to, l.value = end, kagEnglish(src[l.from:l.from]+l.value+" "+text)
			l.pieces[0].to = len(l.value)
			continue
		}
		open = len(d.lits)
		d.add(literal{from: start, to: end, value: text}, who)
		if end < from+len(strings.TrimRight(line, " \t\r\n")) {
			open = -1
		}
	}
	return d
}

func (d *doc) add(l literal, who string) {
	l.pieces = []piece{{to: len(l.value), who: who}}
	d.lits = append(d.lits, l)
}

func kagQuote(q byte, s string) string {
	if q == '"' {
		return `"` + strings.NewReplacer(`"`, "”", "[", "(", "]", ")").Replace(s) + `"`
	}
	return kagLayout.wrap(s)
}

var (
	tjsCall  = regexp.MustCompile(`\b(?:askYesNo|KAGMenuItem|System\.inform)\([^;{}\n]*(?:\n[^;{}\n]*)?\)`)
	tjsWords = regexp.MustCompile(`"[^"\\]*"`)
	menuKey  = regexp.MustCompile(`\s*\(&\w\)[ .…]*$`)
	codeWord = regexp.MustCompile(`^[a-z]\w*$`)
)

// readTJS finds the menus and questions of the engine's scripts.
func readTJS(name, src string) *doc {
	d := &doc{name: name, src: src, quote: func(_ byte, s string) string { return `"` + strings.ReplaceAll(s, `"`, "”") + `"` }}
	for _, c := range tjsCall.FindAllStringIndex(src, -1) {
		if strings.HasPrefix(strings.TrimSpace(src[strings.LastIndexByte(src[:c[0]], '\n')+1:]), "//") {
			continue
		}
		for _, m := range tjsWords.FindAllStringIndex(src[c[0]:c[1]], -1) {
			l := literal{from: c[0] + m[0], to: c[0] + m[1], value: src[c[0]+m[0]+1 : c[0]+m[1]-1]}
			end := len(l.value)
			if k := menuKey.FindStringIndex(l.value); k != nil {
				end = k[0]
			}
			if sayable(l.value[:end]) && l.value[0] != '&' && l.value[0] != ' ' && !codeWord.MatchString(l.value) {
				l.pieces = []piece{{to: end}}
				d.lits = append(d.lits, l)
			}
		}
	}
	return d
}

// layout is the box the lines are shown in; the engine breaks lines anywhere,
// even inside a word, so the breaks are put here.
type layout struct {
	width, height int
	size, spacing int
	faces         map[int]font.Face
}

var kagLayout = &layout{width: 880, height: 102, size: 27, spacing: 7}

// kiriFont is a font of Windows with narrow Russian letters: those of the
// usual MS Gothic are as wide as hieroglyphs.
const kiriFont = "Yu Gothic UI"

func (l *layout) advance(size int, s string) int {
	f := l.faces[size]
	if f == nil {
		n := 0
		for _, r := range s {
			if r > 0x2E80 {
				n += size
			} else {
				n += size * 3 / 5
			}
		}
		return n
	}
	n := 0
	for _, r := range s {
		a, ok := f.GlyphAdvance(r)
		if !ok {
			a = fixed.I(size)
		}
		n += a.Ceil()
	}
	return n
}

// load reads the font to measure lines with; without it widths are guessed.
func (l *layout) load() {
	if l.faces != nil {
		return
	}
	l.faces = map[int]font.Face{}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", "YuGothB.ttc"))
	if err != nil {
		return
	}
	c, err := opentype.ParseCollection(raw)
	if err != nil {
		return
	}
	for i := range c.NumFonts() {
		f, err := c.Font(i)
		if err != nil {
			continue
		}
		if n, _ := f.Name(nil, 1); !strings.HasPrefix(n, kiriFont) {
			continue
		}
		for size := smallest; size <= l.size; size++ {
			if face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(size), DPI: 72}); err == nil {
				l.faces[size] = face
			}
		}
		return
	}
}

const smallest = 18

// measure takes the narrowest box for text the scripts set up.
func (l *layout) measure(files map[string]string) {
	num := func(s, key string) int {
		m := regexp.MustCompile(`\b` + key + `\s*=\s*"?(\d+)`).FindStringSubmatch(s)
		if m == nil {
			return -1
		}
		n := 0
		_, _ = fmt.Sscan(m[1], &n)
		return n
	}
	config := files["config.tjs"]
	if n := num(config, "defaultFontSize"); n > 0 {
		l.size = n
	}
	if n := num(config, "defaultLineSpacing"); n >= 0 {
		l.spacing = n
	}
	screen, spare := num(config, "scWidth"), max(0, num(config, "marginRCh"))
	width, height := 0, 0
	for name, src := range files {
		if path.Ext(name) != ".ks" {
			continue
		}
		for _, line := range strings.Split(src, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "[position ") {
				continue
			}
			w, ml, mr := num(line, "width"), num(line, "marginl"), num(line, "marginr")
			h, mt, mb := num(line, "height"), num(line, "margint"), num(line, "marginb")
			if w < screen*3/4 || min(ml, mr, h, mt, mb) < 0 || h-mt-mb < 2*l.size {
				continue
			}
			if in := w - ml - mr - spare*l.size; in > screen/3 && (width == 0 || in < width) {
				width = in
			}
			if in := h - mt; height == 0 || in < height {
				height = in
			}
		}
	}
	if width > 0 {
		l.width, l.height = width, height
	}
}

// wrap breaks a line between words, and makes the letters smaller when it
// does not fit into the box.
func (l *layout) wrap(s string) string {
	l.load()
	var lines []string
	size := l.size
	for ; ; size-- {
		lines = lines[:0]
		line, wide := "", 0
		for _, w := range strings.Fields(s) {
			n := l.advance(size, w)
			if line != "" && wide+l.advance(size, " ")+n > l.width {
				lines = append(lines, line)
				line, wide = "", 0
			}
			if line != "" {
				line += " "
				wide += l.advance(size, " ")
			}
			line += w
			wide += n
		}
		lines = append(lines, line)
		if len(lines)*(size+l.spacing) <= l.height || size <= smallest {
			break
		}
	}
	out := strings.Join(lines, "[r]")
	switch {
	case size != l.size:
		out = fmt.Sprintf("[font size=%d]%s", size, out)
	case out != "" && strings.ContainsAny(out[:1], "*;@\t"):
		out = `[ch text="` + out[:1] + `"]` + out[1:]
	}
	return out
}

// kagJapanese are questions of the engine that English patches forget.
var kagJapanese = strings.NewReplacer(
	`"確認"`, `"Подтверждение"`,
	"クイックセーブします。よろしいですか ?", "Сделать быстрое сохранение?",
	"クイックロードします。よろしいですか ?", "Загрузить быстрое сохранение?",
	"クイックロードします。よろしいですか？", "Загрузить быстрое сохранение?",
	"セーブデータを上書きしますか？", "Перезаписать сохранение?",
	"ゲームを終了しますか？", "Выйти из игры?",
	"'Data No. ' +", "'Загрузить сохранение ' +",
	"' をロードしますか？'", "'?'",
	"ＭＳ ゴシック", kiriFont,
)

var (
	shownName = regexp.MustCompile(`(\[ch\s[^\]]*?text\s*=\s*)"?&mp\.name"?`)
	emptyName = regexp.MustCompile(`(\[emb\s[^\]]*?exp\s*=\s*)"?mp\.name"?`)
)

func (g *kiriGame) write(_ context.Context, t *job, scenes [][]unit, ui []unit) error {
	t.logf("Writing the translation…")
	kagLayout.measure(g.files)
	files := map[string]string{}
	if err := g.docs.render(scenes, dictionary(ui), func(d *doc, body string) error {
		files[strings.ToLower(d.name)] = body
		return nil
	}); err != nil {
		return err
	}
	for _, name := range g.scripts() {
		body, ok := files[name]
		if !ok {
			body = g.files[name]
		}
		body = kagJapanese.Replace(body)
		body = shownName.ReplaceAllString(body, `$1"&ntName(mp.name)"`)
		body = emptyName.ReplaceAllString(body, `$1"ntName(mp.name)"`)
		if name == "afterinit.tjs" {
			body += g.nameScript(t.cast)
		}
		files[name] = body
	}
	if _, ok := files["afterinit.tjs"]; !ok {
		files["afterinit.tjs"], g.named["afterinit.tjs"] = g.nameScript(t.cast), "AfterInit.tjs"
	}
	raw := map[string][]byte{}
	var names []string
	for name, body := range files {
		if body != g.files[name] {
			raw[g.named[name]] = toUTF16(body)
			names = append(names, g.named[name])
		}
	}
	sort.Strings(names)
	_, patch := g.archives()
	if err := writeWhole(filepath.Join(g.dir, patch), writeXp3(raw, names)); err != nil {
		return err
	}
	if err := writeWhole(filepath.Join(g.work(), "patch.json"), []byte(mustJSON(map[string]string{"patch": patch}))); err != nil {
		return err
	}
	t.report.Notes = append(t.report.Notes, fmt.Sprintf("The translation is in %s; delete it to undo.", patch))
	if strings.ContainsFunc(g.dir, func(r rune) bool { return r > 127 && !unicode.Is(unicode.Cyrillic, r) }) {
		t.report.Notes = append(t.report.Notes, "KiriKiri does not start from a folder with Japanese letters in its path: rename the folder.")
	}
	return nil
}

// nameScript gives the function that shows the speakers' names in Russian; the
// scripts compare the names as they are, so those stay.
func (g *kiriGame) nameScript(c Cast) string {
	var names []string
	for n := range g.names {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("\n\n// ntranslate\nglobal.ntNames = %[")
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		ru := c[n].RU
		if ru == "" {
			ru = n
		}
		fmt.Fprintf(&b, "%q => %q", n, ru)
	}
	b.WriteString("];\nfunction ntName(n) { return ntNames[n] !== void ? ntNames[n] : n; }\n")
	fmt.Fprintf(&b, "kag.chDefaultFace = %q;\nkag.setMessageLayerUserFont();\n", kiriFont)
	return b.String()
}
