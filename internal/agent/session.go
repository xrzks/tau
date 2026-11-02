package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/xrzks/tau/internal/core"
)

// SessionVersion is the layout version of a transcript.
const SessionVersion = 1

// Info is the context stamped on every record.
type Info struct {
	Session string // transcript file stem, also the sid field
	Model   string
	Cwd     string
}

// Session is the transcript on disk: every message the loop adds is written as one
// JSON object per line, preceded by the run's context.
type Session struct {
	w    io.Writer
	enc  *json.Encoder
	info Info
	seq  int
	meta []byte // staged meta line, written just before the first message
	// pending holds records that happened before the first message, so a run
	// that never sends one still leaves no file.
	pending [][]byte
	started bool
	now     func() time.Time // replaced in tests
}

// NewSession returns a session that appends JSONL records to w.
func NewSession(w io.Writer, info Info) *Session {
	return &Session{w: w, enc: json.NewEncoder(w), info: info, now: time.Now}
}

// timestampLayout is RFC 3339 with milliseconds, always UTC, so timestamps sort
// as strings and parse anywhere.
const timestampLayout = "2006-01-02T15:04:05.000Z07:00"

// envelope opens every record, meta and message alike.
type envelope struct {
	V     int    `json:"v"`
	Seq   int    `json:"seq"`
	Ts    string `json:"ts"`
	Sid   string `json:"sid,omitempty"`
	Model string `json:"model,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

// next stamps one record.
func (s *Session) next() envelope {
	s.seq++

	return envelope{
		V:     SessionVersion,
		Seq:   s.seq,
		Ts:    s.now().UTC().Format(timestampLayout),
		Sid:   s.info.Session,
		Model: s.info.Model,
		Cwd:   s.info.Cwd,
	}
}

// Meta is the first record: the run's inputs that do not repeat per message.
type Meta struct {
	Effort        string   `json:"effort,omitempty"`
	BaseURL       string   `json:"base_url,omitempty"`
	Argv          []string `json:"argv,omitempty"`
	ReadOnly      bool     `json:"read_only"`
	ContextBudget int      `json:"context_budget,omitempty"`
	// NoSandbox records a run that was started outside the container boundary.
	NoSandbox bool `json:"no_sandbox,omitempty"`
}

// RecordMeta stages the meta record.
func (s *Session) RecordMeta(m Meta) error {
	var buf bytes.Buffer
	err := json.NewEncoder(&buf).Encode(struct {
		envelope
		Type string `json:"type"`
		Meta
	}{envelope: s.next(), Type: "meta", Meta: m})
	if err != nil {
		return err
	}
	s.meta = buf.Bytes()

	return nil
}

// Record writes one message.
func (s *Session) Record(m core.Message) error {
	if err := s.flushMeta(); err != nil {
		return err
	}

	return s.enc.Encode(struct {
		envelope
		core.Message
	}{envelope: s.next(), Message: m})
}

// SessionCompaction is the compaction marker's payload. Summary is the actual
// replacement text, so a resumed session can rebuild the same active context
// rather than inferring it from the counts.
type SessionCompaction struct {
	Removed int    `json:"removed"`
	Kept    int    `json:"kept"`
	Summary string `json:"summary,omitempty"`
	// Task records whether the user message that started the cut's turn was
	// kept verbatim after the summary.
	Task bool `json:"task,omitempty"`
}

// RecordCompaction writes the marker a compaction leaves behind.
func (s *Session) RecordCompaction(c SessionCompaction) error {
	if err := s.flushMeta(); err != nil {
		return err
	}

	return s.enc.Encode(struct {
		envelope
		Type string `json:"type"`
		SessionCompaction
	}{envelope: s.next(), Type: "compact", SessionCompaction: c})
}

// SessionConfig is a configuration change's payload. Only the fields that
// changed need to be set; a resume record carries the whole effective config.
type SessionConfig struct {
	Effort        string `json:"effort,omitempty"`
	ReadOnly      *bool  `json:"read_only,omitempty"`
	BaseURL       string `json:"base_url,omitempty"`
	ContextBudget int    `json:"context_budget,omitempty"`
	// Resumed marks the record a new process writes when it adopts a session.
	Resumed bool `json:"resumed,omitempty"`
}

// RecordConfig writes a configuration change, or stages it with the meta line
// when no message has reached the file yet.
func (s *Session) RecordConfig(c SessionConfig) error {
	rec := struct {
		envelope
		Type string `json:"type"`
		SessionConfig
	}{envelope: s.next(), Type: "config", SessionConfig: c}
	if !s.started {
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(rec); err != nil {
			return err
		}
		s.pending = append(s.pending, buf.Bytes())

		return nil
	}

	return s.enc.Encode(rec)
}

// RecordNew writes the boundary /new leaves behind.
func (s *Session) RecordNew() error {
	if err := s.flushMeta(); err != nil {
		return err
	}

	return s.enc.Encode(struct {
		envelope
		Type string `json:"type"`
	}{envelope: s.next(), Type: "new"})
}

// Resume continues an existing transcript at seq instead of starting a new one.
// No meta line is staged, because the file already has its first record.
func (s *Session) Resume(seq int) {
	s.seq = seq
	s.meta = nil
	s.pending = nil
	s.started = true
}

// flushMeta writes the staged meta line and any early configuration records
// before the first message, then marks the file started.
func (s *Session) flushMeta() error {
	if s.meta != nil {
		if _, err := s.w.Write(s.meta); err != nil {
			return err
		}
		s.meta = nil
	}
	for _, rec := range s.pending {
		if _, err := s.w.Write(rec); err != nil {
			return err
		}
	}
	s.pending = nil
	s.started = true

	return nil
}
