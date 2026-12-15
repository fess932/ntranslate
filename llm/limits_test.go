package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLimitsReachTheServerAndACutOffSaysHowItEnded(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": `{"paragraphs":["и снова и снова и снова`}, "finish_reason": "length"}},
			"usage":   map[string]any{"completion_tokens": 900},
		})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "m")
	ctx := WithLimits(context.Background(), Limits{MaxTokens: 900, Temperature: 0.7, NoRepeats: true})
	var out any
	_, err := c.JSON(ctx, "s", "u", map[string]any{}, &out)
	if !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "и снова и снова") || !strings.Contains(err.Error(), "900 tokens") {
		t.Errorf("error: %v", err)
	}
	if got["max_tokens"] != 900.0 || got["temperature"] != 0.7 || got["dry_multiplier"] == nil {
		t.Errorf("request: %v", got)
	}

	got = nil
	_, _ = c.JSON(context.Background(), "s", "u", map[string]any{}, &out)
	if _, ok := got["max_tokens"]; ok || got["dry_multiplier"] != nil || got["temperature"] != 0.3 {
		t.Errorf("a request without limits: %v", got)
	}
}
