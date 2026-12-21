package source

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fess932/novelkit/markup"
	"github.com/fess932/novelkit/novel"

	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/translate"
)

type fakeSource struct {
	authors  []string
	chapters []novel.ChapterInfo
	fetched  []int
	junk     string
}

func (f *fakeSource) clean(h string) markup.HTML {
	if f.junk != "" {
		h = strings.ReplaceAll(h, f.junk, "")
	}
	return markup.HTML(h)
}

func (f *fakeSource) ID() string                                           { return "fake" }
func (f *fakeSource) Supports(string) bool                                 { return true }
func (f *fakeSource) ParseRef(string) (string, bool)                       { return "book", true }
func (f *fakeSource) Search(context.Context, string) ([]novel.Book, error) { return nil, nil }
func (f *fakeSource) Fetch(context.Context, string) ([]byte, string, error) {
	return nil, "", novel.ErrNotFound
}
func (f *fakeSource) DecodeChapter(raw []byte) (*novel.Chapter, error) {
	return &novel.Chapter{Content: f.clean(string(raw)), Raw: raw}, nil
}
func (f *fakeSource) Book(context.Context, string) (*novel.Book, error) {
	return &novel.Book{ID: "book", Title: "Florida Man", Language: "en", Description: "<p>A man.</p>", Authors: f.authors}, nil
}
func (f *fakeSource) Chapters(context.Context, string, string) ([]novel.ChapterInfo, error) {
	return append([]novel.ChapterInfo(nil), f.chapters...), nil
}
func (f *fakeSource) Chapter(_ context.Context, _, _ string, ci novel.ChapterInfo) (*novel.Chapter, error) {
	f.fetched = append(f.fetched, ci.Index)
	h := "<p>" + ci.Name + "</p><p>He walked " + ci.Number + ". Read on site.com</p>"
	return &novel.Chapter{Info: ci, Content: f.clean(h), Raw: []byte(h)}, nil
}

type echoModel struct{}

func (echoModel) JSON(_ context.Context, _, user string, _ map[string]any, out any) (llm.Usage, error) {
	if names, ok := strings.CutPrefix(user, "Names:\n"); ok {
		var src []string
		if err := json.Unmarshal([]byte(names), &src); err != nil {
			return llm.Usage{}, err
		}
		for k, s := range src {
			src[k] = "en " + s
		}
		raw, _ := json.Marshal(map[string]any{"names": src})
		return llm.Usage{}, json.Unmarshal(raw, out)
	}
	i := strings.LastIndex(user, "):\n")
	var src []string
	if err := json.Unmarshal([]byte(user[i+3:]), &src); err != nil {
		return llm.Usage{}, err
	}
	ru := make([]string, len(src))
	for k, s := range src {
		ru[k] = "ру " + strings.NewReplacer("He walked", "Он шёл", "Florida Man", "Флоридский мужик", "A man.", "Мужик.").Replace(s)
	}
	raw, _ := json.Marshal(map[string]any{"paragraphs": ru})
	return llm.Usage{}, json.Unmarshal(raw, out)
}

func newTranslated(t *testing.T, n int) (*Translated, *fakeSource) {
	f := &fakeSource{}
	for i := 1; i <= n; i++ {
		num := string(rune('0' + i))
		f.chapters = append(f.chapters, novel.ChapterInfo{ID: "chapter-" + num, Index: i, Number: num, Name: "Part " + num})
	}
	return Wrap(f, t.TempDir(), translate.New(echoModel{})), f
}

