// Package source wraps a novelkit source whose books are not in Russian, so
// that what novelkit downloads and assembles is the Russian translation.
//
// Chapters are translated one at a time by Next, and a translation once made
// is kept and never redone on its own: a reader's place in a book is a
// position in its text, so a chapter that changed would move it. Chapters
// returns the chapter list only as far as the translation has reached, so to
// novelkit a newly translated chapter looks exactly like a newly published
// one, and everything built for serials — checking, appending, rebuilding only
// when something is new — works unchanged.
package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/fess932/novelkit/markup"
	"github.com/fess932/novelkit/novel"

	"github.com/fess932/ntranslate/check"
	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/translate"
)

// Language is what the translation is into.
const Language = "ru"

// ErrNotTranslated is returned for a chapter the translation has not reached.
var ErrNotTranslated = errors.New("ntranslate: chapter not translated yet")

// Translated is a novel.Source that serves the Russian translation of another.
type Translated struct {
	src  novel.Source
	root string
	tr   *translate.Translator
	// Model names what translated, for the record kept with each chapter.
	Model string

	mu    sync.Mutex
	lists map[string]listCache
	// starts is where the range last asked about begins, per book, so the
	// chapter list can begin there too and step over an untranslated gap
	// in front of it.
	starts map[string]int
}

type listCache struct {
	at   time.Time
	list []novel.ChapterInfo
}

// Wrap returns a source serving src translated into Russian, keeping its
// translations under root.
func Wrap(src novel.Source, root string, tr *translate.Translator) *Translated {
	return &Translated{src: src, root: root, tr: tr, lists: map[string]listCache{}, starts: map[string]int{}}
}

// Inner is the wrapped source.
func (t *Translated) Inner() novel.Source { return t.src }

// ID implements novel.Source. It differs from the wrapped source's, because
// what the download cache holds under it is different text.
func (t *Translated) ID() string { return t.src.ID() + "-" + Language }

func (t *Translated) Supports(rawURL string) bool { return t.src.Supports(rawURL) }

func (t *Translated) ParseRef(rawURL string) (string, bool) { return t.src.ParseRef(rawURL) }

func (t *Translated) Search(ctx context.Context, q string) ([]novel.Book, error) {
	return t.src.Search(ctx, q)
}

func (t *Translated) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	return t.src.Fetch(ctx, rawURL)
}

// Book implements novel.Source: the original's details, with the title and
// description translated once the first chapter has been.
func (t *Translated) Book(ctx context.Context, bookID string) (*novel.Book, error) {
	b, err := t.src.Book(ctx, bookID)
	if err != nil {
		return nil, err
	}
	out := *b
	if out.OriginalTitle == "" {
		out.OriginalTitle = b.Title
	}
	out.Language = Language
	var meta bookMeta
	if readJSON(filepath.Join(t.bookDir(bookID), "book.json"), &meta) == nil {
		if meta.Title != "" {
			out.Title = meta.Title
		}
		if meta.Description != "" {
			out.Description = plainDescription(meta.Description)
		}
		out.Authors = append([]string(nil), b.Authors...)
		for i, a := range out.Authors {
			if en := meta.Names[a]; en != "" {
				out.Authors[i] = en
			}
		}
		if e := meta.Edited; e != nil {
			if e.Title != "" {
				out.Title = e.Title
			}
			if e.Description != "" {
				out.Description = e.Description
			}
			if len(e.Authors) > 0 {
				out.Authors = append([]string(nil), e.Authors...)
			}
		}
	}
	return &out, nil
}

// Chapters implements novel.Source: the original's list, cut off after the
// last chapter of the first unbroken run of translated ones. Positions stay
// those of the original, so a chapter range means the same chapters in both.
func (t *Translated) Chapters(ctx context.Context, bookID, editionID string) ([]novel.ChapterInfo, error) {
	all, err := t.original(ctx, bookID, editionID, false)
	if err != nil {
		return nil, err
	}
	end, started := 0, false
	t.mu.Lock()
	lo := t.starts[bookID+"|"+editionID]
	t.mu.Unlock()
	for i := min(lo, len(all)); i < len(all); i++ {
		ci := all[i]
		rec, ok := t.load(bookID, editionID, ci)
		if !ok {
			if started {
				break
			}
			continue
		}
		started = true
		all[i].Name = rec.shownName()
		end = i + 1
	}
	return all[:end], nil
}

