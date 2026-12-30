package game

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
