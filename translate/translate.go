// Package translate turns one chapter of English or Chinese paragraphs into Russian with
// a local model, keeping glossary names fixed, and checks and retries what the
// model returns until it passes or attempts run out.
package translate

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fess932/ntranslate/check"
	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/typo"
)

//go:embed prompts/translate.txt
var translatePrompt string

//go:embed prompts/review.txt
var reviewPrompt string

// Translator translates chapters.
type Translator struct {
	Model llm.JSONModel
	// Attempts per piece of a chapter, the first one included.
	Attempts int
	// PieceChars caps how much source text goes into one request. Small
	// models keep paragraph counts straight far better in short pieces.
	PieceChars int
	// Review adds a second pass in which the model compares its translation
	// with the original and fixes what it finds. Doubles the time.
	Review bool
	// Log, when set, is told about every attempt.
	Log func(format string, args ...any)
	// Progress, when set, is told what is being done, piece by piece.
	Progress func(Step)

	current Step
}

// New returns a translator with defaults that suit a 12B model.
func New(m llm.JSONModel) *Translator {
	return &Translator{Model: m, Attempts: 3, PieceChars: 4000}
}

// Chapter is what to translate.
type Chapter struct {
	Paragraphs []string
	Glossary   *glossary.Glossary
	// Context is what happened before: a summary of the previous chapters.
	Context string
	// Memory is what earlier chapters already translated; each piece is shown
	// the Examples pairs most like it.
	Memory []Pair
	// Before is the end of the previous chapter, shown to the first piece.
	Before []Pair
}

// Result is the translation and what is still wrong with it after every
// attempt was spent. Problems being empty means every check passed.
type Result struct {
	Paragraphs []string
	Problems   []check.Problem
	Usage      llm.Usage
	Calls      int
}

// Translate translates a chapter piece by piece. A piece that never passes
// keeps its best attempt and reports what is left wrong; only a failure to
// get any usable answer at all is an error.
func (t *Translator) Translate(ctx context.Context, ch Chapter) (*Result, error) {
	g := ch.Glossary
	if g == nil {
		g = &glossary.Glossary{}
	}
	res := &Result{}
	mem := newMemory(ch.Memory)
	before := ch.Before
	pieces := split(ch.Paragraphs, t.PieceChars)
	for i, piece := range pieces {
		t.current = Step{Stage: StageTranslate, Piece: i + 1, Pieces: len(pieces), Paragraphs: len(ch.Paragraphs)}
		extra := contextBlock(ch.Context) + examplesBlock(mem.like(piece, Examples)) + beforeBlock(before)
		out, problems, err := t.fitted(ctx, piece, g, extra, res)
		if err != nil {
			return nil, err
		}
		for _, p := range problems {
			if p.Paragraph > 0 {
				p.Paragraph += len(res.Paragraphs)
			}
			res.Problems = append(res.Problems, p)
		}
		res.Paragraphs = append(res.Paragraphs, out...)
		before = tail(piece, out, Overlap)
	}
	return res, nil
}

type paragraphsAnswer struct {
	Paragraphs []string `json:"paragraphs"`
}

var paragraphsSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"paragraphs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"paragraphs"},
}

// fitted translates a piece and, when the model loses or merges paragraphs
// in it or runs into the answer limit, translates its halves apart at once,
// since asking again for the same piece seldom helps: a shorter request keeps the
// count straight, and a chapter never stalls on one stubborn piece.
func (t *Translator) fitted(ctx context.Context, src []string, g *glossary.Glossary, extra string, res *Result) ([]string, []check.Problem, error) {
	out, problems, err := t.piece(ctx, src, g, extra, res)
	looped := errors.Is(err, llm.ErrTruncated)
	if looped && len(src) == 1 {
		return t.bySentence(ctx, src[0], g, extra, res, err)
	}
	if !errors.Is(err, errParagraphCount) && !looped || len(src) < 2 {
		return out, problems, err
	}
	if looped {
		t.logf("piece %d/%d: the model kept repeating itself on %d paragraphs; translating its halves", t.current.Piece, t.current.Pieces, len(src))
	} else {
		t.logf("piece %d/%d: %d paragraphs never kept their count; translating its halves", t.current.Piece, t.current.Pieces, len(src))
	}
	half := len(src) / 2
	a, pa, err := t.fitted(ctx, src[:half], g, extra, res)
	if err != nil {
		return nil, nil, err
	}
	b, pb, err := t.fitted(ctx, src[half:], g, extra, res)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range pb {
		if p.Paragraph > 0 {
			p.Paragraph += half
		}
		pa = append(pa, p)
	}
	return append(a, b...), pa, nil
}

