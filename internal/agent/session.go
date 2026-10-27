package agent

import (
	"encoding/json"
	"io"

	"github.com/xrzks/tau/internal/core"
)

// Session is the transcript on disk: every message the loop adds is written as
// one JSON object per line. It is write-only; tau never replays a session.
// The loop appends from the run goroutine only, so Session needs no lock.
type Session struct {
	enc *json.Encoder
}

// NewSession returns a session that appends JSONL records to w.
func NewSession(w io.Writer) *Session {
	return &Session{enc: json.NewEncoder(w)}
}

// Record writes one message. The record is tau's own format, not the provider
// wire format, so it can change independently of it.
func (s *Session) Record(m core.Message) error {
	return s.enc.Encode(newRecord(m))
}

// record is the JSONL form of core.Message. Fields are omitted when empty so a
// line stays readable, and names are snake_case because they are a file format,
// not Go fields.
type record struct {
	Role    core.Role      `json:"role"`
	Text    string         `json:"text,omitempty"`
	Calls   []callRecord   `json:"calls,omitempty"`
	Results []resultRecord `json:"results,omitempty"`
}

type callRecord struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type resultRecord struct {
	CallID  string `json:"call_id"`
	Content string `json:"content,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

func newRecord(m core.Message) record {
	r := record{Role: m.Role, Text: m.Text}
	for _, c := range m.Calls {
		r.Calls = append(r.Calls, callRecord{ID: c.ID, Name: c.Name, Args: c.Args})
	}
	for _, res := range m.Results {
		r.Results = append(r.Results, resultRecord{CallID: res.CallID, Content: res.Content, IsError: res.IsError})
	}

	return r
}