func TestChaptersGrowOneTranslationAtATime(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 3)

	list, _ := tr.Chapters(ctx, "book", "")
	if len(list) != 0 {
		t.Fatalf("nothing translated yet, got %d chapters", len(list))
	}
	ci, err := tr.Next(ctx, "book", "", 0, 0)
	if err != nil || ci == nil || ci.Index != 1 {
		t.Fatalf("next: %v %v", ci, err)
	}
	list, _ = tr.Chapters(ctx, "book", "")
	if len(list) != 1 || list[0].Name != "ру Part 1" {
		t.Fatalf("got %+v", list)
	}
	ch, err := tr.Chapter(ctx, "book", "", list[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := ch.Content.PlainText(); !strings.Contains(got, "ру Он шёл 1.") || strings.Contains(got, "Part") {
		t.Fatalf("chapter text %q", got)
	}
	if _, err := tr.Chapter(ctx, "book", "", f.chapters[1]); err == nil {
		t.Fatal("an untranslated chapter must not be served")
	}

	b, _ := tr.Book(ctx, "book")
	if b.Title != "ру Флоридский мужик" || b.OriginalTitle != "Florida Man" || b.Language != "ru" {
		t.Fatalf("book %+v", b)
	}
	if b.Description != "ру Мужик." {
		t.Fatalf("description %q, want plain text", b.Description)
	}

	before := len(f.fetched)
	for range 2 {
		if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if ci, _ := tr.Next(ctx, "book", "", 0, 0); ci != nil {
		t.Fatalf("all done, yet next is %v", ci)
	}
	if len(f.fetched)-before != 2 {
		t.Fatalf("each chapter is downloaded once, fetched %v", f.fetched)
	}
	p, _ := tr.Progress(ctx, "book", "", 0, 0)
	if p.Translated != 3 || p.Total != 3 || p.Next != 0 {
		t.Fatalf("progress %+v", p)
	}
}

func TestRangeStartsLaterButKeepsPositions(t *testing.T) {
	ctx := context.Background()
	tr, _ := newTranslated(t, 4)
	ci, err := tr.Next(ctx, "book", "", 3, 0)
	if err != nil || ci.Index != 3 {
		t.Fatalf("next: %v %v", ci, err)
	}
	list, _ := tr.Chapters(ctx, "book", "")
	if len(list) != 3 || list[2].Index != 3 {
		t.Fatalf("positions must match the original: %+v", list)
	}
}

func TestARangeAfterAGapStillListsItsChapters(t *testing.T) {
	ctx := context.Background()
	ts, _ := newTranslated(t, 60)
	for _, r := range [][2]int{{1, 3}, {50, 52}} {
		for range r[1] - r[0] + 1 {
			if _, err := ts.Next(ctx, "book", "", r[0], r[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := ts.Progress(ctx, "book", "", 50, 0); err != nil {
		t.Fatal(err)
	}
	list, _ := ts.Chapters(ctx, "book", "")
	if len(list) != 52 {
		t.Fatalf("from 50: list ends at %d, want 52", len(list))
	}
	if _, err := ts.Progress(ctx, "book", "", 1, 0); err != nil {
		t.Fatal(err)
	}
	list, _ = ts.Chapters(ctx, "book", "")
	if len(list) != 3 {
		t.Fatalf("from 1: list ends at %d, want 3", len(list))
	}
}

func TestDescriptionStoredAsHTMLComesBackPlain(t *testing.T) {
	got := plainDescription("<p>Первый &amp; абзац.\nСтрока.</p><p>Второй.</p>")
	if want := "Первый & абзац.\nСтрока.\n\nВторой."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := plainDescription("Уже текст."); got != "Уже текст." {
		t.Fatalf("plain text changed: %q", got)
	}
}

type prefixModel string

func (m prefixModel) JSON(ctx context.Context, sys, user string, schema map[string]any, out any) (llm.Usage, error) {
	if _, ok := schema["properties"].(map[string]any)["paragraphs"]; !ok {
		return echoModel{}.JSON(ctx, sys, user, schema, out)
	}
	i := strings.LastIndex(user, "):\n")
	var src []string
	if err := json.Unmarshal([]byte(user[i+3:]), &src); err != nil {
		return llm.Usage{}, err
	}
	for k := range src {
		src[k] = string(m) + " " + src[k]
	}
	raw, _ := json.Marshal(map[string]any{"paragraphs": src})
	return llm.Usage{}, json.Unmarshal(raw, out)
}

func TestRetranslateServesTheOldTextUntilTheNewIsWritten(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 3)
	for range 2 {
		if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.Retranslate("book", "", f.chapters[2]); !errors.Is(err, ErrNotTranslated) {
		t.Fatalf("queueing an untranslated chapter: %v", err)
	}
	if err := tr.Retranslate("book", "", f.chapters[0]); err != nil {
		t.Fatal(err)
	}
	if !tr.IsQueued("book", "", f.chapters[0]) {
		t.Fatal("chapter 1 is not queued")
	}
	p, _ := tr.Progress(ctx, "book", "", 0, 0)
	if p.Queued != 1 || p.Next != 1 || p.Translated != 2 {
		t.Fatalf("progress %+v: the queued chapter must come first", p)
	}
	if list, _ := tr.Chapters(ctx, "book", ""); len(list) != 2 {
		t.Fatalf("a queued chapter must stay listed, got %d chapters", len(list))
	}
	if ch, _ := tr.Chapter(ctx, "book", "", f.chapters[0]); !strings.Contains(ch.Content.PlainText(), "ру Он шёл 1.") {
		t.Fatalf("the old translation is not served while queued: %q", ch.Content.PlainText())
	}

	tr.tr = translate.New(prefixModel("новый"))
	ci, err := tr.Next(ctx, "book", "", 0, 0)
	if err != nil || ci == nil || ci.Index != 1 {
		t.Fatalf("next took %+v, %v; want the queued chapter 1", ci, err)
	}
	if tr.IsQueued("book", "", f.chapters[0]) {
		t.Error("still queued after translating it again")
	}
	if ch, _ := tr.Chapter(ctx, "book", "", f.chapters[0]); !strings.Contains(ch.Content.PlainText(), "новый He walked 1.") {
		t.Errorf("the new translation is not served: %q", ch.Content.PlainText())
	}
	if p, _ := tr.Progress(ctx, "book", "", 0, 0); p.Queued != 0 || p.Next != 3 {
		t.Errorf("after the retranslation, progress %+v", p)
	}
}

func TestRetranslateReadsTheKeptOriginalAndCleansItAgain(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 2)
	if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := tr.Retranslate("book", "", f.chapters[0]); err != nil {
		t.Fatal(err)
	}
	f.junk = " Read on site.com"
	tr.tr = translate.New(prefixModel("новый"))
	if ci, err := tr.Next(ctx, "book", "", 0, 0); err != nil || ci == nil || ci.Index != 1 {
		t.Fatalf("next took %+v, %v", ci, err)
	}
	if len(f.fetched) != 1 {
		t.Errorf("chapters downloaded: %v; a retranslation must read the kept original", f.fetched)
	}
	ch, _ := tr.Chapter(ctx, "book", "", f.chapters[0])
	if text := ch.Content.PlainText(); !strings.Contains(text, "новый He walked 1.") || strings.Contains(text, "site.com") {
		t.Errorf("the cleanup of today was not applied to the kept original: %q", text)
	}
}

func TestLockingAFormQueuesTheChaptersThatUseAnother(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 3)
	f.chapters[0].Name = "Florida Man Returns"
	for range 3 {
		if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := tr.Progress(ctx, "book", "", 0, 0); p.Queued != 0 {
		t.Fatalf("queued %d before anything was locked", p.Queued)
	}
	path := filepath.Join(tr.BookDir("book"), "glossary.json")
	g, err := glossary.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	g.Entries = append(g.Entries, glossary.Entry{Source: "Florida Man", Target: "человек из Флориды", Locked: true})
	if err := g.Save(path); err != nil {
		t.Fatal(err)
	}
	p, err := tr.Progress(ctx, "book", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Queued != 1 || !tr.IsQueued("book", "", f.chapters[0]) {
		t.Fatalf("progress %+v: only chapter 1 says «Флоридский мужик»", p)
	}
	if err := os.Remove(tr.chapterPath("book", "", f.chapters[0]) + queuedSuffix); err != nil {
		t.Fatal(err)
	}
	if p, _ := tr.Progress(ctx, "book", "", 0, 0); p.Queued != 0 {
		t.Errorf("an unchanged glossary queued %d chapters again", p.Queued)
	}
	if n, err := tr.Recheck(ctx, "book", ""); err != nil || n != 1 {
		t.Errorf("an asked-for recheck queued %d, %v; want 1", n, err)
	}
}

type storyModel struct{ users []string }

func (m *storyModel) JSON(ctx context.Context, sys, user string, schema map[string]any, out any) (llm.Usage, error) {
	if _, ok := schema["properties"].(map[string]any)["summary"]; ok {
		return llm.Usage{}, json.Unmarshal([]byte(`{"summary":"Феликс (он) куда-то шёл."}`), out)
	}
	if _, ok := schema["properties"].(map[string]any)["paragraphs"]; ok {
		m.users = append(m.users, user)
	}
	return echoModel{}.JSON(ctx, sys, user, schema, out)
}

func TestAChapterIsTranslatedWithWhatTheOnesBeforeItSettled(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 2)
	m := &storyModel{}
	tr.tr = translate.New(m)
	for range 2 {
		if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	rec, _ := tr.load("book", "", f.chapters[0])
	if rec.Summary != "Феликс (он) куда-то шёл." {
		t.Errorf("chapter 1 kept no summary: %q", rec.Summary)
	}
	second := m.users[len(m.users)-1]
	for _, want := range []string{
		"Story so far:\nФеликс (он) куда-то шёл.",
		"EN: Part 1\nRU: ру Part 1",
		"text just before these paragraphs",
		"EN: He walked 1. Read on site.com\nRU: ру Он шёл 1. Read on site.com",
	} {
		if !strings.Contains(second, want) {
			t.Errorf("chapter 2 is not shown %q:\n%s", want, second)
		}
	}
}

func TestAChapterRecordsWhatTranslatedIt(t *testing.T) {
	tr, f := newTranslated(t, 1)
	tr.Model = "gemma-test"
	if _, err := tr.Next(context.Background(), "book", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	made, ok := tr.MadeBy("book", "", f.chapters[0])
	if !ok || made.Model != "gemma-test" || made.At == "" || made.Translator != translate.Version() {
		t.Errorf("made %+v, %v", made, ok)
	}
}

func TestTheModelsQuotesAroundAChapterNameComeOff(t *testing.T) {
	for _, c := range []struct{ en, ru, want string }{
		{"Florida Man Strikes Again!", "«Человек из Флориды снова в деле!»", "Человек из Флориды снова в деле!"},
		{"Squatter Mistook Parliament for Mansion", "«Сквоттер принял парламент за особняк».", "Сквоттер принял парламент за особняк"},
		{`"Roger That," Said Felix`, "«Принято», — сказал Феликс", "«Принято», — сказал Феликс"},
		{"A «Quote» Inside", "«Цитата» внутри и «ещё»", "«Цитата» внутри и «ещё»"},
	} {
		if got := unquoted(c.en, c.ru); got != c.want {
			t.Errorf("unquoted(%q, %q) = %q, want %q", c.en, c.ru, got, c.want)
		}
	}
}

func TestPrepareTranslatesTheTitleBeforeAnyChapter(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 2)

	if err := tr.Prepare(ctx, "book"); err != nil {
		t.Fatal(err)
	}
	b, _ := tr.Book(ctx, "book")
	if b.Title != "ру Флоридский мужик" || b.Description != "ру Мужик." {
		t.Fatalf("book %+v", b)
	}
	if list, _ := tr.Chapters(ctx, "book", ""); len(list) != 0 || len(f.fetched) != 0 {
		t.Fatalf("preparing touched chapters: listed %d, fetched %v", len(list), f.fetched)
	}
	if p, _ := tr.Progress(ctx, "book", "", 0, 0); p.Translated != 0 || p.Next != 1 {
		t.Fatalf("progress %+v", p)
	}
}

func TestForeignAuthorsGetEnglishNames(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 1)
	f.authors = []string{"魔性沧月", "Hunter Mythos"}
	if err := tr.Prepare(ctx, "book"); err != nil {
		t.Fatal(err)
	}
	b, _ := tr.Book(ctx, "book")
	if b.Title != "ру Флоридский мужик" || b.Description != "ру Мужик." || len(b.Authors) != 2 || b.Authors[0] != "en 魔性沧月" || b.Authors[1] != "Hunter Mythos" {
		t.Fatalf("book %+v", b)
	}
}

func TestAuthorsGetNamesForABookPreparedBefore(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 1)
	if err := writeJSON(filepath.Join(tr.bookDir("book"), "book.json"), bookMeta{Title: "Старое", Original: "Florida Man"}); err != nil {
		t.Fatal(err)
	}
	f.authors = []string{"魔性沧月"}
	if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	b, _ := tr.Book(ctx, "book")
	if b.Title != "Старое" || len(b.Authors) != 1 || b.Authors[0] != "en 魔性沧月" {
		t.Fatalf("book %+v", b)
	}
}

func TestTheOwnersEditWins(t *testing.T) {
	ctx := context.Background()
	tr, f := newTranslated(t, 1)
	f.authors = []string{"魔性沧月"}
	if err := tr.Prepare(ctx, "book"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetBook("book", Edit{Title: "Своё", Authors: []string{"Moxing Cangyue"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Next(ctx, "book", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	if e := tr.Edited("book"); e.Title != "Своё" {
		t.Fatalf("edit %+v", e)
	}
	b, _ := tr.Book(ctx, "book")
	if b.Title != "Своё" || b.Description != "ру Мужик." || len(b.Authors) != 1 || b.Authors[0] != "Moxing Cangyue" {
		t.Fatalf("book %+v", b)
	}
}

func TestShownNameDropsTheNumberTheModelMadeOfAChineseHeading(t *testing.T) {
	for _, c := range []struct{ orig, name, want string }{
		{"第二章 幻想", "Глава 2. Фантазия", "Фантазия"},
		{"第三十五章 返回地表", "Глава тридцать пять. Возвращение на поверхность", "Возвращение на поверхность"},
		{"第二百九十章 费米科技", "Глава двести девяностая: Ферми-технологии", "Ферми-технологии"},
		{"第七章", "Глава 7", ""},
		{"完本感言", "Заключительное слово автора", "Заключительное слово автора"},
		{"B2: C20: Elf Prince", "B2: C20: Эльфийский принц", "B2: C20: Эльфийский принц"},
	} {
		if got := (record{OriginalName: c.orig, Name: c.name}).shownName(); got != c.want {
			t.Errorf("%q: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAStoredTranslationLosesTheSiteAddresses(t *testing.T) {
	raw, _ := json.Marshal(record{ID: "1", Index: 1, Paragraphs: []string{
		"Она была мертва.\nАдрес чтения полной версии: www♀fbdtk♀cc",
		"Если вы хотите прочитать полную версию, пожалуйста, откройте сайт: www.yynyc.com",
		"Конец.",
	}})
	ch, err := (&Translated{}).DecodeChapter(raw)
	if err != nil {
		t.Fatal(err)
	}
	got := ch.Content.PlainText()
	if strings.Contains(got, "www") || strings.Contains(got, "сайт") || !strings.Contains(got, "мертва") || !strings.Contains(got, "Конец") {
		t.Fatalf("got %q", got)
	}
}
