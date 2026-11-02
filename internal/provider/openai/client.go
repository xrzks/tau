// Package openai implements tau's provider: the OpenAI chat/completions wire
// format over server-sent events.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/httpx"
)

// Timeouts for the default client.
const (
	// defaultResponseHeaderTimeout bounds the wait for response headers, which covers
	// a server that accepts the request and then says nothing.
	defaultResponseHeaderTimeout = 60 * time.Second
	// defaultIdleTimeout bounds the gap between two reads of the response body.
	defaultIdleTimeout = 90 * time.Second
)

// Config configures the client.
type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	// IdleTimeout bounds the gap between bytes read from an open stream.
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

// New returns a client.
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
		// A request that never got a response failed on the wire: a dial reset, a
		// timeout, a dropped TLS handshake.
		if ctx.Err() == nil && isWireError(err) {
			err = &core.TransientError{Err: err}
		}

		return nil, fmt.Errorf("provider: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rc := c.bounded(resp.Body)
		msg, _ := io.ReadAll(io.LimitReader(rc, 64<<10))
		_ = rc.Close()

		perr := &ProviderError{StatusError: httpx.StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(msg))}}
		// A rate limit or a server fault is the provider asking for another
		// request later, not a verdict on this one.
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return nil, &core.TransientError{Err: perr, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
		}

		return nil, perr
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

// isWireError reports whether a failed round trip failed on the network rather
// than on the request it carried. http.Client wraps every round-trip failure in
// a *url.Error, which satisfies net.Error whatever its cause, so the cause
// decides: a malformed base URL must not pass as a dropped connection.
func isWireError(err error) bool {
	for {
		var ue *url.Error
		if !errors.As(err, &ue) {
			break
		}

		err = ue.Err
	}

	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}

	// A connection that dies mid-response surfaces as a plain EOF.
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe)
}

// retryAfter parses the Retry-After header, which a server sends either as a
// number of seconds or as an HTTP date.
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}

		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}

	return 0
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
