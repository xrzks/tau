package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/openai"
)

// Replay is the usable state rebuilt from a session transcript. Messages is the
// exact active context the model would have seen; History is what the user
// watched since the last /new.
type Replay struct {
	Sid    string
	Cwd    string
	Meta   Meta
	Effort string
	// ReadOnly is the posture the session ended in.
	ReadOnly    bool
	ReadOnlySet bool
	Messages    []openai.Message
	History     []openai.Message
	// Repairs are synthetic results for calls that never resolved. A resuming
	// process writes them to the file before it continues.
	Repairs     []openai.Message
	Seq         int
	Usage       *openai.Usage
	Compactions int
	// PromptTokens is the last prompt size that describes the active context;
	// a compaction resets it just as the live loop does.
	PromptTokens int
	// Truncated reports a final line the process did not finish writing.
	Truncated bool
}

// SessionSummary is what a session list shows about one transcript.
type SessionSummary struct {
	Sid   string
	Cwd   string
	First string // first user message since the last /new
	// Prompts counts the user messages since the last /new.
	Prompts int
	// Updated is the last timestamp the transcript records, which is when the
	// session was last active.
	Updated time.Time
	// Resumable is false for a transcript written before records carried the
	// current envelope: its text reads, but LoadSession cannot replay it.
	Resumable bool
}

// ReadSummary scans a transcript for the few records a session list needs. It
// ignores records a full load might reject, so an old compaction does not hide
// a session from the list.
func ReadSummary(r io.Reader) (SessionSummary, error) {
	var out SessionSummary
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if text := strings.TrimSpace(line); text != "" {
			var rec sessionLine
			if json.Unmarshal([]byte(text), &rec) == nil {
				if rec.Sid != "" {
					out.Sid = rec.Sid
				}
				if rec.Cwd != "" {
					out.Cwd = rec.Cwd
				}
				if rec.V > 0 {
					out.Resumable = true
				}
				if ts, err := time.Parse(time.RFC3339Nano, rec.Ts); err == nil {
					out.Updated = ts
				}
				switch rec.Type {
				case "new":
					out.First, out.Prompts = "", 0
				case "":
					if rec.Role == openai.RoleUser && rec.Text != "" {
						out.Prompts++
						if out.First == "" {
							out.First = firstPromptLine(rec.Text)
						}
					}
				}
			}
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// firstPromptLine is the first non-empty line of a prompt, so a summary stays
// on one row.
func firstPromptLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}

	return ""
}

// sessionLine is the flattened shape of one JSONL record: the header, a
// message's fields, or one typed record's payload. Version 1 repeated the
// session context on every line, so those fields stay readable here.
type sessionLine struct {
	V   int    `json:"v"`
	Seq int    `json:"seq"`
	Ts  string `json:"ts"`
	Sid string `json:"sid"`
	// Model and Cwd are read from the header in version 2.
	Model string `json:"model"`
	Cwd   string `json:"cwd"`
	Type  string `json:"type"`

	Role  openai.Role       `json:"role"`
	Text  string            `json:"text"`
	Calls []openai.CallPart `json:"calls"`
	Usage *openai.Usage     `json:"usage"`
	// Call, Out, Err and Intr are the one result a version 2 tool record
	// carries on the line itself.
	Call    string              `json:"call"`
	Out     string              `json:"out"`
	Err     bool                `json:"err"`
	Intr    bool                `json:"intr"`
	Results []openai.ResultPart `json:"results"`

	Effort        string   `json:"effort"`
	BaseURL       string   `json:"base_url"`
	Argv          []string `json:"argv"`
	ReadOnly      *bool    `json:"read_only"`
	ContextBudget int      `json:"context_budget"`
	NoSandbox     bool     `json:"no_sandbox"`

	Removed int    `json:"removed"`
	Kept    int    `json:"kept"`
	Summary string `json:"summary"`
	Task    bool   `json:"task"`
	Stubs   []Stub `json:"stubs"`

	Resumed bool `json:"resumed"`
}

