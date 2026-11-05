// Package core holds the types shared by the agent loop, its providers and its
// tools.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrContext means the provider rejected the request because the conversation is
// too long.
var ErrContext = errors.New("context length exceeded")

// ErrRequestTooLarge means the request itself would exceed the provider's body
// limit. Compacting the history can shrink it; resending it unchanged cannot.
var ErrRequestTooLarge = errors.New("request too large")

// Bounds on the image payloads one request carries. They cap encoded bytes, not
// process memory: decode surfaces and base64 live beside them.
const (
	MaxImageBytes       = 8 << 20
	MaxActiveImages     = 16
	MaxActiveImageBytes = 16 << 20
	// MaxRequestBytes bounds the serialized body, including the system prompt,
	// tools, history and base64 expansion.
	MaxRequestBytes = 40 << 20
)

// TransientError marks a provider failure worth another request: a rate limit, a
// server error, or a connection that failed before the response produced anything.
type TransientError struct {
	Err        error
	RetryAfter time.Duration
}

func (e *TransientError) Error() string { return e.Err.Error() }

func (e *TransientError) Unwrap() error { return e.Err }

// Role identifies who produced a Message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	// RoleSystem is a mid-transcript message from the harness, not the user:
	// today only a /ro flip, which the model must see where it happened.
	RoleSystem Role = "system"
)

// Message is one turn in the transcript.
type Message struct {
	Role    Role         `json:"role"`
	Text    string       `json:"text,omitempty"`
	Calls   []CallPart   `json:"calls,omitempty"`
	Results []ResultPart `json:"results,omitempty"`
	// Usage is the token accounting for the step that produced an assistant message.
	Usage *Usage `json:"usage,omitempty"`
}

// CallPart is one tool call issued by the assistant.
type CallPart struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// ResultPart is the outcome of one CallPart.
type ResultPart struct {
	CallID  string `json:"call_id"`
	Content string `json:"content,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
	// Interrupted marks a result tau supplied because the call did not finish:
	// the user cancelled the run, or the process ended before the tool returned.
	Interrupted bool `json:"interrupted,omitempty"`
	// Images are the pictures this result carries, in order. They are only set
	// on a successful call, and only a read produces them. Nothing here reaches
	// a transcript: an image lives in the conversation until the process ends.
	Images []ImagePart `json:"-"`
}

// ImagePart is one encoded image: the pixels a read returned. Everything about
// it is memory only, except the dimensions and the source path the read already
// reports in the result text.
type ImagePart struct {
	// Source is the path the read actually opened.
	Source string
	MIME   string
	// SourceWidth and SourceHeight are the raster dimensions as decoded, before
	// any orientation correction. Width and Height are what was transmitted.
	SourceWidth  int
	SourceHeight int
	Width        int
	Height       int
	// Rotated reports an applied EXIF orientation. It cannot be derived from the
	// dimensions: a mirror keeps them.
	Rotated bool
	// Data is the encoded payload. Consumers treat it as immutable.
	Data []byte
}

// Describe is the one metadata line for an image: format, source and transmitted
// dimensions, plus the orientation note. The call site adds its own provenance,
// such as the source path or the call it belongs to.
func (p ImagePart) Describe() string {
	name := strings.ToUpper(strings.TrimPrefix(p.MIME, "image/"))
	s := fmt.Sprintf("%s image: %dx%d", name, p.SourceWidth, p.SourceHeight)
	if p.Width != p.SourceWidth || p.Height != p.SourceHeight {
		s += fmt.Sprintf(" -> %dx%d", p.Width, p.Height)
	}
	if p.Rotated {
		s += "; orientation corrected"
	}

	return s
}

// ToolOutput is what one tool call returns: text plus the images it produced.
type ToolOutput struct {
	Text   string
	Images []ImagePart
}

// Usage is token accounting for one step.
type Usage struct {
	In        int `json:"in"`
	Out       int `json:"out"`
	CacheRead int `json:"cache_read,omitempty"`
}

// Schema is the JSON Schema advertised to the model, plus the dispatch name.
type Schema struct {
	Name        string
	Description string
	Params      json.RawMessage
}

// Request is one provider completion request.
type Request struct {
	Model    string
	System   string
	Messages []Message
	Tools    []Schema
	// ReasoningEffort is the provider's thinking level ("low", "high" or "max").
	ReasoningEffort string
}

// Stream is one in-flight completion.
type Stream interface {
	Recv() (Chunk, error)
	Close() error
}

// Chunk is one increment of a completion.
type Chunk struct {
	Text  string
	Call  *CallPart
	Usage *Usage
	// Notice is a harness-facing note about the completion, such as a response
	// cut off by the output limit.
	Notice string
}
