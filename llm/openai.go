// Package llm talks to a model through the OpenAI-compatible chat API that
// LM Studio, Ollama, llama.cpp server and vLLM all expose.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Usage is what one call cost in tokens.
type Usage struct {
	Prompt     int
	Completion int
	Reasoning  int
}

// JSONModel answers with a JSON document that matches a schema.
type JSONModel interface {
	JSON(ctx context.Context, system, user string, schema map[string]any, out any) (Usage, error)
}

// Client is a JSONModel served over HTTP.
type Client struct {
	BaseURL     string
	Model       string
	APIKey      string
	Temperature float64
	// Think lets a reasoning model think before it answers. Off by default:
	// for translation it costs about four times the time for little gain.
	Think bool
	HTTP  *http.Client
}

// NewClient returns a client for baseURL such as http://127.0.0.1:1234/v1.
func NewClient(baseURL, model string) *Client {
	return &Client{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		Model:       model,
		Temperature: 0.3,
		HTTP:        &http.Client{Timeout: 20 * time.Minute},
	}
}

type chatRequest struct {
	Model           string         `json:"model"`
	Messages        []chatMessage  `json:"messages"`
	Temperature     float64        `json:"temperature"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	ResponseFormat  responseFormat `json:"response_format"`
	MaxTokens       int            `json:"max_tokens,omitempty"`
	// llama.cpp's DRY sampler; other servers ignore the fields.
	DryMultiplier    float64 `json:"dry_multiplier,omitempty"`
	DryBase          float64 `json:"dry_base,omitempty"`
	DryAllowedLength int     `json:"dry_allowed_length,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens            int `json:"prompt_tokens"`
		CompletionTokens        int `json:"completion_tokens"`
		CompletionTokensDetails struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// ErrUnavailable means the model server did not answer at all: the machine
// with the GPU is off, asleep, or the server is not running.
var ErrUnavailable = errors.New("llm: the model server is not reachable")

// Ping checks that the server answers and knows the model.
func (c *Client) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/models", nil)
	if err != nil {
		return err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return fmt.Errorf("%w: %s", ErrUnavailable, resp.Status)
	}
	for _, m := range list.Data {
		if m.ID == c.Model {
			return nil
		}
	}
	return fmt.Errorf("%w: the server does not have the model %q", ErrUnavailable, c.Model)
}

// ErrTruncated means the model stopped at its token limit mid-answer.
var ErrTruncated = errors.New("llm: answer cut off at the token limit")

// JSON implements JSONModel.
func (c *Client) JSON(ctx context.Context, system, user string, schema map[string]any, out any) (Usage, error) {
	req := chatRequest{
		Model: c.Model,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Temperature: c.Temperature,
		ResponseFormat: responseFormat{
			Type:       "json_schema",
			JSONSchema: jsonSchema{Name: "answer", Strict: true, Schema: schema},
		},
	}
	if !c.Think {
		req.ReasoningEffort = "none"
	}
	l := LimitsOf(ctx)
	req.MaxTokens = l.MaxTokens
	if l.Temperature > 0 {
		req.Temperature = l.Temperature
	}
	if l.NoRepeats {
		req.DryMultiplier, req.DryBase, req.DryAllowedLength = 0.8, 1.75, 3
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Usage{}, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Usage{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return Usage{}, ctx.Err()
		}
		return Usage{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return Usage{}, fmt.Errorf("llm: read answer: %w", err)
	}
	var cr chatResponse
	if err := json.Unmarshal(raw, &cr); err != nil {
		return Usage{}, fmt.Errorf("llm: %s: %.300s", resp.Status, raw)
	}
	if cr.Error != nil {
		return Usage{}, fmt.Errorf("llm: %s", cr.Error.Message)
	}
	if resp.StatusCode != http.StatusOK || len(cr.Choices) == 0 {
		return Usage{}, fmt.Errorf("llm: %s: %.300s", resp.Status, raw)
	}
	u := Usage{
		Prompt:     cr.Usage.PromptTokens,
		Completion: cr.Usage.CompletionTokens,
		Reasoning:  cr.Usage.CompletionTokensDetails.ReasoningTokens,
	}
	if cr.Choices[0].FinishReason == "length" {
		return u, fmt.Errorf("%w after %d tokens, ending %q", ErrTruncated, u.Completion, ending(cr.Choices[0].Message.Content, 160))
	}
	if err := json.Unmarshal([]byte(cr.Choices[0].Message.Content), out); err != nil {
		return u, fmt.Errorf("llm: answer is not the JSON asked for: %w", err)
	}
	return u, nil
}

func ending(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}
