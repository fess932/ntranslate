package game

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/image/font"
)

func textsOf(d *doc) (out []string) {
	d.texts(func(_ int, p piece, s string) { out = append(out, p.who+"|"+s) })
	return out
}

const script = "import x from './some file.js'; // It's \"fine\"\n" +
	"const re = /['\"]/g, n = a / b / c;\n" +
	"export const D = { talk: { with: 'anna', image: 'Img One.png', script: [\n" +
	"  'mara(laughing): It\\'s you. {voice:fHey}',\n" +
	"  { choose: [['Say yes.', 'Good boy.'], { text: 'Leave now.', then: ['Oh. Fine.'] }] },\n" +
	"  'notify Rain taps the window.', 'anna -> home.sofa',\n" +
	"]}};\n" +
	"if (name === 'Some Name') throw new Error(`Bad name ${name}`);\n" +
	"el.innerHTML = `<button class=\"Big Red\" title=\"Close it.\"><b>Go home now.</b></button>`;\n"

func TestWithPartsKeys(t *testing.T) {
	d, err := readJS("story.js", "withParts('CONDITIONS', BASE); withParts('DIALOGS', { text: 'Good morning.' });", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := textsOf(d); len(got) != 1 || !strings.HasSuffix(got[0], "|Good morning.") {
		t.Fatalf("unexpected translatable strings: %q", got)
	}
}

func TestReadJS(t *testing.T) {
	d, err := readJS("a.js", script, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"mara|It's you.", "player|Say yes.", "anna|Good boy.", "player|Leave now.", "anna|Oh. Fine.", "anna|Rain taps the window.",
		"anna|Close it.", "anna|Go home now."}
	if got := textsOf(d); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := d.translated(func(int, string) string { return "" }); got != script {
		t.Errorf("changed without a translation:\n%s", got)
	}
	out := d.translated(func(_ int, s string) string { return "Да'\"`${}: " + s })
	if shapeOf(out) != shapeOf(script) {
		t.Errorf("another program:\n%s", out)
	}
	for _, s := range []string{"'mara(laughing): Да\\'\"`${}: It\\'s you. {voice:fHey}'", "class=\"Big Red\" title=\"Да'\"\\`\\${}: Close it.\">"} {
		if !strings.Contains(out, s) {
			t.Errorf("no %s in\n%s", s, out)
		}
	}
}

func TestTemplatesKeepTheirExpressions(t *testing.T) {
	src := "x = `You owe ${who ? `the ${'Big Boss'} here.` : 1} $${n}. Pay up.`"
	d, err := readJS("a.js", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := d.translated(func(_ int, s string) string {
		return map[string]string{"You owe {v1} ${v2}. Pay up.": "Долг ${v2}: {v1}.", "the {v1} here.": "тут {v1}.", "Big Boss": "Босс"}[s]
	})
	if want := "x = `Долг \\$${n}: ${who ? `тут ${'Босс'}.` : 1}.`"; out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

func TestNamesInPlaceOfVariables(t *testing.T) {
	src := "a = 'Talk to {anna} now.'; b = '{anna} is {mood}.'"
	d, err := readJS("a.js", src, map[string]string{"{anna}": "Anna"})
	if err != nil {
		t.Fatal(err)
	}
	out := d.translated(func(_ int, s string) string {
		return map[string]string{"Talk to Anna now.": "Поговори с Анной."}[s]
	})
	if want := "a = 'Поговори с Анной.'; b = '{anna} is {mood}.'"; out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

func TestBadJSIsRefused(t *testing.T) {
	for _, s := range []string{"a = 'x", "a = `x${y`", "/* a"} {
		if _, err := readJS("a.js", s, nil); err == nil {
			t.Errorf("%s: read", s)
		}
	}
}

func TestReadJSONDoc(t *testing.T) {
	src := `{"id": "The Big One", "n": [1, {"speaker": "airi", "text": "Are you \"okay\" now?", "k": null}], "title": "Day Off", "sprite_folder": "res://a b c/", "description": "A nice day out."}`
	d, labels, err := readJSONDoc("a.json", src)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := textsOf(d), []string{`airi|Are you "okay" now?`, "|Day Off", "|A nice day out."}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	if len(labels) != 0 {
		t.Errorf("labels %q", labels)
	}
	out := d.translated(func(i int, _ string) string {
		return []string{`Ты "в порядке"?`, "", "Хороший день."}[i]
	})
	if want := strings.NewReplacer(`Are you \"okay\" now?`, `Ты \"в порядке\"?`, "A nice day out.", "Хороший день.").Replace(src); out != want {
		t.Errorf("%s", out)
	}
}

func TestPck(t *testing.T) {
	files := map[string][]byte{"a/b.json": []byte(`{"x": 1}`), "c.txt": bytes.Repeat([]byte("z"), 100)}
	raw := writePck(files, []string{"a/b.json", "c.txt"})
	inside := append([]byte("MZ program "), raw...)
	inside = binary.LittleEndian.AppendUint64(inside, uint64(len(raw)))
	inside = append(inside, "GDPC"...)
	for name, body := range map[string][]byte{"alone.pck": raw, "in.exe": inside} {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		a, err := openPck(p)
		if err != nil || a == nil {
			t.Fatal(name, err)
		}
		if len(a.names) != 2 {
			t.Errorf("%s: %q", name, a.names)
		}
		// Without the flag for it, offsets are from the start of the file.
		for n, want := range files {
			if got, err := a.read(n); name == "alone.pck" && (err != nil || !bytes.Equal(got, want)) {
				t.Errorf("%s: %q %v", n, got, err)
			}
		}
		_ = a.file.Close()
	}
}

func TestReadsAsText(t *testing.T) {
	for s, want := range map[string]bool{
		"Save": true, "Your Coins: ": true, "Page %d": true, "You are here.": true, "OK": true, "what now?": true,
		"res://a/B c.png": false, "MainMenu": false, "idle": false, "user_id": false, "Ты где?": false, "A": false, "home.sofa": false,
	} {
		if readsAsText(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

const kag = "; a comment\r\n*start|Day one\r\n[cn name=\"Risa\" voice=\"r_01\"]\r\n「Good morning。[r]Did you sleep？」\r\n[en]\r\n*save|\r\n" +
	"[cn name=\"Narration\"]\r\n　She smiled。\r\n[en]\r\n[select link=\"0\" text=\"Go home。\" target=\"*home\"]\r\n[iscript]\r\nvar a = 1;\r\n[endscript]\r\n"

func TestReadKAG(t *testing.T) {
	g := &kiriGame{names: map[string]bool{}}
	d := g.readKAG("a.ks", kag)
	if got, want := strings.Join(textsOf(d), "\n"), "Risa|Good morning. Did you sleep?\n|She smiled.\n#choice|Go home."; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	body := d.translated(func(i int, _ string) string {
		return []string{"*зевает* Доброе утро.", "Она улыбнулась.", "Домой."}[i]
	})
	for _, want := range []string{"[ch text=\"*\"]зевает* Доброе утро.\r\n[en]", "\r\nОна улыбнулась.\r\n[en]", `text="Домой." target="*home"`, "*save|", "var a = 1;"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	if d.translated(func(int, string) string { return "" }) != kag {
		t.Error("a script without a translation must stay as it was")
	}
}

func TestWrapFits(t *testing.T) {
	l := &layout{width: 500, height: 102, size: 27, spacing: 7, faces: map[int]font.Face{}}
	long := strings.Repeat("слово ", 40)
	out := l.wrap(long)
	if !strings.HasPrefix(out, "[font size=") {
		t.Errorf("a long line must get smaller letters: %s", out)
	}
	if strings.ReplaceAll(kagTag.ReplaceAllString(strings.ReplaceAll(out, "[r]", " "), ""), "  ", " ") != strings.TrimSpace(long) {
		t.Errorf("words are lost: %s", out)
	}
}

func TestXp3(t *testing.T) {
	files := map[string][]byte{"a.ks": toUTF16("привет"), "b.tjs": []byte("x")}
	raw := writeXp3(files, []string{"a.ks", "b.tjs"})
	es, err := listXp3(bytes.NewReader(raw))
	if err != nil || len(es) != 2 {
		t.Fatal(es, err)
	}
	for _, e := range es {
		b, err := readXp3(bytes.NewReader(raw), e)
		if err != nil || !bytes.Equal(b, files[e.name]) {
			t.Errorf("%s: %q, %v", e.name, b, err)
		}
	}
	if s, err := kiriText([]byte{0xFE, 0xFE, 1, 0xFF, 0xFE, 0x92, 0x00}); err != nil || s != "a" {
		t.Errorf("scrambled text: %q, %v", s, err)
	}
}
