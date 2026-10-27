// Package core holds the types shared by the agent loop, its providers and
// its tools. It imports nothing from tau.
package core

import (
	"encoding/json"
	"errors"
)

// ErrContext means the provider rejected the request because the conversation
// is too long. v1 has no compaction (D10).
var ErrContext = errors.New("context length exceeded")

// Role identifies who produced a Message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one turn in the transcript. Text holds user and assistant text,
// Calls the tool calls an assistant step issued, and Results the outcome of
// those calls (one message per result).
type Message struct {
	Role    Role
	Text    string
	Calls   []CallPart
	Results []ResultPart
}

// CallPart is one tool call issued by the assistant.
type CallPart struct {
	ID   string
	Name string
	Args json.RawMessage
}

// ResultPart is the outcome of one CallPart.
type ResultPart struct {
	CallID  string
	Content string
	IsError bool
}

// Usage is token accounting for one step.
type Usage struct {
	In, Out, CacheRead int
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