// Chapter implements novel.Source, from the stored translation only.
func (t *Translated) Chapter(_ context.Context, bookID, editionID string, ci novel.ChapterInfo) (*novel.Chapter, error) {
	path := t.chapterPath(bookID, editionID, ci)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %d", ErrNotTranslated, ci.Index)
	}
	if err != nil {
		return nil, err
	}
	return t.DecodeChapter(raw)
}

// DecodeChapter implements novel.Source.
func (t *Translated) DecodeChapter(raw []byte) (*novel.Chapter, error) {
	var rec record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, p := range rec.Paragraphs {
		if p = markup.DropSiteAds(p); p == "" {
			continue
		}
		b.WriteString("<p>")
		b.WriteString(html.EscapeString(p))
		b.WriteString("</p>\n")
	}
	return &novel.Chapter{
		Info:    novel.ChapterInfo{ID: rec.ID, Index: rec.Index, Volume: rec.Volume, Number: rec.Number, Name: rec.shownName()},
		Content: markup.HTML(b.String()),
		Raw:     raw,
	}, nil
}

// Progress is how far the translation of a book has got.
type Progress struct {
	Translated int
	Total      int
	// Next is the position (1-based) of the next chapter to translate: a
	// chapter queued to be translated again first, then the first untranslated
	// one within the range asked for; 0 when there is nothing to do.
	Next int
	// Queued counts the chapters waiting to be translated again.
	Queued int
}

// Progress reports translated chapters within positions from..to (to = 0
// means to the end).
func (t *Translated) Progress(ctx context.Context, bookID, editionID string, from, to int) (Progress, error) {
	all, err := t.original(ctx, bookID, editionID, false)
	if err != nil {
		return Progress{}, err
	}
	if err := t.recheckIfLockedChanged(bookID, editionID, all); err != nil {
		return Progress{}, err
	}
	lo, hi := bounds(from, to, len(all))
	t.mu.Lock()
	t.starts[bookID+"|"+editionID] = lo
	t.mu.Unlock()
	p := Progress{Total: hi - lo}
	for i := lo; i < hi; i++ {
		if _, ok := t.load(bookID, editionID, all[i]); ok {
			p.Translated++
		} else if p.Next == 0 {
			p.Next = i + 1
		}
	}
	for i := len(all) - 1; i >= 0; i-- {
		if t.IsQueued(bookID, editionID, all[i]) {
			p.Queued++
			p.Next = i + 1
		}
	}
	return p, nil
}

// Retranslate queues a translated chapter to be translated anew, with
// whatever the translator knows by then: a better glossary, prompt or model.
// The old translation is served until the new one is written, so the chapter
// never leaves a reader; Next takes queued chapters before untranslated ones.
func (t *Translated) Retranslate(bookID, editionID string, ci novel.ChapterInfo) error {
	path := t.chapterPath(bookID, editionID, ci)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %d", ErrNotTranslated, ci.Index)
		}
		return err
	}
	return os.WriteFile(path+queuedSuffix, nil, 0o644)
}

// Made says what translated a chapter: the model, the version of ntranslate
// ("" for chapters translated before versions were kept) and when, in RFC
// 3339. ok is false for a chapter not translated yet.
type Made struct {
	Model      string
	Translator string
	At         string
}

// MadeBy reports what translated a chapter.
func (t *Translated) MadeBy(bookID, editionID string, ci novel.ChapterInfo) (Made, bool) {
	rec, ok := t.load(bookID, editionID, ci)
	if !ok {
		return Made{}, false
	}
	return Made{Model: rec.Model, Translator: rec.Translator, At: rec.TranslatedAt}, true
}

// IsQueued reports whether a chapter waits to be translated again.
func (t *Translated) IsQueued(bookID, editionID string, ci novel.ChapterInfo) bool {
	_, err := os.Stat(t.chapterPath(bookID, editionID, ci) + queuedSuffix)
	return err == nil
}

const queuedSuffix = ".redo"

