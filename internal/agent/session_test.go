package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// newTestSession returns a session over buf with a fixed clock, so records are
// byte-stable.
func newTestSession(buf *bytes.Buffer) *Session {
	s := NewSession(buf, Info{Session: "20261028T120000.000-1", Model: "deepseek-flash", Cwd: "/work"})
	s.now = func() time.Time { return time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC) }

	return s
}

func TestSessionWritesOneJSONObjectPerMessage(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)

	msgs := []openai.Message{
		{Role: openai.RoleUser, Text: "hi\nthere"},
		{Role: openai.RoleAssistant, Text: "working", Calls: []openai.CallPart{
			{ID: "c1", Name: "echo", Args: json.RawMessage(`{"x":"hi"}`)},
		}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "hi"}}},
		{Role: openai.RoleAssistant, Text: "done"},
	}
	for _, m := range msgs {
		if err := s.Record(m); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(msgs) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(lines), len(msgs), buf.String())
	}

	var got []map[string]any
	for i, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d is not JSON: %v (%q)", i, err, line)
		}
		got = append(got, m)
	}

	// The header carries the run's context; a message line carries only itself.
	for i, m := range got {
		if m["seq"] != float64(i+1) {
			t.Fatalf("record %d seq = %v, want %d", i, m["seq"], i+1)
		}
		if _, present := m["sid"]; present {
			t.Fatalf("record %d repeats the session context: %v", i, m)
		}
	}

	if got[0]["role"] != "user" || got[0]["text"] != "hi\nthere" {
		t.Fatalf("user record = %v", got[0])
	}
	calls, ok := got[1]["calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant record calls = %v", got[1]["calls"])
	}
	call := calls[0].(map[string]any)
	args, ok := call["args"].(map[string]any)
	if call["id"] != "c1" || call["name"] != "echo" || !ok || args["x"] != "hi" {
		t.Fatalf("call record = %v", call)
	}
	// One result rides on its own line, joined by its call id.
	if got[2]["call"] != "c1" || got[2]["out"] != "hi" {
		t.Fatalf("tool record = %v", got[2])
	}
	// Empty fields are omitted rather than written as zero values.
	for _, key := range []string{"calls", "results"} {
		if _, present := got[3][key]; present {
			t.Fatalf("assistant record has an empty %q field", key)
		}
	}
}

func TestRunRecordsEveryTranscriptMessage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	var buf bytes.Buffer
	attachSession(a, newTestSession(&buf))

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The transcript and the session log must agree message for message.
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(a.messages) {
		t.Fatalf("session has %d records, transcript has %d messages", len(lines), len(a.messages))
	}
	for i, line := range lines {
		var rec openai.Message
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
		if rec.Role != a.messages[i].Role || rec.Text != a.messages[i].Text {
			t.Fatalf("record %d = %+v, want role %q text %q", i, rec, a.messages[i].Role, a.messages[i].Text)
		}
	}
}

// Usage rides on the assistant record it paid for, so cost is a one-line query
// rather than a join against a separate event stream.
func TestRunRecordsUsageOnTheAssistantMessage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "done"}, {Usage: &openai.Usage{In: 10, Out: 2, CacheRead: 7}}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)

	var buf bytes.Buffer
	attachSession(a, newTestSession(&buf))

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d records, want user and assistant:\n%s", len(lines), buf.String())
	}

	var rec struct {
		Usage *openai.Usage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &rec); err != nil {
		t.Fatalf("assistant record: %v", err)
	}
	if rec.Usage == nil || *rec.Usage != (openai.Usage{In: 10, Out: 2, CacheRead: 7}) {
		t.Fatalf("usage = %+v", rec.Usage)
	}
	// The user record is not billed and carries no usage.
	if strings.Contains(lines[0], `"usage"`) {
		t.Fatalf("user record has usage: %s", lines[0])
	}
}