// LoadSession reads a transcript and rebuilds its active context. A compaction
// with no recorded summary fails the load: guessing what it replaced would
// silently change the conversation the next request carries.
func LoadSession(r io.Reader) (*Replay, error) {
	out := &Replay{}
	br := bufio.NewReader(r)
	for n := 1; ; n++ {
		line, err := br.ReadString('\n')
		text := strings.TrimSpace(line)
		if text != "" {
			var rec sessionLine
			if uerr := json.Unmarshal([]byte(text), &rec); uerr != nil {
				if err == io.EOF && !strings.HasSuffix(line, "\n") {
					// A process killed mid-write leaves a partial final record.
					out.Truncated = true
				} else {
					return nil, fmt.Errorf("session line %d: %w", n, uerr)
				}
			} else if uerr := out.apply(rec); uerr != nil {
				return nil, fmt.Errorf("session line %d: %w", n, uerr)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("session line %d: %w", n, err)
		}
	}
	out.closeInterrupted()

	return out, nil
}

func (r *Replay) apply(rec sessionLine) error {
	if rec.V != 0 && rec.V > SessionVersion {
		return fmt.Errorf("transcript version %d is newer than this tau (version %d)", rec.V, SessionVersion)
	}
	if rec.Seq > r.Seq {
		r.Seq = rec.Seq
	}
	if rec.Sid != "" {
		r.Sid = rec.Sid
	}
	if rec.Cwd != "" {
		r.Cwd = rec.Cwd
	}

	switch rec.Type {
	case "meta":
		r.Meta = Meta{
			Effort:        rec.Effort,
			BaseURL:       rec.BaseURL,
			Argv:          rec.Argv,
			ReadOnly:      rec.ReadOnly != nil && *rec.ReadOnly,
			ContextBudget: rec.ContextBudget,
			NoSandbox:     rec.NoSandbox,
		}
		if rec.Effort != "" {
			r.Effort = rec.Effort
		}
		if rec.ReadOnly != nil {
			r.ReadOnly, r.ReadOnlySet = *rec.ReadOnly, true
		}
		return nil

	case "new":
		// /new clears both what the model sees and what the user watched.
		r.Messages = nil
		r.History = nil
		r.Compactions = 0
		r.PromptTokens = 0
		r.Usage = nil
		return nil

	case "config":
		if rec.Effort != "" {
			r.Effort = rec.Effort
		}
		if rec.ReadOnly != nil {
			r.ReadOnly, r.ReadOnlySet = *rec.ReadOnly, true
		}
		return nil

	case "compact":
		if rec.Summary == "" {
			return fmt.Errorf("compaction at seq %d has no recorded summary; this transcript predates resumable compactions", rec.Seq)
		}
		if err := r.compact(rec); err != nil {
			return err
		}
		r.Compactions++
		r.PromptTokens = 0
		return nil

	case "prune":
		next, missing := applyStubs(r.Messages, rec.Stubs)
		if len(missing) > 0 {
			return fmt.Errorf("pruning at seq %d stubs call %s, which has no result in the active context", rec.Seq, missing[0])
		}
		// History keeps what the user watched; only the model's context shrinks.
		r.Messages = next
		r.Compactions++
		r.PromptTokens = 0
		return nil

	case "":
		if rec.Role == "" {
			return fmt.Errorf("record at seq %d has neither a type nor a role", rec.Seq)
		}
		results := rec.Results
		if results == nil && rec.Call != "" {
			results = []openai.ResultPart{{
				CallID:      rec.Call,
				Content:     rec.Out,
				IsError:     rec.Err,
				Interrupted: rec.Intr,
			}}
		}
		msg := openai.Message{
			Role:    rec.Role,
			Text:    rec.Text,
			Calls:   rec.Calls,
			Results: results,
			Usage:   rec.Usage,
		}
		r.Messages = append(r.Messages, msg)
		r.History = append(r.History, msg)
		if rec.Usage != nil {
			r.Usage = rec.Usage
			r.PromptTokens = rec.Usage.In
		}
		return nil
	}

	return fmt.Errorf("unknown record type %q", rec.Type)
}

// compact applies one recorded compaction to the active context, using the
// same rule the live loop used.
func (r *Replay) compact(rec sessionLine) error {
	n := len(r.Messages)
	if rec.Removed < 0 || rec.Kept < 0 || rec.Removed+rec.Kept != n {
		return fmt.Errorf("compaction says %d removed and %d kept, but the active context has %d messages", rec.Removed, rec.Kept, n)
	}

	cut := rec.Removed
	var task *openai.Message
	if rec.Task {
		cut++
	}
	if cut > n {
		return fmt.Errorf("compaction cut %d is past the %d active messages", cut, n)
	}
	if rec.Task {
		u := lastUserIndex(r.Messages[:cut])
		if u < 0 {
			return fmt.Errorf("compaction kept a task but the head has no user message")
		}
		m := r.Messages[u]
		task = &m
	}

	next := make([]openai.Message, 0, rec.Kept+1)
	next = append(next, openai.Message{Role: openai.RoleSystem, Text: summaryNote(rec.Summary, rec.Removed, rec.Task)})
	if task != nil {
		next = append(next, *task)
	}
	next = append(next, r.Messages[cut:]...)
	if len(next) != rec.Kept+1 {
		return fmt.Errorf("compaction rebuilt %d messages, want the summary plus %d kept", len(next), rec.Kept)
	}
	r.Messages = next

	return nil
}

// closeInterrupted gives every call that never received a result an error
// result, so the next request is not missing an answer for a call it carries.
func (r *Replay) closeInterrupted() {
	open := make(map[string]openai.CallPart)
	var order []string
	for _, m := range r.Messages {
		for _, c := range m.Calls {
			if _, seen := open[c.ID]; !seen {
				order = append(order, c.ID)
			}
			open[c.ID] = c
		}
		for _, res := range m.Results {
			delete(open, res.CallID)
		}
	}

	var msg openai.Message
	msg.Role = openai.RoleTool
	for _, id := range order {
		if _, ok := open[id]; !ok {
			continue
		}
		msg.Results = append(msg.Results, openai.ResultPart{
			CallID:      id,
			Content:     "interrupted: the transcript ended before this call returned",
			IsError:     true,
			Interrupted: true,
		})
	}
	if len(msg.Results) == 0 {
		return
	}
	r.Messages = append(r.Messages, msg)
	r.History = append(r.History, msg)
	r.Repairs = append(r.Repairs, msg)
}
