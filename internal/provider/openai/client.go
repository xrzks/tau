// Package openai implements tau's provider: the OpenAI chat/completions wire
// format over server-sent events.
package openai

import (
	"bytes"
	"context"
	"encoding/base64"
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
	images := hasImages(req)
	// Cheap preflight: refuse an obviously oversized request before allocating
	// its full body.
	if n := estimateBytes(req); n > requestLimit {
		return nil, requestTooLarge(n, requestLimit)
	}
	wire, err := newWireRequest(req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("provider: encode request: %w", err)
	}
	if len(body) > requestLimit {
		return nil, requestTooLarge(len(body), requestLimit)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("provider: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)

	if c.log != nil {
		if images {
			// A serialized image must never reach a log: log metadata only.
			c.log.Printf("provider request (image payloads withheld): %s", imageLog(req))
		} else {
			c.log.Printf("provider request: %s", body)
		}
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

		perr := newProviderError(resp.StatusCode, strings.TrimSpace(string(msg)), images)
		// A rate limit or a server fault is the provider asking for another
		// request later, not a verdict on this one.
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return nil, &core.TransientError{Err: perr, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
		}
		// A body too large for the provider is the one HTTP rejection tau can
		// answer by compacting the history. Arbitrary 400s are not.
		if resp.StatusCode == http.StatusRequestEntityTooLarge {
			return nil, fmt.Errorf("provider: %w (%v)", core.ErrRequestTooLarge, perr)
		}

		return nil, perr
	}

	return newSSEStream(c.bounded(resp.Body), images), nil
}

// requestLimit bounds the serialized body. It is a variable so boundary tests
// can lower it instead of building a 40 MiB request.
var requestLimit = core.MaxRequestBytes

// requestTooLarge reports a request tau refused to send.
func requestTooLarge(bytes, limit int) error {
	return fmt.Errorf("provider: request is %d bytes; the limit is %d bytes: %w", bytes, limit, core.ErrRequestTooLarge)
}

// hasImages reports whether any message carries an image payload.
func hasImages(req core.Request) bool {
	for _, m := range req.Messages {
		if len(m.Images) > 0 {
			return true
		}
		for _, r := range m.Results {
			if len(r.Images) > 0 {
				return true
			}
		}
	}

	return false
}

// estimateBytes is a cheap upper-bound-ish preflight: it counts the text and
// tools plus the base64 expansion of every image, so an oversized request is
// refused before its body is built.
func estimateBytes(req core.Request) int {
	n := len(req.System) + len(req.Model) + len(req.ReasoningEffort) + 128
	for _, s := range req.Tools {
		n += len(s.Name) + len(s.Description) + len(s.Params) + 128
	}
	for _, m := range req.Messages {
		n += len(m.Text) + 128
		for _, c := range m.Calls {
			n += len(c.ID) + len(c.Name) + len(c.Args) + 128
		}
		for _, p := range m.Images {
			n += imageBytes(p)
		}
		for _, r := range m.Results {
			n += len(r.CallID) + len(r.Content) + 128
			for _, p := range r.Images {
				n += imageBytes(p)
			}
		}
	}

	return n
}

// imageBytes is one image's wire cost: base64 plus its escaped metadata.
func imageBytes(p core.ImagePart) int {
	return (len(p.Data)+2)/3*4 + len(p.Source)*2 + len(p.SHA256) + 512
}

// imageLog is the metadata-only projection of a request that carries images.
func imageLog(req core.Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "model=%s messages=%d tools=%d", req.Model, len(req.Messages), len(req.Tools))
	for _, m := range req.Messages {
		for _, p := range m.Images {
			fmt.Fprintf(&b, "\n  %s image: %s %dx%d -> %dx%d bytes=%d sha256=%s", m.Role, p.Source, p.SourceWidth, p.SourceHeight, p.Width, p.Height, p.Bytes, p.SHA256)
		}
		for _, r := range m.Results {
			for _, p := range r.Images {
				fmt.Fprintf(&b, "\n  result %s image: %s %dx%d -> %dx%d bytes=%d sha256=%s", r.CallID, p.Source, p.SourceWidth, p.SourceHeight, p.Width, p.Height, p.Bytes, p.SHA256)
			}
		}
	}

	return b.String()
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
	// context marks a context-length rejection found in the raw body before an
	// image-bearing request's body was withheld.
	context bool
}

func (e *ProviderError) Error() string {
	return "provider: " + e.StatusError.Error()
}

// Unwrap reports core.ErrContext for a context-length rejection, so the agent
// can classify it with errors.Is without importing this package.
func (e *ProviderError) Unwrap() error {
	if e.context && e.Status == 400 {
		return core.ErrContext
	}

	return nil
}

// newProviderError classifies a non-2xx response. When the request carried
// images, the body is withheld: a provider can echo the whole or a slice of the
// request payload in it, and replacing complete data URLs would not be enough.
func newProviderError(status int, body string, withhold bool) *ProviderError {
	err := &ProviderError{StatusError: httpx.StatusError{Status: status, Body: body}}
	lower := strings.ToLower(body)
	err.context = strings.Contains(lower, "context length") || strings.Contains(lower, "context_length")
	if withhold {
		err.Body = err.category(lower, status)
	}

	return err
}

// category is a safe, allowlisted description of a withheld body.
func (e *ProviderError) category(lower string, status int) string {
	switch {
	case e.context:
		return "context length exceeded"
	case strings.Contains(lower, "image"):
		return fmt.Sprintf("the provider rejected an image (HTTP %d); check that the model supports images", status)
	default:
		return fmt.Sprintf("the provider rejected the request (HTTP %d); its response body was withheld because the request carried image data", status)
	}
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
	Role string `json:"role"`
	// Content is a string for text-only messages, preserving the existing wire
	// shape exactly, and a list of parts only where an image needs one.
	Content    any            `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// wirePart is one content part of an image-bearing message.
type wirePart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

type wireImageURL struct {
	URL string `json:"url"`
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

func newWireRequest(req core.Request) (wireRequest, error) {
	out := wireRequest{
		Model:           req.Model,
		Stream:          true,
		StreamOptions:   &streamOptions{IncludeUsage: true},
		ReasoningEffort: req.ReasoningEffort,
	}

	if req.System != "" {
		out.Messages = append(out.Messages, wireMessage{Role: "system", Content: req.System})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case core.RoleUser:
			content, err := messageContent(m.Role, m.Text, m.Images)
			if err != nil {
				return out, err
			}
			if content != nil {
				out.Messages = append(out.Messages, wireMessage{Role: "user", Content: content})
			}
		case core.RoleAssistant:
			if len(m.Images) > 0 {
				return out, fmt.Errorf("provider: images are not allowed on an assistant message")
			}
			wm := wireMessage{Role: "assistant"}
			if m.Text != "" {
				wm.Content = m.Text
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
			if len(m.Images) > 0 {
				return out, fmt.Errorf("provider: images are not allowed on a system message")
			}
			if m.Text != "" {
				out.Messages = append(out.Messages, wireMessage{Role: "system", Content: m.Text})
			}
		case core.RoleTool:
			if len(m.Images) > 0 {
				return out, fmt.Errorf("provider: images are not allowed on a tool message outside its results")
			}
			for _, result := range m.Results {
				content, err := messageContent(core.RoleTool, result.Content, result.Images)
				if err != nil {
					return out, err
				}
				out.Messages = append(out.Messages, wireMessage{
					Role:       "tool",
					ToolCallID: result.CallID,
					Content:    content,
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

	return out, nil
}

// messageContent builds a message's wire content. Without images it is the plain
// string the wire has always carried, including the empty string a tool result
// sends; with images it is typed parts, data URL first and metadata text after.
func messageContent(role core.Role, text string, images []core.ImagePart) (any, error) {
	if err := validateImages(role, images); err != nil {
		return nil, fmt.Errorf("provider: %w", err)
	}
	if len(images) == 0 {
		if role == core.RoleUser && text == "" {
			return nil, nil
		}

		return text, nil
	}

	parts := make([]wirePart, 0, len(images)+1)
	if text != "" {
		parts = append(parts, wirePart{Type: "text", Text: text})
	}
	for _, p := range images {
		parts = append(parts, wirePart{
			Type:     "image_url",
			ImageURL: &wireImageURL{URL: dataURL(p)},
		})
	}

	return parts, nil
}

// validateImages enforces the payload invariants at the wire boundary, so a
// malformed history fails locally instead of being sent.
func validateImages(role core.Role, images []core.ImagePart) error {
	if len(images) == 0 {
		return nil
	}
	if role != core.RoleUser && role != core.RoleTool {
		return fmt.Errorf("images are not allowed on a %s message", role)
	}
	if len(images) > core.MaxActiveImages {
		return fmt.Errorf("%d images in one message; the limit is %d", len(images), core.MaxActiveImages)
	}
	total := 0
	for i, p := range images {
		if p.MIME != "image/png" && p.MIME != "image/jpeg" {
			return fmt.Errorf("image %d has unsupported MIME type %q", i+1, p.MIME)
		}
		if len(p.Data) == 0 {
			return fmt.Errorf("image %d has no payload", i+1)
		}
		if p.Bytes != len(p.Data) {
			return fmt.Errorf("image %d says %d bytes but carries %d", i+1, p.Bytes, len(p.Data))
		}
		if len(p.Data) > core.MaxImageBytes {
			return fmt.Errorf("image %d is %d bytes; the limit is %d", i+1, len(p.Data), core.MaxImageBytes)
		}
		if p.Width <= 0 || p.Height <= 0 {
			return fmt.Errorf("image %d has non-positive dimensions", i+1)
		}
		total += len(p.Data)
	}
	if total > core.MaxActiveImageBytes {
		return fmt.Errorf("images total %d bytes; the limit is %d", total, core.MaxActiveImageBytes)
	}

	return nil
}

// dataURL builds the inline data URL. This is the only place base64 exists.
func dataURL(p core.ImagePart) string {
	return "data:" + p.MIME + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}