func TestRecordMetaWritesOneTypedRecord(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)

	if err := s.RecordMeta(Meta{Effort: "high", ReadOnly: true}); err != nil {
		t.Fatalf("RecordMeta: %v", err)
	}
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines, want 2:\n%s", len(lines), buf.String())
	}

	var meta map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &meta); err != nil {
		t.Fatalf("meta line is not JSON: %v (%q)", err, lines[0])
	}
	if meta["type"] != "meta" || meta["v"] != float64(SessionVersion) {
		t.Fatalf("meta record = %v", meta)
	}
	if meta["effort"] != "high" || meta["read_only"] != true {
		t.Fatalf("meta fields = %v", meta)
	}
	// The envelope is on the meta line too.
	if meta["sid"] != "20261028T120000.000-1" || meta["model"] != "deepseek-flash" || meta["cwd"] != "/work" {
		t.Fatalf("meta envelope = %v", meta)
	}
	// Unset fields stay out of the line.
	for _, key := range []string{"base_url", "argv"} {
		if _, present := meta[key]; present {
			t.Fatalf("meta record has an empty %q field", key)
		}
	}
	if _, present := meta["role"]; present {
		t.Fatal("meta record carries a role; readers distinguish it by type")
	}
}

// A run that never messages is not a session: meta stays staged and nothing
// reaches the writer.
func TestRecordMetaWaitsForTheFirstMessage(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)

	if err := s.RecordMeta(Meta{Effort: "high"}); err != nil {
		t.Fatalf("RecordMeta: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("meta alone wrote %q, want nothing", buf.String())
	}

	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("wrote %d lines, want meta and the message:\n%s", len(lines), buf.String())
	}

	var meta, msg map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &meta); err != nil {
		t.Fatalf("meta line is not JSON: %v (%q)", err, lines[0])
	}
	if err := json.Unmarshal([]byte(lines[1]), &msg); err != nil {
		t.Fatalf("message line is not JSON: %v (%q)", err, lines[1])
	}
	if meta["type"] != "meta" || meta["seq"] != float64(1) || msg["role"] != "user" || msg["seq"] != float64(2) {
		t.Fatalf("meta = %v, message = %v", meta, msg)
	}
}

// A compaction rewrites only what the model sees next.
func TestSessionRecordsCompaction(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	_ = s.RecordMeta(Meta{})
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := s.RecordCompaction(SessionCompaction{Removed: 4, Kept: 2}); err != nil {
		t.Fatalf("RecordCompaction: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("records = %d, want meta, message and marker:\n%s", len(lines), buf.String())
	}

	var marker map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &marker); err != nil {
		t.Fatalf("marker line: %v", err)
	}
	if marker["type"] != "compact" || marker["removed"] != float64(4) || marker["kept"] != float64(2) || marker["seq"] != float64(3) {
		t.Fatalf("marker = %v", marker)
	}
	if _, present := marker["role"]; present {
		t.Fatalf("marker carries a role: %v", marker)
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first["type"] != "meta" {
		t.Fatalf("first record = %v, %v; want the meta line", first, err)
	}
}

// A transcript is just another consumer of the events: it records the facts
// that belong in the file and ignores the ones a front end draws.
func TestSessionSinkRecordsTheTranscript(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	if err := s.RecordMeta(Meta{Effort: "high"}); err != nil {
		t.Fatalf("RecordMeta: %v", err)
	}
	sink := NewSessionSink(s, nil)

	for _, e := range []Event{
		{Kind: EventText, Text: "streamed"},
		{Kind: EventMessage, Message: &openai.Message{Role: openai.RoleUser, Text: "hi"}},
		{Kind: EventConfig, Config: &SessionConfig{Effort: "max"}},
		{Kind: EventNotice, Notice: Notice{Kind: NoticeCompacted, Compaction: Compaction{Removed: 4, Kept: 2, Summary: "what happened", Task: true}}},
		{Kind: EventNew},
	} {
		e.Record(sink)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("records = %d, want meta and four events:\n%s", len(lines), buf.String())
	}
	for i, want := range []string{`"type":"meta"`, `"role":"user"`, `"type":"config"`, `"type":"compact"`, `"type":"new"`} {
		if !strings.Contains(lines[i], want) {
			t.Fatalf("line %d = %s, want %s", i, lines[i], want)
		}
	}
	if !strings.Contains(lines[3], `"summary":"what happened"`) || !strings.Contains(lines[3], `"task":true`) {
		t.Fatalf("compact record = %s, want the summary and task", lines[3])
	}
}

// /new leaves a boundary in the file, so a later replay does not carry the old
// context into the new one.
func TestResetRecordsANewBoundary(t *testing.T) {
	a, _ := newTestAgent(t, &fakeProvider{}, nil, 5)
	var buf bytes.Buffer
	attachSession(a, newTestSession(&buf))
	a.messages = history()

	a.Reset()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	var marker map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &marker); err != nil {
		t.Fatalf("marker line: %v", err)
	}
	if marker["type"] != "new" {
		t.Fatalf("last record = %v, want a new boundary", marker)
	}
	if len(a.messages) != 0 {
		t.Fatalf("messages = %d, want the context dropped", len(a.messages))
	}
}

