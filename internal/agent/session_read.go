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
	Sid      string
	Cwd      string
	Meta     Meta
	Effort   string
	Messages []openai.Message
	History  []openai.Message
	// Repairs are synthetic results for calls that never resolved. A resuming
	// process writes them to the file before it continues.
	Repairs []openai.Message
	Seq     int
	Usage   *openai.Usage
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
// ignores records a full load might reject.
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

	Effort    string   `json:"effort"`
	BaseURL   string   `json:"base_url"`
	Argv      []string `json:"argv"`
	NoCwd     bool     `json:"no_cwd"`
	NoSandbox bool     `json:"no_sandbox"`

	Resumed bool `json:"resumed"`
}

// LoadSession reads a transcript and rebuilds its active context. A transcript
// an older tau compacted fails the load: this one no longer replays
// compactions, and guessing what one replaced would silently change the
// conversation the next request carries.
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
			Effort:    rec.Effort,
			BaseURL:   rec.BaseURL,
			Argv:      rec.Argv,
			NoCwd:     rec.NoCwd,
			NoSandbox: rec.NoSandbox,
		}
		if rec.Effort != "" {
			r.Effort = rec.Effort
		}
		return nil

	case "new":
		// /new clears both what the model sees and what the user watched.
		r.Messages = nil
		r.History = nil
		r.Usage = nil
		return nil

	case "config":
		if rec.Effort != "" {
			r.Effort = rec.Effort
		}
		return nil

	case "compact", "prune":
		return fmt.Errorf("an older tau compacted this transcript at seq %d, and compacted transcripts can no longer be continued", rec.Seq)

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
		}
		return nil
	}

	return fmt.Errorf("unknown record type %q", rec.Type)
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
