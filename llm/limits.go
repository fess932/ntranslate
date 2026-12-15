package llm

import "context"

// Limits bound one request. A zero field leaves the client's own setting.
type Limits struct {
	// MaxTokens caps the answer, so a model caught repeating itself stops
	// at a size no honest answer reaches instead of filling the context.
	MaxTokens int
	// Temperature replaces the client's for this request.
	Temperature float64
	// NoRepeats asks llama.cpp's DRY sampler to penalise a long stretch of
	// text the answer has already written. Off by default: it also sees the
	// prompt, and would push the model away from the glossary and examples
	// it is meant to copy from.
	NoRepeats bool
}

type limitsKey struct{}

// WithLimits makes every request made with ctx keep to l.
func WithLimits(ctx context.Context, l Limits) context.Context {
	return context.WithValue(ctx, limitsKey{}, l)
}

// LimitsOf is what WithLimits put into ctx.
func LimitsOf(ctx context.Context) Limits {
	l, _ := ctx.Value(limitsKey{}).(Limits)
	return l
}
