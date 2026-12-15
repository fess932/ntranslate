package translate

import (
	"context"
	_ "embed"
	"strings"
)

//go:embed prompts/summary.txt
var summaryPrompt string

var summarySchema = map[string]any{
	"type":       "object",
	"properties": map[string]any{"summary": map[string]any{"type": "string"}},
	"required":   []string{"summary"},
}

// Summarize writes a few sentences on what happens in a translated chapter,
// with the gender of the characters in it, for the Context of the chapters
// after it. One short request; a failure is an empty summary, never an error
// that loses the chapter.
func (t *Translator) Summarize(ctx context.Context, paragraphs []string) string {
	text := strings.TrimSpace(strings.Join(paragraphs, "\n\n"))
	if text == "" {
		return ""
	}
	t.Report(Step{Stage: StageSummary})
	var ans struct {
		Summary string `json:"summary"`
	}
	u, err := t.Model.JSON(ctx, summaryPrompt, text, summarySchema, &ans)
	t.add(&Result{}, u)
	if err != nil {
		t.logf("summary skipped: %v", err)
		return ""
	}
	t.logf("summary: %d+%d tokens", u.Prompt, u.Completion)
	return strings.TrimSpace(ans.Summary)
}
