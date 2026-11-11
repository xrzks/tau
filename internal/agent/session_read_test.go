package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/openai"
)

// A resumed compaction rebuilds the same active context the live loop had, not
// merely the same message count.
func TestLoadSessionRebuildsCompactedContext(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "the parser is in place"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)
	tune(a, agentOpts{keepMessages: 2})
	a.messages = turn([]openai.Message{{Role: openai.RoleUser, Text: "implement the parser"}}, 0)

	var buf bytes.Buffer
	s := newTestSession(&buf)
	attachSession(a, s)
	// The live compaction records the messages before it and the marker after.
	for _, m := range a.messages {
		if err := s.Record(m); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if _, err := a.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	replay, err := LoadSession(&buf)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(replay.Messages) != len(a.messages) {
		t.Fatalf("messages = %d, want %d", len(replay.Messages), len(a.messages))
	}
	for i := range a.messages {
		if got, want := replay.Messages[i], a.messages[i]; got.Role != want.Role || got.Text != want.Text ||
			len(got.Calls) != len(want.Calls) || len(got.Results) != len(want.Results) {
			t.Fatalf("message %d = %+v, want %+v", i, got, want)
		}
	}
	if !strings.Contains(replay.Messages[0].Text, "the parser is in place") {
		t.Fatalf("summary = %q, want the model's replacement text", replay.Messages[0].Text)
	}
}

// The marker itself has to carry the summary: counts alone cannot rebuild the
// context.
func TestCompactionRecordCarriesSummary(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	if err := s.RecordCompaction(SessionCompaction{Removed: 4, Kept: 2, Summary: "what happened", Task: true}); err != nil {
		t.Fatalf("RecordCompaction: %v", err)
	}

	var marker map[string]any
	if err := json.Unmarshal(buf.Bytes(), &marker); err != nil {
		t.Fatalf("marker: %v", err)
	}
	if marker["type"] != "compact" || marker["summary"] != "what happened" || marker["task"] != true {
		t.Fatalf("marker = %v", marker)
	}
}

// A transcript written before summaries were recorded cannot be replayed
// exactly, so it is refused rather than guessed at.
func TestLoadSessionRefusesACompactionWithoutSummary(t *testing.T) {
	input := strings.Join([]string{
		`{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","type":"meta","read_only":false}`,
		`{"v":1,"seq":2,"sid":"s","model":"m","cwd":"/w","role":"user","text":"hi"}`,
		`{"v":1,"seq":3,"sid":"s","model":"m","cwd":"/w","type":"compact","removed":1,"kept":0}`,
	}, "\n")

	_, err := LoadSession(strings.NewReader(input))
	if err == nil || !strings.Contains(err.Error(), "no recorded summary") {
		t.Fatalf("LoadSession = %v, want a missing-summary error", err)
	}
}

// /new separates contexts in one file.
func TestLoadSessionHonorsNewBoundaries(t *testing.T) {
	input := strings.Join([]string{
		`{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","type":"meta","read_only":false}`,
		`{"v":1,"seq":2,"sid":"s","model":"m","cwd":"/w","role":"user","text":"old"}`,
		`{"v":1,"seq":3,"sid":"s","model":"m","cwd":"/w","type":"new"}`,
		`{"v":1,"seq":4,"sid":"s","model":"m","cwd":"/w","role":"user","text":"new"}`,
	}, "\n")

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(replay.Messages) != 1 || replay.Messages[0].Text != "new" {
		t.Fatalf("messages = %+v, want only the context after /new", replay.Messages)
	}
	if len(replay.History) != 1 || replay.History[0].Text != "new" {
		t.Fatalf("history = %+v, want the visible transcript after /new", replay.History)
	}
}