var errParagraphCount = errors.New("translate: the model never returned the right number of paragraphs")

// bySentence is the last resort for one paragraph the model keeps looping on:
// its sentences go as a list of their own and come back joined.
func (t *Translator) bySentence(ctx context.Context, para string, g *glossary.Glossary, extra string, res *Result, err error) ([]string, []check.Problem, error) {
	sentences := sentencesOf(para)
	if len(sentences) < 2 {
		return nil, nil, err
	}
	t.logf("piece %d/%d: the model kept repeating itself on one paragraph; translating its %d sentences", t.current.Piece, t.current.Pieces, len(sentences))
	out, problems, err := t.fitted(ctx, sentences, g, extra, res)
	if err != nil {
		return nil, nil, err
	}
	for i := range problems {
		problems[i].Paragraph = min(problems[i].Paragraph, 1)
	}
	return []string{strings.Join(out, " ")}, problems, nil
}

func sentencesOf(para string) []string {
	var out []string
	r := []rune(para)
	start := 0
	for i := 0; i+1 < len(r); i++ {
		if strings.ContainsRune(".!?…", r[i]) && r[i+1] == ' ' || strings.ContainsRune("。！？", r[i]) {
			if s := strings.TrimSpace(string(r[start : i+1])); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(string(r[start:])); s != "" {
		out = append(out, s)
	}
	return out
}

// squeezed cuts a run of one letter down to three: KAAAAAAAARRRRGH becomes
// KAAARRRGH. A model cannot count a long run, and once it writes one it keeps
// writing the same letter until it runs out of tokens.
func squeezed(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		var b strings.Builder
		var last rune
		run := 0
		for _, r := range p {
			if unicode.IsLetter(r) && unicode.ToLower(r) == unicode.ToLower(last) {
				run++
			} else {
				run = 1
			}
			last = r
			if run <= 3 {
				b.WriteRune(r)
			}
		}
		out[i] = b.String()
	}
	return out
}

// answerTokens is how long an answer to src may grow: about three times what
// a translation takes, so a model caught repeating itself is stopped early.
func answerTokens(srcJSON string) int {
	n := utf8.RuneCountInString(srcJSON)
	if glossary.Chinese(srcJSON) {
		return n*3/2 + 512
	}
	return n*3/4 + 512
}

func (t *Translator) piece(ctx context.Context, src []string, g *glossary.Glossary, extra string, res *Result) ([]string, []check.Problem, error) {
	src = squeezed(src)
	text := strings.Join(src, "\n")
	terms := g.Find(text)
	header := glossaryBlock(terms) + extra
	system := translatePrompt
	if glossary.Chinese(text) {
		system = translateZhPrompt
	}
	srcJSON := mustJSON(src)

	var best []string
	var bestProblems []check.Problem
	var lastErr error
	user := header + "Paragraphs (" + fmt.Sprint(len(src)) + "):\n" + srcJSON
	limits := llm.Limits{MaxTokens: answerTokens(srcJSON)}
	for attempt := 1; attempt <= max(1, t.Attempts); attempt++ {
		step := t.current
		step.Attempt = attempt
		t.Report(step)
		var ans paragraphsAnswer
		began := time.Now()
		u, err := t.Model.JSON(llm.WithLimits(ctx, limits), system, user, paragraphsSchema, &ans)
		took := time.Since(began).Round(100 * time.Millisecond)
		t.add(res, u)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if errors.Is(err, llm.ErrUnavailable) {
				return nil, nil, err
			}
			lastErr = err
			t.logf("piece %d/%d attempt %d failed after %s: %v", step.Piece, step.Pieces, attempt, took, err)
			if errors.Is(err, llm.ErrTruncated) {
				if len(src) > 1 {
					break
				}
				limits.Temperature, limits.NoRepeats = 0.7, true
			}
			continue
		}
		out := squeezed(ans.Paragraphs)
		if t.Review && len(out) == len(src) {
			out = t.review(ctx, src, out, header, res)
		}
		if len(out) == len(src) {
			out = typo.Paragraphs(src, out)
		}
		problems := check.Translation(src, out, terms)
		t.logf("piece %d/%d attempt %d: %s, %d of %d paragraphs, %d+%d tokens, %d problems%s",
			step.Piece, step.Pieces, attempt, took, len(out), len(src), u.Prompt, u.Completion, len(problems), firstProblems(problems))
		if best == nil || better(problems, bestProblems, len(out) == len(src), len(best) == len(src)) {
			best, bestProblems = out, problems
		}
		if len(problems) == 0 || len(out) == len(src) && onlyGlossary(problems) || len(out) != len(src) && len(src) > 1 {
			break
		}
		user = header + "Paragraphs (" + fmt.Sprint(len(src)) + "):\n" + srcJSON +
			"\n\nYour previous translation:\n" + mustJSON(out) +
			"\n\nIt has these problems; fix them and return the full corrected translation:\n" + list(problems)
	}
	if best == nil {
		return nil, nil, fmt.Errorf("translate: no usable answer: %w", lastErr)
	}
	if len(best) != len(src) {
		return nil, nil, fmt.Errorf("%w: %s", errParagraphCount, list(bestProblems))
	}
	return best, bestProblems, nil
}