// Recheck queues for retranslation every translated chapter that does not use
// the form of a locked glossary entry its original contains, and says how many
// it queued. Locked entries were chosen by a person, so a form changed there
// reaches the whole book; entries the model chose are left to new chapters.
// Only kept originals are read: nothing is downloaded and the model is not
// asked.
func (t *Translated) Recheck(ctx context.Context, bookID, editionID string) (int, error) {
	all, err := t.original(ctx, bookID, editionID, false)
	if err != nil {
		return 0, err
	}
	g, err := glossary.Load(filepath.Join(t.bookDir(bookID), "glossary.json"))
	if err != nil {
		return 0, fmt.Errorf("glossary: %w", err)
	}
	return t.recheck(bookID, editionID, all, g)
}

func (t *Translated) recheck(bookID, editionID string, all []novel.ChapterInfo, g *glossary.Glossary) (int, error) {
	locked := &glossary.Glossary{}
	for _, e := range g.Entries {
		if e.Locked {
			locked.Entries = append(locked.Entries, e)
		}
	}
	if len(locked.Entries) == 0 {
		return 0, nil
	}
	queued := 0
	for _, ci := range all {
		rec, ok := t.load(bookID, editionID, ci)
		if !ok || t.IsQueued(bookID, editionID, ci) {
			continue
		}
		raw, err := os.ReadFile(t.originalPath(bookID, editionID, ci))
		if err != nil {
			continue
		}
		ch, err := t.src.DecodeChapter(raw)
		if err != nil {
			continue
		}
		_, input := chapterInput(ch, ci)
		out := rec.Paragraphs
		if strings.TrimSpace(ci.Name) != "" {
			out = append([]string{rec.Name}, out...)
		}
		terms := locked.Find(strings.Join(input, "\n\n"))
		if len(check.Terms(input, out, terms)) == 0 {
			continue
		}
		if err := t.Retranslate(bookID, editionID, ci); err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}

// recheckIfLockedChanged runs a recheck once each time the locked entries of
// the glossary change, remembering which ones it last checked against.
func (t *Translated) recheckIfLockedChanged(bookID, editionID string, all []novel.ChapterInfo) error {
	g, err := glossary.Load(filepath.Join(t.bookDir(bookID), "glossary.json"))
	if err != nil {
		return fmt.Errorf("glossary: %w", err)
	}
	var b strings.Builder
	for _, e := range g.Entries {
		if e.Locked {
			fmt.Fprintf(&b, "%s\t%s\t%s\n", e.Source, e.Target, strings.Join(e.StemsOf(), " "))
		}
	}
	sum := sha(b.String())
	mark := filepath.Join(filepath.Dir(t.chapterPath(bookID, editionID, novel.ChapterInfo{ID: "x"})), "locked.sha")
	if old, err := os.ReadFile(mark); err == nil && string(old) == sum {
		return nil
	}
	if _, err := os.Stat(filepath.Dir(mark)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if _, err := t.recheck(bookID, editionID, all, g); err != nil {
		return err
	}
	return writeFile(mark, []byte(sum))
}

// Next translates a chapter queued by Retranslate, or else the first
// untranslated chapter within positions from..to (to = 0 means to the end),
// and says which one it was; nil means there is nothing left to do. The chapter list is asked for afresh, so new
// chapters published upstream are picked up.
func (t *Translated) Next(ctx context.Context, bookID, editionID string, from, to int) (*novel.ChapterInfo, error) {
	all, err := t.original(ctx, bookID, editionID, true)
	if err != nil {
		return nil, err
	}
	for _, ci := range all {
		if !t.IsQueued(bookID, editionID, ci) {
			continue
		}
		if err := t.translate(ctx, bookID, editionID, ci); err != nil {
			return nil, err
		}
		if err := os.Remove(t.chapterPath(bookID, editionID, ci) + queuedSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return &ci, nil
	}
	lo, hi := bounds(from, to, len(all))
	for i := lo; i < hi; i++ {
		ci := all[i]
		if _, ok := t.load(bookID, editionID, ci); ok {
			continue
		}
		if err := t.translate(ctx, bookID, editionID, ci); err != nil {
			return nil, err
		}
		return &ci, nil
	}
	return nil, nil
}

func (t *Translated) translate(ctx context.Context, bookID, editionID string, ci novel.ChapterInfo) error {
	ch, err := t.sourceChapter(ctx, bookID, editionID, ci)
	if err != nil {
		return err
	}
	paragraphs, input := chapterInput(ch, ci)
	g, err := t.settleTerms(ctx, bookID, paragraphs)
	if err != nil {
		return err
	}
	if err := t.translateBook(ctx, bookID, g); err != nil {
		return err
	}
	name := strings.TrimSpace(ci.Name)
	memory, before, story := t.earlier(bookID, editionID, ci)
	res, err := t.tr.Translate(ctx, translate.Chapter{
		Paragraphs: input, Glossary: g, Memory: memory, Before: before, Context: story,
	})
	if err != nil {
		return fmt.Errorf("translate chapter %d: %w", ci.Index, err)
	}
	out := res.Paragraphs
	rec := record{
		ID: ci.ID, Index: ci.Index, Volume: ci.Volume, Number: ci.Number,
		OriginalName: ci.Name, SourceSHA: sha(strings.Join(paragraphs, "\n\n")),
		Model: t.Model, Translator: translate.Version(), TranslatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if name != "" {
		rec.Name, out = unquoted(name, out[0]), out[1:]
	}
	rec.Paragraphs = out
	rec.Summary = t.tr.Summarize(ctx, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	t.tr.Report(translate.Step{Stage: translate.StageSave})
	for _, p := range res.Problems {
		rec.Problems = append(rec.Problems, p.String())
	}
	if err := writeJSON(t.chapterPath(bookID, editionID, ci), rec); err != nil {
		return err
	}
	_ = t.promote(ctx)
	return nil
}

// unquoted takes off the quotation marks the model put around a chapter's
// name when the original name has none.
func unquoted(original, name string) string {
	if strings.ContainsAny(original, "\"“”«»'") {
		return name
	}
	if !strings.HasSuffix(original, ".") {
		name = strings.TrimSuffix(name, ".")
	}
	if inner, ok := strings.CutPrefix(name, "«"); ok {
		if inner, ok = strings.CutSuffix(inner, "»"); ok && !strings.ContainsAny(inner, "«»") {
			return inner
		}
	}
	return name
}

// StoryChapters is how many summaries of the chapters before one go into
// its Context.
const StoryChapters = 3

// earlier gathers what the chapters translated before ci give its
// translation: their paragraph pairs as memory, the end of the chapter right
// before it, and the summaries of the last few. A chapter queued again still
// has text nobody should copy, so it gives no pairs, and neither does a
// paragraph a check found fault with. Originals are read only from what was
// kept.
func (t *Translated) earlier(bookID, editionID string, ci novel.ChapterInfo) (memory, before []translate.Pair, story string) {
	all, err := t.original(context.Background(), bookID, editionID, false)
	if err != nil {
		return nil, nil, ""
	}
	var summaries []string
	for i, c := range all {
		if c.Index == ci.Index && c.ID == ci.ID {
			break
		}
		rec, ok := t.load(bookID, editionID, c)
		if !ok {
			continue
		}
		next := i+1 < len(all) && all[i+1].Index == ci.Index && all[i+1].ID == ci.ID
		if rec.Summary != "" {
			summaries = append(summaries, rec.Summary)
		}
		if t.IsQueued(bookID, editionID, c) {
			continue
		}
		pairs := t.pairs(bookID, editionID, c, rec)
		if next && len(pairs) > 0 {
			before = pairs[max(0, len(pairs)-translate.Overlap):]
		}
		bad := faultyParagraphs(rec.Problems)
		for i, p := range pairs {
			if !bad[i+1] {
				memory = append(memory, p)
			}
		}
	}
	if n := len(summaries); n > StoryChapters {
		summaries = summaries[n-StoryChapters:]
	}
	return memory, before, strings.Join(summaries, "\n")
}

var faultyParagraph = regexp.MustCompile(`^paragraph (\d+): `)

func faultyParagraphs(problems []string) map[int]bool {
	bad := map[int]bool{}
	for _, p := range problems {
		if m := faultyParagraph.FindStringSubmatch(p); m != nil {
			n, _ := strconv.Atoi(m[1])
			bad[n] = true
		}
	}
	return bad
}

func (t *Translated) pairs(bookID, editionID string, ci novel.ChapterInfo, rec record) []translate.Pair {
	raw, err := os.ReadFile(t.originalPath(bookID, editionID, ci))
	if err != nil {
		return nil
	}
	ch, err := t.src.DecodeChapter(raw)
	if err != nil {
		return nil
	}
	_, input := chapterInput(ch, ci)
	out := rec.Paragraphs
	if strings.TrimSpace(ci.Name) != "" {
		out = append([]string{rec.Name}, out...)
	}
	if len(out) != len(input) {
		return nil
	}
	pairs := make([]translate.Pair, len(input))
	for i := range input {
		pairs[i] = translate.Pair{EN: input[i], RU: out[i]}
	}
	return pairs
}

// chapterInput is the chapter's text without a heading repeated as its first
// paragraph, and what goes to the translator: the chapter name, if any, then
// that text.
func chapterInput(ch *novel.Chapter, ci novel.ChapterInfo) (paragraphs, input []string) {
	paragraphs = splitParagraphs(markup.DropSiteAds(ch.Content.PlainText()))
	if len(paragraphs) > 0 && sameText(paragraphs[0], ci.Name, ci.Title()) {
		paragraphs = paragraphs[1:]
	}
	input = paragraphs
	if name := strings.TrimSpace(ci.Name); name != "" {
		input = append([]string{name}, paragraphs...)
	}
	return paragraphs, input
}

// sourceChapter returns the original chapter. The site's response is kept
// beside the translation the first time it is downloaded; after that it is
// only decoded again, so a retranslation downloads nothing and an improved
// parser or cleanup in the source applies to the stored response.
func (t *Translated) sourceChapter(ctx context.Context, bookID, editionID string, ci novel.ChapterInfo) (*novel.Chapter, error) {
	path := t.originalPath(bookID, editionID, ci)
	if raw, err := os.ReadFile(path); err == nil {
		if ch, err := t.src.DecodeChapter(raw); err == nil {
			return ch, nil
		}
	}
	t.tr.Report(translate.Step{Stage: translate.StageDownload})
	ch, err := t.src.Chapter(ctx, bookID, editionID, ci)
	if err != nil {
		return nil, fmt.Errorf("download chapter %d: %w", ci.Index, err)
	}
	if len(ch.Raw) > 0 {
		if err := writeFile(path, ch.Raw); err != nil {
			return nil, fmt.Errorf("keep the original of chapter %d: %w", ci.Index, err)
		}
	}
	return ch, nil
}

func (t *Translated) originalPath(bookID, editionID string, ci novel.ChapterInfo) string {
	path := t.chapterPath(bookID, editionID, ci)
	return filepath.Join(filepath.Dir(path), "original", strings.TrimSuffix(filepath.Base(path), ".json")+".raw")
}

type bookMeta struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Original    string            `json:"original_title"`
	Names       map[string]string `json:"author_names"`
	Edited      *Edit             `json:"edited,omitempty"`
}

// Edit is what the owner wrote over the translated details by hand. It wins
// over the translation and is never overwritten by it.
type Edit struct {
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Authors     []string `json:"authors,omitempty"`
}

// translateBook translates the title and description once, before the first
// chapter, so the book never changes its name after it is on a reader.
// settleTerms finds the names and terms in paragraphs and adds the new ones
// to the book's glossary, which it returns joined with the shared one.
func (t *Translated) settleTerms(ctx context.Context, bookID string, paragraphs []string) (*glossary.Glossary, error) {
	glossaryPath := filepath.Join(t.bookDir(bookID), "glossary.json")
	own, err := glossary.Load(glossaryPath)
	if err != nil {
		return nil, fmt.Errorf("glossary: %w", err)
	}
	shared, err := glossary.Load(t.sharedPath())
	if err != nil {
		return nil, fmt.Errorf("shared glossary: %w", err)
	}
	g := own.With(shared)
	changed, err := t.tr.Terms(ctx, paragraphs, g)
	if errors.Is(err, llm.ErrUnavailable) || ctx.Err() != nil {
		return nil, err
	}
	if changed {
		if err := os.MkdirAll(t.bookDir(bookID), 0o755); err != nil {
			return nil, err
		}
		if err := g.Save(glossaryPath); err != nil {
			return nil, fmt.Errorf("glossary: %w", err)
		}
	}
	return g, nil
}

// Prepare translates the book's title and description, with the names found
// in them, so the book can be shown before any chapter is translated. A book
// already prepared, or with a chapter translated, is left as it is.
func (t *Translated) Prepare(ctx context.Context, bookID string) error {
	var meta bookMeta
	if readJSON(filepath.Join(t.bookDir(bookID), "book.json"), &meta) == nil {
		return nil
	}
	b, err := t.src.Book(ctx, bookID)
	if err != nil {
		return err
	}
	g, err := t.settleTerms(ctx, bookID, append([]string{b.Title}, splitParagraphs(markup.HTML(b.Description).PlainText())...))
	if err != nil {
		return err
	}
	return t.translateBook(ctx, bookID, g)
}

func (t *Translated) translateBook(ctx context.Context, bookID string, g *glossary.Glossary) error {
	path := filepath.Join(t.bookDir(bookID), "book.json")
	var meta bookMeta
	have := readJSON(path, &meta) == nil
	if have && meta.Names != nil && meta.Title != "" {
		return nil
	}
	b, err := t.src.Book(ctx, bookID)
	if err != nil {
		return err
	}
	if meta.Title == "" {
		desc := splitParagraphs(markup.HTML(b.Description).PlainText())
		res, err := t.tr.Translate(ctx, translate.Chapter{Paragraphs: append([]string{b.Title}, desc...), Glossary: g})
		if err != nil {
			return fmt.Errorf("translate the title: %w", err)
		}
		meta.Title, meta.Original = res.Paragraphs[0], b.Title
		if len(res.Paragraphs) > 1 {
			meta.Description = strings.Join(res.Paragraphs[1:], "\n\n")
		}
	}
	var names []string
	for _, a := range b.Authors {
		if foreignName(a) {
			names = append(names, a)
		}
	}
	english, err := t.tr.EnglishNames(ctx, names)
	if err != nil {
		return fmt.Errorf("author names: %w", err)
	}
	meta.Names = map[string]string{}
	for i, a := range names {
		meta.Names[a] = english[i]
	}
	return writeJSON(path, meta)
}

// Edited is the owner's own edit of the book's details, empty when none.
func (t *Translated) Edited(bookID string) Edit {
	var meta bookMeta
	if readJSON(filepath.Join(t.bookDir(bookID), "book.json"), &meta) != nil || meta.Edited == nil {
		return Edit{}
	}
	return *meta.Edited
}

// SetBook writes the owner's own title, description and authors over the
// translated ones; an empty field keeps the translation.
func (t *Translated) SetBook(bookID string, e Edit) error {
	path := filepath.Join(t.bookDir(bookID), "book.json")
	var meta bookMeta
	if err := readJSON(path, &meta); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	meta.Edited = &e
	if err := os.MkdirAll(t.bookDir(bookID), 0o755); err != nil {
		return err
	}
	return writeJSON(path, meta)
}

// foreignName is a name in a script a Russian reader cannot read, so it is
// translated with the title; Latin and Cyrillic names stay as they are.
func foreignName(name string) bool {
	for _, r := range name {
		if unicode.IsLetter(r) && !unicode.In(r, unicode.Latin, unicode.Cyrillic) {
			return true
		}
	}
	return false
}

// plainDescription is the description as novel.Book carries it, plain text.
// Versions before v0.6.1 stored it as HTML paragraphs, which an EPUB then
// showed with the tags in it.
func plainDescription(d string) string {
	if !strings.HasPrefix(d, "<p>") {
		return d
	}
	var paragraphs []string
	for _, p := range strings.Split(markup.HTML(d).PlainText(), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	return strings.Join(paragraphs, "\n\n")
}

type record struct {
	ID           string   `json:"id"`
	Index        int      `json:"index"`
	Volume       string   `json:"volume,omitempty"`
	Number       string   `json:"number,omitempty"`
	Name         string   `json:"name"`
	OriginalName string   `json:"original_name"`
	Paragraphs   []string `json:"paragraphs"`
	Problems     []string `json:"problems,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	SourceSHA    string   `json:"source_sha"`
	Model        string   `json:"model"`
	Translator   string   `json:"translator,omitempty"`
	TranslatedAt string   `json:"translated_at"`
}

func (t *Translated) load(bookID, editionID string, ci novel.ChapterInfo) (record, bool) {
	var rec record
	if readJSON(t.chapterPath(bookID, editionID, ci), &rec) != nil {
		return rec, false
	}
	return rec, true
}

// original lists the wrapped source's chapters, remembered for a few minutes
// so serving Chapters does not drive a browser on every call.
func (t *Translated) original(ctx context.Context, bookID, editionID string, fresh bool) ([]novel.ChapterInfo, error) {
	k := bookID + "#" + editionID
	t.mu.Lock()
	c, ok := t.lists[k]
	t.mu.Unlock()
	if ok && !fresh && time.Since(c.at) < 10*time.Minute {
		return append([]novel.ChapterInfo(nil), c.list...), nil
	}
	list, err := t.src.Chapters(ctx, bookID, editionID)
	if err != nil {
		return nil, err
	}
	novel.SortChapters(list)
	t.mu.Lock()
	t.lists[k] = listCache{at: time.Now(), list: list}
	t.mu.Unlock()
	return append([]novel.ChapterInfo(nil), list...), nil
}

func (t *Translated) sharedPath() string { return filepath.Join(t.root, "shared-glossary.json") }

// promote offers the shared glossary what the books' own glossaries agree on.
// A failure leaves the shared glossary as it was; the next chapter tries again.
func (t *Translated) promote(ctx context.Context) error {
	paths, _ := filepath.Glob(filepath.Join(t.root, "*", "*", "glossary.json"))
	if len(paths) < translate.MinBooks {
		return nil
	}
	var books []*glossary.Glossary
	for _, p := range paths {
		if g, err := glossary.Load(p); err == nil {
			books = append(books, g)
		}
	}
	shared, err := glossary.Load(t.sharedPath())
	if err != nil {
		return err
	}
	changed, err := t.tr.Promote(ctx, books, shared)
	if err != nil || !changed {
		return err
	}
	return shared.Save(t.sharedPath())
}

// BookDir is where the translations of a book and its glossary.json live.
func (t *Translated) BookDir(bookID string) string { return t.bookDir(bookID) }

func (t *Translated) bookDir(bookID string) string {
	return filepath.Join(t.root, safe(t.src.ID()), safe(bookID))
}

func (t *Translated) chapterPath(bookID, editionID string, ci novel.ChapterInfo) string {
	ed := editionID
	if ed == "" {
		ed = "default"
	}
	id := ci.ID
	if id == "" {
		id = fmt.Sprint(ci.Index)
	}
	return filepath.Join(t.bookDir(bookID), safe(ed), safe(id)+".json")
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safe(s string) string {
	clean := strings.Trim(unsafeChars.ReplaceAllString(s, "_"), "._")
	if clean == "" || len(clean) > 80 || clean != s {
		return clean[:min(len(clean), 60)] + "-" + sha(s)[:10]
	}
	return clean
}

func bounds(from, to, n int) (int, int) {
	lo := max(from, 1) - 1
	hi := n
	if to > 0 && to < n {
		hi = to
	}
	return min(lo, hi), hi
}

func splitParagraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func sameText(p string, names ...string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	for _, n := range names {
		if n != "" && norm(p) == norm(n) {
			return true
		}
	}
	return false
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return writeFile(path, raw)
}

func writeFile(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

var (
	zhChapterNumber = regexp.MustCompile(`^\s*第[0-9０-９零〇一二两三四五六七八九十百千万]+[章回节]\s*`)
	ruChapterNumber = regexp.MustCompile(`^\s*Глава\s[^.:]*?(?:[.:]\s*|$)`)
)

// shownName is the chapter's name without the «Глава N» the model makes of
// 第N章: the book adds its own number, and the model writes it in words as
// often as in digits.
func (r record) shownName() string {
	zh := zhChapterNumber.FindString(r.OriginalName)
	if zh == "" {
		return r.Name
	}
	if strings.TrimSpace(r.OriginalName[len(zh):]) == "" {
		return ""
	}
	if ru := ruChapterNumber.FindString(r.Name); ru != "" && len(ru) < len(r.Name) {
		return r.Name[len(ru):]
	}
	return r.Name
}
