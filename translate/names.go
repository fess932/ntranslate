package translate

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed prompts/names.txt
var namesPrompt string

var namesSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"names"},
}

// EnglishNames gives author pen names the English form an English catalogue
// would show, one request for all of them.
func (t *Translator) EnglishNames(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var ans struct {
		Names []string `json:"names"`
	}
	u, err := t.Model.JSON(ctx, namesPrompt, "Names:\n"+mustJSON(names), namesSchema, &ans)
	t.add(&Result{}, u)
	if err != nil {
		return nil, err
	}
	if len(ans.Names) != len(names) {
		return nil, fmt.Errorf("names: %d answers for %d names", len(ans.Names), len(names))
	}
	out := make([]string, len(names))
	for i, n := range ans.Names {
		if out[i] = strings.TrimSpace(n); out[i] == "" {
			return nil, fmt.Errorf("names: empty answer for %q", names[i])
		}
	}
	return out, nil
}
