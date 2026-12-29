package llm

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrNoModel means the model could not be started on this machine.
var ErrNoModel = errors.New("llm: the model did not start")

// StartLMStudio has the LM Studio of this machine serve model at baseURL when
// nothing serves it yet, with room for parallel requests of context tokens
// each. It does nothing for a server on another machine or of another kind.
func StartLMStudio(ctx context.Context, baseURL, model string, context, parallel int) error {
	u, err := url.Parse(baseURL)
	if err != nil {
		return err
	}
	if h := u.Hostname(); h != "127.0.0.1" && h != "localhost" {
		return nil
	}
	lms, err := findLMS()
	if err != nil {
		if NewClient(baseURL, model).Ping(ctx) == nil {
			return nil
		}
		return err
	}
	if NewClient(baseURL, model).Ping(ctx) != nil {
		if out, err := exec.CommandContext(ctx, lms, "server", "start", "--port", u.Port()).CombinedOutput(); err != nil {
			return fmt.Errorf("%w: lm studio server: %v: %s", ErrNoModel, err, out)
		}
	}
	out, err := exec.CommandContext(ctx, lms, "ps", "--json").Output()
	if err == nil && strings.Contains(string(out), `"`+model+`"`) {
		return nil
	}
	out, err = exec.CommandContext(ctx, lms, "load", model, "-y", "--gpu", "max", "--ttl", "1800",
		"-c", fmt.Sprint(context*parallel), "--parallel", fmt.Sprint(parallel)).CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if i := strings.LastIndex(text, "Error"); i > 0 {
			text = text[i:]
		}
		return fmt.Errorf("%w: lm studio, %s: %v: %s", ErrNoModel, model, err, text)
	}
	return nil
}

func findLMS() (string, error) {
	if p, err := exec.LookPath("lms"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, ".lmstudio", "bin", "lms")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("%w: LM Studio is not installed here, and no model server is running", ErrNoModel)
	}
	return p, nil
}