// Runtime configuration changes are part of the session state.
func TestLoadSessionRestoresConfigChanges(t *testing.T) {
	input := strings.Join([]string{
		`{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","type":"meta","effort":"high","read_only":false}`,
		`{"v":1,"seq":2,"sid":"s","model":"m","cwd":"/w","role":"user","text":"hi"}`,
		`{"v":1,"seq":3,"sid":"s","model":"m","cwd":"/w","type":"config","effort":"max","read_only":true}`,
	}, "\n")

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if replay.Effort != "max" || !replay.ReadOnly || !replay.ReadOnlySet {
		t.Fatalf("config = effort %q read-only %v (%v), want max and true", replay.Effort, replay.ReadOnly, replay.ReadOnlySet)
	}
}

// A call with no result is closed before the next request, and the repair is
// written back so it is not lost on the next resume.
func TestLoadSessionClosesInterruptedCalls(t *testing.T) {
	input := strings.Join([]string{
		`{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","type":"meta","read_only":false}`,
		`{"v":1,"seq":2,"sid":"s","model":"m","cwd":"/w","role":"assistant","calls":[{"id":"c1","name":"bash","args":{"command":"sleep"}}]}`,
	}, "\n")

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(replay.Messages) != 2 || replay.Messages[1].Role != openai.RoleTool {
		t.Fatalf("messages = %+v, want the call and its repair", replay.Messages)
	}
	result := replay.Messages[1].Results[0]
	if result.CallID != "c1" || !result.IsError || !result.Interrupted || !strings.Contains(result.Content, "interrupted") {
		t.Fatalf("repair = %+v, want an interrupted error result", result)
	}
	if len(replay.Repairs) != 1 || len(replay.Repairs[0].Results) != 1 {
		t.Fatalf("repairs = %+v, want the repair written back", replay.Repairs)
	}
}

// A transcript written before images stopped being recorded still loads: its
// image records are ignored, and the result text is all the context carries.
func TestLoadSessionIgnoresOldImageRecords(t *testing.T) {
	input := `{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","role":"tool","results":[{"call_id":"c1","content":"PNG image: 3x2","images":[{"source":"/tmp/a.png","mime":"image/png","source_width":3,"source_height":2,"width":3,"height":2,"bytes":99,"sha256":"abc"}]}]}`

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	result := replay.Messages[0].Results[0]
	if len(result.Images) != 0 {
		t.Fatalf("images = %+v, want none", result.Images)
	}
	if result.Content != "PNG image: 3x2" {
		t.Fatalf("content = %q, want the recorded text unchanged", result.Content)
	}
}

// A kill mid-write leaves a partial line; the records before it are still
// usable.
func TestLoadSessionDropsATruncatedFinalLine(t *testing.T) {
	input := `{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/w","role":"user","text":"hi"}` + "\n" +
		`{"v":1,"seq":2,"sid":"s","mod`

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if !replay.Truncated || len(replay.Messages) != 1 {
		t.Fatalf("replay = %+v, want one message and a truncation notice", replay)
	}
}

// A session list needs only the id, the directory and the prompt that opened
// the current context.
func TestReadSummary(t *testing.T) {
	input := strings.Join([]string{
		`{"v":1,"seq":1,"sid":"s","model":"m","cwd":"/old","type":"meta","read_only":false}`,
		`{"v":1,"seq":2,"sid":"s","model":"m","cwd":"/old","role":"user","text":"old work"}`,
		`{"v":1,"seq":3,"sid":"s","model":"m","cwd":"/new","type":"new"}`,
		`{"v":1,"seq":4,"sid":"s","model":"m","cwd":"/new","role":"user","text":"\n  first line\nsecond line"}`,
	}, "\n")

	s, err := ReadSummary(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSummary: %v", err)
	}
	if s.Sid != "s" || s.Cwd != "/new" {
		t.Fatalf("summary = %+v, want the latest id and working directory", s)
	}
	if s.First != "first line" {
		t.Fatalf("first = %q, want the first prompt line after /new", s.First)
	}
	if !s.Resumable {
		t.Fatalf("summary = %+v, want a transcript in the current envelope", s)
	}
}

