// Package core holds the types shared by the agent loop, its providers and
// its tools. It imports nothing from tau.
package core

import (
	"encoding/json"
	"errors"
)

// ErrContext means the provider rejected the request because the conversation
// is too long. The agent compacts the transcript and retries the step once
// before it reports this.
var ErrContext = errors.New("context length exceeded")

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

// Message is one turn in the transcript. Text holds user and assistant text,
// Calls the tool calls an assistant step issued, and Results the outcome of
// those calls (one message per result).
// The JSON tags are the on-disk transcript format. Providers build their own
// wire types, so these do not leak into a completion request.
type Message struct {
	Role    Role         `json:"role"`
	Text    string       `json:"text,omitempty"`
	Calls   []CallPart   `json:"calls,omitempty"`
	Results []ResultPart `json:"results,omitempty"`
	// Usage is the token accounting for the step that produced an assistant
	// message. It is transcript-only: providers ignore it.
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

// Usage is token accounting for one step. In counts the whole prompt, so
// values from different steps are not additive.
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
	// ReasoningEffort is the provider's thinking level ("low", "high" or
	// "max"). An empty value leaves the field out and takes the server default.
	ReasoningEffort string
}

// Stream is one in-flight completion. Recv returns io.EOF at a clean end; any
// other error is fatal. Close is required and idempotent.
type Stream interface {
	Recv() (Chunk, error)
	Close() error
}

// Chunk is one increment of a completion. Text is a delta; Call is a fully
// assembled tool call; Usage appears on the final chunk.
type Chunk struct {
	Text  string
	Call  *CallPart
	Usage *Usage
}
