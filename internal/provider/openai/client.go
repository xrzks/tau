// Package openai implements tau's provider: the OpenAI chat/completions wire
// format over server-sent events. DeepSeek is the default server.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/httpx"
)

// Timeouts for the default client. A stalled endpoint must fail a headless run
// rather than hang it: without these, only a signal or the TUI interrupt ends
// the request.
const (
	// defaultResponseHeaderTimeout bounds the wait for response headers, which
	// covers a server that accepts the request and then says nothing. The dial
	// and TLS handshake bounds come from httpx.
	defaultResponseHeaderTimeout = 60 * time.Second
	// defaultIdleTimeout bounds the gap between two reads of the response body.
	// SSE keep-alive comments count as traffic, so a slow but healthy stream
	// survives; a connection that goes quiet fails.
	defaultIdleTimeout = 90 * time.Second
)

// Config configures the client.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	// IdleTimeout bounds the gap between bytes read from an open stream. Zero
	// means defaultIdleTimeout; a negative value disables the watchdog. It
	// applies to a supplied HTTPClient too, whose own timeouts are left alone.
	IdleTimeout time.Duration
	Log         *log.Logger
}

// Client is an OpenAI-compatible chat/completions provider.
type Client struct {
	apiKey      string
	baseURL     string
	http        *http.Client
	idleTimeout time.Duration
	log         *log.Logger
}

// New returns a client. An empty BaseURL means api.deepseek.com. A nil
// HTTPClient means a default client whose transport bounds the dial, the TLS
// handshake and the wait for response headers; see defaultIdleTimeout for the
// body watchdog, which every client gets.
func New(cfg Config) *Client {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = "https://api.deepseek.com"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = newHTTPClient()
	}
	idle := cfg.IdleTimeout
	if idle == 0 {
		idle = defaultIdleTimeout
	}
	if idle < 0 {
		idle = 0
	}

	return &Client{
		apiKey:      cfg.APIKey,
		baseURL:     base,
		http:        hc,
		idleTimeout: idle,
		log:         cfg.Log,
	}
}

// newHTTPClient is the default client: every pre-stream wait bounded, with the
// shared transport.
func newHTTPClient() *http.Client {
	return httpx.NewClient(defaultResponseHeaderTimeout)
}

// Stream implements core.Stream's producer side.
func (c *Client) Stream(ctx context.Context, req core.Request) (core.Stream, error) {
	body, err := json.Marshal(newWireRequest(req))
	if err != nil {
		return nil, fmt.Errorf("provider: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("provider: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	if c.log != nil {
		c.log.Printf("provider request: %s", body)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("provider: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rc := c.bounded(resp.Body)
		msg, _ := io.ReadAll(io.LimitReader(rc, 64<<10))
		_ = rc.Close()

		return nil, &ProviderError{StatusError: httpx.StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(msg))}}
	}

	return newSSEStream(c.bounded(resp.Body)), nil
}

// bounded wraps a response body in the idle watchdog, so every body read after
// the headers is bounded, including reading a non-2xx error body.
func (c *Client) bounded(body io.ReadCloser) io.ReadCloser {
	if c.idleTimeout > 0 {
		return newIdleReader(body, c.idleTimeout)
	}

	return body
}

// ProviderError is a non-2xx response.
type ProviderError struct {
	httpx.StatusError
}

func (e *ProviderError) Error() string {
	return "provider: " + e.StatusError.Error()
}

// Unwrap reports core.ErrContext for a context-length rejection, so the agent
// can classify it with errors.Is without importing this package.
func (e *ProviderError) Unwrap() error {
	if e.Status != 400 {
		return nil
	}
	body := strings.ToLower(e.Body)
	if strings.Contains(body, "context length") || strings.Contains(body, "context_length") {
		return core.ErrContext
	}

	return nil
}

// Wire types -----------------------------------------------------------------

type wireRequest struct {
	Model           string         `json:"model"`
	Messages        []wireMessage  `json:"messages"`
	Tools           []wireTool     `json:"tools,omitempty"`
	Stream          bool           `json:"stream"`
	StreamOptions   *streamOptions `json:"stream_options,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireTool struct {
	Type     string             `json:"type"`
	Function wireFunctionSchema `json:"function"`
}

type wireFunctionSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

func newWireRequest(req core.Request) wireRequest {
	out := wireRequest{
		Model:           req.Model,
		Stream:          true,
		StreamOptions:   &streamOptions{IncludeUsage: true},
		ReasoningEffort: req.ReasoningEffort,
	}

	if req.System != "" {
		s := req.System
		out.Messages = append(out.Messages, wireMessage{Role: "system", Content: &s})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case core.RoleUser:
			if m.Text != "" {
				out.Messages = append(out.Messages, wireMessage{Role: "user", Content: &m.Text})
			}
		case core.RoleAssistant:
			wm := wireMessage{Role: "assistant"}
			if m.Text != "" {
				wm.Content = &m.Text
			}
			for _, call := range m.Calls {
				args := string(call.Args)
				if args == "" {
					args = "{}"
				}
				wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
					ID:   call.ID,
					Type: "function",
					Function: wireFunctionCall{
						Name:      call.Name,
						Arguments: args,
					},
				})
			}
			if wm.Content != nil || len(wm.ToolCalls) > 0 {
				out.Messages = append(out.Messages, wm)
			}
		case core.RoleSystem:
			if m.Text != "" {
				out.Messages = append(out.Messages, wireMessage{Role: "system", Content: &m.Text})
			}
		case core.RoleTool:
			for _, result := range m.Results {
				content := result.Content
				out.Messages = append(out.Messages, wireMessage{
					Role:       "tool",
					ToolCallID: result.CallID,
					Content:    &content,
				})
			}
		}
	}

	for _, s := range req.Tools {
		params := s.Params
		if len(params) == 0 {
			params = json.RawMessage("{}")
		}
		out.Tools = append(out.Tools, wireTool{
			Type: "function",
			Function: wireFunctionSchema{
				Name:        s.Name,
				Description: s.Description,
				Parameters:  params,
			},
		})
	}

	return out
}
