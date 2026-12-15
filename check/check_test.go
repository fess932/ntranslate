package check

import (
	"strings"
	"testing"

	"github.com/fess932/ntranslate/glossary"
)

func joined(ps []Problem) string {
	var b []string
	for _, p := range ps {
		b = append(b, p.String())
	}
	return strings.Join(b, "\n")
}

func TestCleanTranslationPasses(t *testing.T) {
	src := []string{
		"Additionally, his left hand held an S&W SD9 with an attached trace light, which Felix Ariel used to play with his kittens.",
		"*SPLASH*",
		`"THROW HIM IN THE DUNGEON!"`,
		"---",
		"* * *",
	}
	out := []string{
		"Кроме того, в левой руке он держал S&W SD9 с тактическим фонарём, которым Феликс Ариэль обычно играл со своими котятами.",
		"*ПЛЮХ*",
		"— БРОСЬТЕ ЕГО В ТЕМНИЦУ!",
		"— — —",
		"* * *",
	}
	terms := []glossary.Entry{{Source: "Felix Ariel", Target: "Феликс Ариэль"}}
	if ps := Translation(src, out, terms); len(ps) > 0 {
		t.Fatalf("unexpected problems:\n%s", joined(ps))
	}
}

func TestFaultsAreCaught(t *testing.T) {
	src := []string{
		"His brown crew-cut hair and light-tanned skin came from his parents, and Felix Ariel was proud of it all.",
		"The king, enraged, changed his mind and shouted at the knights in the hall.",
		"Felix smiled.",
	}
	out := []string{
		"Его каштановые волосы с короткой стрижкой «crew cut» достались ему от родителей, и Феликс Арьел этим гордился.",
		"Король передумал. 国王 —",
		"Феликс улыбнулся.",
	}
	terms := []glossary.Entry{{Source: "Felix Ariel", Target: "Феликс Ариэль"}}
	got := joined(Translation(src, out, terms))
	for _, want := range []string{
		"paragraph 1: English left untranslated: crew, cut",
		`paragraph 1: glossary: "Felix Ariel" must be translated as "Феликс Ариэль"`,
		"paragraph 2: contains Chinese",
		"paragraph 2: translation is much shorter",
		"paragraph 2: ends with a dangling dash",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "paragraph 3") {
		t.Errorf("paragraph 3 is fine:\n%s", got)
	}
}

func TestParagraphCountMismatch(t *testing.T) {
	ps := Translation([]string{"a", "b"}, []string{"а"}, nil)
	if len(ps) != 1 || !strings.Contains(ps[0].Text, "exactly 2 paragraphs, got 1") {
		t.Fatalf("got %v", ps)
	}
}

func TestASpeechCutOffInTheOriginalMayEndWithADash(t *testing.T) {
	src := []string{`The guard sneered, "Know your place, pup! Otherwise—"`, "He stopped mid-"}
	out := []string{"Охранник усмехнулся: — Знай своё место, щенок! Иначе —", "Он остановился на полу —"}
	ps := Translation(src, out, nil)
	if len(ps) != 0 {
		t.Errorf("a cut-off line was flagged:\n%s", joined(ps))
	}
	if ps := Translation([]string{"He left."}, []string{"Он ушёл —"}, nil); len(ps) != 1 {
		t.Errorf("a dash the original does not have was not flagged: %v", ps)
	}
}

func TestLengthOfARussianTranslationOfChinese(t *testing.T) {
	src := strings.Repeat("林动走出了青阳镇，回头看了一眼熟悉的街道。", 4)
	fine := strings.Repeat("Линь Дун вышел из посёлка Цинъян и оглянулся на знакомые улицы. ", 4)
	if _, off := lengthOff(src, fine); off {
		t.Fatal("a normal translation of Chinese flagged as too long")
	}
	if _, off := lengthOff(src, "Линь Дун ушёл."); !off {
		t.Fatal("a translation that lost most of the Chinese passed")
	}
}