// A transcript written before records carried the envelope reads, but a resume
// cannot replay it, so the list must be able to tell.
func TestReadSummaryMarksAPreEnvelopeTranscript(t *testing.T) {
	input := `{"kind":"header","cwd":"/w","model":"m"}` + "\n" +
		`{"role":"user","parts":[{"type":"text","text":"old"}]}`

	s, err := ReadSummary(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSummary: %v", err)
	}
	if s.Resumable {
		t.Fatalf("summary = %+v, want an older transcript marked unresumable", s)
	}
}

// A tool record keeps its one result on the line. Replay has to put it back
// into the shape the provider expects.
func TestLoadSessionReadsAFlattenedResult(t *testing.T) {
	input := `{"seq":1,"role":"tool","call":"c1","out":"boom","err":true,"intr":true}`

	replay, err := LoadSession(strings.NewReader(input))
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	result := replay.Messages[0].Results[0]
	if result.CallID != "c1" || result.Content != "boom" || !result.IsError || !result.Interrupted {
		t.Fatalf("result = %+v, want the interrupted error the line records", result)
	}
}

// The session names itself once, on the header, and the list reads it there.
func TestReadSummaryReadsTheHeader(t *testing.T) {
	input := strings.Join([]string{
		`{"v":2,"seq":1,"ts":"2026-10-28T12:00:00.000Z","sid":"s","model":"m","cwd":"/w","type":"meta","read_only":false}`,
		`{"seq":2,"role":"user","text":"fix the tests"}`,
	}, "\n")

	s, err := ReadSummary(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSummary: %v", err)
	}
	if s.Sid != "s" || s.Cwd != "/w" || s.First != "fix the tests" || !s.Resumable {
		t.Fatalf("summary = %+v, want the header's context and the first prompt", s)
	}
}

// The list says how much the current context holds and when the session last
// did anything, so a /new restarts the count and the newest stamp wins.
func TestReadSummaryCountsPromptsAndLastActivity(t *testing.T) {
	input := strings.Join([]string{
		`{"v":2,"seq":1,"ts":"2026-10-28T12:00:00.000Z","sid":"s","model":"m","cwd":"/w","type":"meta","read_only":false}`,
		`{"seq":2,"role":"user","text":"before new"}`,
		`{"seq":3,"ts":"2026-10-28T12:01:00.000Z","type":"new"}`,
		`{"seq":4,"role":"user","text":"one"}`,
		`{"seq":5,"ts":"2026-10-28T12:02:00.000Z","role":"assistant","text":"ok"}`,
		`{"seq":6,"role":"user","text":"two"}`,
		`{"seq":7,"ts":"2026-10-28T12:03:30.250Z","role":"assistant","text":"done"}`,
	}, "\n")

	s, err := ReadSummary(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ReadSummary: %v", err)
	}
	if s.First != "one" || s.Prompts != 2 {
		t.Fatalf("summary = %+v, want two prompts since /new", s)
	}
	if want := time.Date(2026, 10, 28, 12, 3, 30, 250e6, time.UTC); !s.Updated.Equal(want) {
		t.Fatalf("updated = %v, want %v", s.Updated, want)
	}
}

// What the writer records is what the reader replays.
func TestSessionRecordRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	s := newTestSession(&buf)
	msgs := []openai.Message{
		{Role: openai.RoleUser, Text: "go"},
		{Role: openai.RoleAssistant, Text: "reading", Calls: []openai.CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: strings.Repeat("x", 4096)}}},
	}
	for _, m := range msgs {
		if err := s.Record(m); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	replay, err := LoadSession(&buf)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(replay.Messages) != len(msgs) {
		t.Fatalf("messages = %d, want %d", len(replay.Messages), len(msgs))
	}
	for i, want := range msgs {
		got := replay.Messages[i]
		if got.Role != want.Role || got.Text != want.Text || len(got.Calls) != len(want.Calls) || len(got.Results) != len(want.Results) {
			t.Fatalf("message %d = %+v, want %+v", i, got, want)
		}
	}
	if got := replay.Messages[2].Results[0]; got.CallID != "c1" || !strings.Contains(got.Content, "transcript keeps") {
		t.Fatalf("result = %+v, want the clipped output under its call id", got)
	}
}
