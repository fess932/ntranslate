package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Pool is the same model served from several machines. It talks to whichever
// one answered last, and when that one goes away it looks for another, so a
// translation carries on as long as any of them is up.
type Pool struct {
	clients []*Client

	mu      sync.Mutex
	current int
}

// NewPool returns a pool over baseURLs, tried in the order given.
func NewPool(baseURLs []string, model string) *Pool {
	p := &Pool{}
	for _, u := range baseURLs {
		if u = strings.TrimSpace(u); u != "" {
			p.clients = append(p.clients, NewClient(u, model))
		}
	}
	return p
}

// SplitURLs reads a comma- or space-separated list of addresses.
func SplitURLs(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
}

// Clients are the machines of the pool, for configuring them further.
func (p *Pool) Clients() []*Client { return p.clients }

// URLs lists every address of the pool.
func (p *Pool) URLs() []string {
	out := make([]string, len(p.clients))
	for i, c := range p.clients {
		out[i] = c.BaseURL
	}
	return out
}

// Model is the model name the pool asks for.
func (p *Pool) Model() string {
	if len(p.clients) == 0 {
		return ""
	}
	return p.clients[0].Model
}

// Active is the address in use, the one that answered last.
func (p *Pool) Active() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.clients) == 0 {
		return ""
	}
	return p.clients[p.current].BaseURL
}

// Ping finds a machine that answers and has the model, starting with the one
// in use, and makes it the one in use.
func (p *Pool) Ping(ctx context.Context) error {
	if len(p.clients) == 0 {
		return fmt.Errorf("%w: no address configured", ErrUnavailable)
	}
	p.mu.Lock()
	start := p.current
	p.mu.Unlock()
	var errs []error
	for k := range p.clients {
		i := (start + k) % len(p.clients)
		err := p.clients[i].Ping(ctx)
		if err == nil {
			p.mu.Lock()
			p.current = i
			p.mu.Unlock()
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", p.clients[i].BaseURL, err))
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, errors.Join(errs...))
}

// JSON implements JSONModel on the machine in use, moving to another one if it
// stops answering mid-way.
func (p *Pool) JSON(ctx context.Context, system, user string, schema map[string]any, out any) (Usage, error) {
	if len(p.clients) == 0 {
		return Usage{}, fmt.Errorf("%w: no address configured", ErrUnavailable)
	}
	p.mu.Lock()
	c := p.clients[p.current]
	p.mu.Unlock()
	u, err := c.JSON(ctx, system, user, schema, out)
	if !errors.Is(err, ErrUnavailable) || len(p.clients) == 1 {
		return u, err
	}
	if perr := p.Ping(ctx); perr != nil {
		return u, perr
	}
	p.mu.Lock()
	c = p.clients[p.current]
	p.mu.Unlock()
	return c.JSON(ctx, system, user, schema, out)
}