func onlyGlossary(ps []check.Problem) bool {
	for _, p := range ps {
		if !p.Glossary() {
			return false
		}
	}
	return true
}

func better(p, bestP []check.Problem, fits, bestFits bool) bool {
	if fits != bestFits {
		return fits
	}
	return len(p) < len(bestP)
}

type reviewAnswer struct {
	Issues []struct {
		Paragraph int    `json:"paragraph"`
		Problem   string `json:"problem"`
	} `json:"issues"`
	Paragraphs []string `json:"paragraphs"`
}

var reviewSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"issues": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"paragraph": map[string]any{"type": "integer"},
				"problem":   map[string]any{"type": "string"},
			},
			"required": []string{"paragraph", "problem"},
		}},
		"paragraphs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"issues", "paragraphs"},
}

func (t *Translator) review(ctx context.Context, src, out []string, header string, res *Result) []string {
	type pair struct {
		N  int    `json:"n"`
		EN string `json:"en"`
		RU string `json:"ru"`
	}
	pairs := make([]pair, len(src))
	for i := range src {
		pairs[i] = pair{i + 1, src[i], out[i]}
	}
	var ans reviewAnswer
	u, err := t.Model.JSON(ctx, prompt(reviewPrompt, strings.Join(src, "\n")), header+"Paragraphs:\n"+mustJSON(pairs), reviewSchema, &ans)
	t.add(res, u)
	if err != nil || len(ans.Paragraphs) != len(src) {
		t.logf("review skipped: %v", err)
		return out
	}
	for _, is := range ans.Issues {
		t.logf("review: paragraph %d: %s", is.Paragraph, is.Problem)
	}
	return ans.Paragraphs
}

func (t *Translator) add(res *Result, u llm.Usage) {
	res.Calls++
	res.Usage.Prompt += u.Prompt
	res.Usage.Completion += u.Completion
	res.Usage.Reasoning += u.Reasoning
}

func firstProblems(ps []check.Problem) string {
	const shown = 3
	if len(ps) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range ps {
		if i == shown {
			fmt.Fprintf(&b, "; and %d more", len(ps)-shown)
			break
		}
		b.WriteString("; " + p.String())
	}
	return ":" + strings.TrimPrefix(b.String(), ";")
}

func (t *Translator) logf(format string, args ...any) {
	if t.Log != nil {
		t.Log(format, args...)
	}
}

func glossaryBlock(terms []glossary.Entry) string {
	if len(terms) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Glossary: the names and terms of this story and their forms; use them where the word means this:\n")
	for _, e := range terms {
		fmt.Fprintf(&b, "- %s → %s", e.Source, e.Target)
		var notes []string
		if e.Kind != "" {
			notes = append(notes, e.Kind)
		}
		if e.Note != "" {
			notes = append(notes, e.Note)
		}
		if len(notes) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(notes, "; "))
		}
		if e.About != "" {
			b.WriteString(" — " + e.About)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	return b.String()
}

func contextBlock(story string) string {
	story = strings.TrimSpace(story)
	if story == "" {
		return ""
	}
	return "Story so far:\n" + story + "\n\n"
}

func list(ps []check.Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString("- " + p.String() + "\n")
	}
	return b.String()
}

func mustJSON(v any) string {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// split cuts a chapter into pieces of about limit characters along paragraph
// boundaries; a single paragraph longer than the limit is a piece of its own.
func split(paragraphs []string, limit int) [][]string {
	if limit <= 0 {
		return [][]string{paragraphs}
	}
	var pieces [][]string
	var cur []string
	size := 0
	for _, p := range paragraphs {
		n := utf8.RuneCountInString(p)
		if len(cur) > 0 && size+n > limit {
			pieces = append(pieces, cur)
			cur, size = nil, 0
		}
		cur = append(cur, p)
		size += n
	}
	if len(cur) > 0 {
		pieces = append(pieces, cur)
	}
	return pieces
}