// Runtime configuration is appended where it changes, not only at startup.
func TestConfigChangesAreRecorded(t *testing.T) {
	a, _ := newTestAgent(t, &fakeProvider{}, nil, 5)
	var buf bytes.Buffer
	s := newTestSession(&buf)
	attachSession(a, s)
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	a.SetReasoningEffort("max")
	a.cfg.Mode.SetReadOnly(true)
	a.RecordConfig()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	var effort, readOnly map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-2]), &effort); err != nil {
		t.Fatalf("effort line: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &readOnly); err != nil {
		t.Fatalf("read-only line: %v", err)
	}
	if effort["type"] != "config" || effort["effort"] != "max" {
		t.Fatalf("effort record = %v", effort)
	}
	if readOnly["type"] != "config" || readOnly["read_only"] != true {
		t.Fatalf("read-only record = %v", readOnly)
	}
}

// A configuration flip before the first turn is staged with the meta line, so
// a session that never sends a message still leaves no file, and the order in
// the file stays the order of events.
func TestEarlyConfigWaitsForTheFirstMessage(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	if err := s.RecordMeta(Meta{Effort: "high"}); err != nil {
		t.Fatalf("RecordMeta: %v", err)
	}
	readOnly := true
	if err := s.RecordConfig(SessionConfig{Effort: "max", ReadOnly: &readOnly}); err != nil {
		t.Fatalf("RecordConfig: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("staged records wrote %q, want nothing before the first message", buf.String())
	}

	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("records = %d, want meta, config and message:\n%s", len(lines), buf.String())
	}
	for i, want := range []string{`"type":"meta"`, `"type":"config"`, `"role":"user"`} {
		if !strings.Contains(lines[i], want) || !strings.Contains(lines[i], `"seq":`+strconv.Itoa(i+1)) {
			t.Fatalf("line %d = %s, want %s with seq %d", i, lines[i], want, i+1)
		}
	}
}

// A transcript that cannot be written does not stop the run, so the one notice
// is the only sign the conversation is not being saved. A second failure stays
// quiet, and so does a third: one broken file is one problem.
func TestTranscriptWriteFailureIsAnnouncedOnce(t *testing.T) {
	var notices []string
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "one"}}},
		{chunks: []openai.Chunk{{Text: "two"}}},
	}}
	a := New(Config{
		Provider: p,
		Model:    "test",
		System:   "system",
		Events: func(e Event) {
			if e.Kind == EventNotice {
				notices = append(notices, e.Notice.Text)
			}
		},
	})
	attachSession(a, NewSession(failingWriter{}, Info{Session: "s"}))

	for range 2 {
		if err := a.Run(context.Background(), "hi"); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}

	if len(notices) != 1 || !strings.HasPrefix(notices[0], "transcript not saved: ") {
		t.Fatalf("notices = %q, want one transcript warning", notices)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// The file keeps a bounded account of a tool result. The message the model sees
// is not what the transcript stores, and recording does not edit it.
func TestRecordClipsToolOutput(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)

	long := strings.Repeat("a line of output\n", 400)
	msg := openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: long}}}
	if err := s.Record(msg); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if msg.Results[0].Content != long {
		t.Fatal("Record rewrote the message it was given")
	}

	var rec struct {
		Out string `json:"out"`
	}
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("record: %v", err)
	}
	if len(rec.Out) > tool.TranscriptBytes+128 {
		t.Fatalf("recorded %d bytes, want about the %d-byte budget", len(rec.Out), tool.TranscriptBytes)
	}
	if !strings.Contains(rec.Out, "transcript keeps") {
		t.Fatalf("recorded out = %q, want the marker that says the file is abridged", rec.Out)
	}
}
