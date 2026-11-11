package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// SessionVersion is the layout version of a transcript.
const SessionVersion = 2

// Info is the context stamped on the header record.
type Info struct {
	Session string // transcript file stem, also the sid field
	Model   string
	Cwd     string
}

// Session is the transcript on disk: a header line carrying the run's context,
// then one JSON object per message the loop adds.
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

// ID is the transcript's file stem, which /resume and --resume name it by.
func (s *Session) ID() string { return s.info.Session }

// timestampLayout is RFC 3339 with milliseconds, always UTC, so timestamps sort
// as strings and parse anywhere.
const timestampLayout = "2006-01-02T15:04:05.000Z07:00"

// envelope opens the header, the one record that names the session. Every other
// record is a bare message or event, because the context does not change between
// them.
type envelope struct {
	V     int    `json:"v"`
	Seq   int    `json:"seq"`
	Ts    string `json:"ts"`
	Sid   string `json:"sid,omitempty"`
	Model string `json:"model,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

// stamp numbers the next record.
func (s *Session) stamp() int {
	s.seq++

	return s.seq
}

// timestamp is the record clock, RFC 3339 UTC with milliseconds.
func (s *Session) timestamp() string {
	return s.now().UTC().Format(timestampLayout)
}

// header stamps the record that opens a transcript.
func (s *Session) header() envelope {
	return envelope{
		V:     SessionVersion,
		Seq:   s.stamp(),
		Ts:    s.timestamp(),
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
	}{envelope: s.header(), Type: "meta", Meta: m})
	if err != nil {
		return err
	}
	s.meta = buf.Bytes()

	return nil
}

// event opens a record that is not a message: a configuration change, a
// compaction or a /new boundary. They are rare, so they keep the timestamp.
type event struct {
	Seq  int    `json:"seq"`
	Ts   string `json:"ts"`
	Type string `json:"type"`
}

func (s *Session) event(kind string) event {
	return event{Seq: s.stamp(), Ts: s.timestamp(), Type: kind}
}

// messageRecord is one message as the file keeps it: the role and only the
// fields that role carries.
type messageRecord struct {
	Seq  int         `json:"seq"`
	Role openai.Role `json:"role"`
	// Ts marks the step boundaries, which is where the wall clock measures
	// something; a prompt or a result is timed by the step it sits in.
	Ts    string            `json:"ts,omitempty"`
	Text  string            `json:"text,omitempty"`
	Calls []openai.CallPart `json:"calls,omitempty"`
	Usage *openai.Usage     `json:"usage,omitempty"`
	// A tool message carries one result, so it is flattened onto the record and
	// its call id is written once. A message that carries several keeps the
	// array: splitting them across lines would change the message count a
	// compaction counts.
	Call        string              `json:"call,omitempty"`
	Out         string              `json:"out,omitempty"`
	IsError     bool                `json:"err,omitempty"`
	Interrupted bool                `json:"intr,omitempty"`
	Results     []openai.ResultPart `json:"results,omitempty"`
}

// Record writes one message.
func (s *Session) Record(m openai.Message) error {
	if err := s.flushMeta(); err != nil {
		return err
	}

	rec := messageRecord{Seq: s.stamp(), Role: m.Role, Text: m.Text, Calls: m.Calls, Usage: m.Usage}
	if m.Role == openai.RoleAssistant {
		rec.Ts = s.timestamp()
	}
	switch len(m.Results) {
	case 0:
	case 1:
		r := clipResult(m.Results[0])
		rec.Call, rec.Out, rec.IsError, rec.Interrupted = r.CallID, r.Content, r.IsError, r.Interrupted
	default:
		rec.Results = make([]openai.ResultPart, len(m.Results))
		for i, r := range m.Results {
			rec.Results[i] = clipResult(r)
		}
	}

	return s.enc.Encode(rec)
}

// clipResult caps the text the file keeps for one result. The message the model
// sees is untouched: the clip belongs to the transcript, not to the call, and
// the marker says so where a resumed session reads it.
func clipResult(r openai.ResultPart) openai.ResultPart {
	// The transcript form ignores the name; the display forms go unread.
	r.Content = tool.Summarise("", r.Content, r.IsError).Transcript

	return r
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
		event
		SessionCompaction
	}{event: s.event("compact"), SessionCompaction: c})
}

// RecordPrune writes the marker a pruning leaves behind: each stubbed result's
// call id and the note that replaced it, so a resume rebuilds the same context.
func (s *Session) RecordPrune(stubs []Stub) error {
	if err := s.flushMeta(); err != nil {
		return err
	}

	return s.enc.Encode(struct {
		event
		Stubs []Stub `json:"stubs"`
	}{event: s.event("prune"), Stubs: stubs})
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
		event
		SessionConfig
	}{event: s.event("config"), SessionConfig: c}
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

	return s.enc.Encode(s.event("new"))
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

// sessionSink records a run in a transcript. It is the Recorder half of the
// event stream, so the cli can chain it after the front end's sink: the
// transcript is another consumer of the events, not a second path out of the
// loop.
type sessionSink struct {
	s *Session
	// front is the front end's event stream, which receives the one notice a
	// write failure earns.
	front  Events
	warned bool
}

// NewSessionSink returns the recorder that writes the run into s. front is
// where a transcript write failure is announced, once.
func NewSessionSink(s *Session, front Events) Recorder {
	return &sessionSink{s: s, front: front}
}

var _ Recorder = (*sessionSink)(nil)

func (s *sessionSink) Message(m openai.Message) { s.record(s.s.Record(m)) }

func (s *sessionSink) New() { s.record(s.s.RecordNew()) }

func (s *sessionSink) Config(c SessionConfig) { s.record(s.s.RecordConfig(c)) }

func (s *sessionSink) Compacted(c Compaction) {
	if len(c.Stubs) > 0 {
		s.record(s.s.RecordPrune(c.Stubs))

		return
	}
	s.record(s.s.RecordCompaction(SessionCompaction{
		Removed: c.Removed,
		Kept:    c.Kept,
		Summary: c.Summary,
		Task:    c.Task,
	}))
}

// record announces a transcript write failure once. The run carries on without
// a transcript, so this notice is the only sign that nothing from here on is
// being saved.
func (s *sessionSink) record(err error) {
	if err == nil || s.warned {
		return
	}
	s.warned = true
	if s.front != nil {
		s.front(Event{Kind: EventNotice, Notice: Notice{Text: "transcript not saved: " + err.Error()}})
	}
}
