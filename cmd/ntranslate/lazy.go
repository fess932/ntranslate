package main

import (
	"context"
	"sync"

	"github.com/fess932/ntranslate/llm"
)

// lazy starts the model when it is first needed: a game whose lines are all
// known already needs none.
type lazy struct {
	*llm.Client
	workers int
	once    sync.Once
	err     error
}

func (l *lazy) JSON(ctx context.Context, system, user string, schema map[string]any, out any) (llm.Usage, error) {
	l.once.Do(func() { l.err = llm.StartLMStudio(ctx, l.BaseURL, l.Model, 6144, l.workers) })
	if l.err != nil {
		return llm.Usage{}, l.err
	}
	return l.Client.JSON(ctx, system, user, schema, out)
}
