// Package core holds the types shared by the agent loop, its providers and its
// tools.
package core

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrContext means the provider rejected the request because the conversation is
// too long.
var ErrContext = errors.New("context length exceeded")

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
