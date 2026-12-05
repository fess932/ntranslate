package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func modelServer(t *testing.T, model string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"` + model + `"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPoolMovesToTheMachineThatAnswers(t *testing.T) {
	ctx := context.Background()
	down := modelServer(t, "m")
	downURL := down.URL
	down.Close()
	wrongModel := modelServer(t, "other")
	up := modelServer(t, "m")

	p := NewPool(SplitURLs(downURL+", "+wrongModel.URL+" "+up.URL), "m")
	if len(p.URLs()) != 3 {
		t.Fatalf("urls %v", p.URLs())
	}
	if err := p.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if p.Active() != up.URL {
		t.Fatalf("active %s, want %s", p.Active(), up.URL)
	}
	var out struct{ OK bool }
	if _, err := p.JSON(ctx, "s", "u", map[string]any{}, &out); err != nil || !out.OK {
		t.Fatalf("json: %v %v", out, err)
	}

	up.Close()
	if err := p.Ping(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("all down, got %v", err)
	}
}

func TestPoolSwitchesMidWay(t *testing.T) {
	ctx := context.Background()
	first := modelServer(t, "m")
	second := modelServer(t, "m")
	p := NewPool([]string{first.URL, second.URL}, "m")
	if err := p.Ping(ctx); err != nil || p.Active() != first.URL {
		t.Fatalf("ping: %v, active %s", err, p.Active())
	}
	first.Close()
	var out struct{ OK bool }
	if _, err := p.JSON(ctx, "s", "u", map[string]any{}, &out); err != nil || !out.OK {
		t.Fatalf("json after the first went away: %v", err)
	}
	if p.Active() != second.URL {
		t.Fatalf("active %s", p.Active())
	}
}
