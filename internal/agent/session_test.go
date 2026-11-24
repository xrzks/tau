package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestRunWritesAHeaderThenEveryMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "s.jsonl")
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}, {Usage: &openai.Usage{In: 10, Out: 2}}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)
	s := NewSession(path, "deepseek-flash", "/work")
	a.cfg.Session = s
	defer func() { _ = s.Close() }()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("transcript exists before the first message: %v", err)
	}
	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := []string{
		`{"v":4,"model":"deepseek-flash","cwd":"/work"}`,
		`{"role":"user","text":"hello"}`,
		`{"role":"assistant","calls":[{"id":"c1","name":"echo","args":{"x":"hi"}}],"usage":{"in":10,"out":2}}`,
		`{"role":"tool","results":[{"call_id":"c1","content":"hi"}]}`,
		`{"role":"assistant","text":"done"}`,
	}
	if got := readLines(t, path); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("transcript =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if s.ID() != "s" {
		t.Fatalf("ID = %q, want the file stem", s.ID())
	}
	if cwd, err := SessionCwd(path); err != nil || cwd != "/work" {
		t.Fatalf("SessionCwd = %q, %v", cwd, err)
	}
}

func TestOpenSessionContinuesSinceTheLastNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "one"}}},
		{chunks: []openai.Chunk{{Text: "two"}}},
		{chunks: []openai.Chunk{{Text: "three"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)
	a.cfg.Session = NewSession(path, "m", "/work")
	for _, q := range []string{"first", "/new", "second"} {
		if q == "/new" {
			a.Reset()
			continue
		}
		if err := a.Run(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	_ = a.cfg.Session.Close()

	s, messages, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if len(messages) != 2 || messages[0].Text != "second" || messages[1].Text != "two" {
		t.Fatalf("messages = %+v, want the conversation since /new", messages)
	}

	// A continued session appends without a second header.
	b, _ := newTestAgent(t, p, nil, 5)
	b.cfg.Session = s
	b.Restore(messages)
	if err := b.Run(context.Background(), "third"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	lines := readLines(t, path)
	if n := strings.Count(strings.Join(lines, "\n"), `"v":4`); n != 1 {
		t.Fatalf("headers = %d, want 1", n)
	}
	if last := lines[len(lines)-1]; last != `{"role":"assistant","text":"three"}` {
		t.Fatalf("last line = %s", last)
	}
}

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// A call the process never answered gets an interrupted result where it stood,
// and a line cut short by a crash is skipped.
func TestOpenSessionClosesUnansweredCalls(t *testing.T) {
	path := writeTranscript(t,
		`{"v":3,"cwd":"/work"}`,
		`{"role":"user","text":"q"}`,
		`{"role":"assistant","calls":[{"id":"a","name":"bash"},{"id":"b","name":"bash"}]}`,
		`{"role":"tool","results":[{"call_id":"a","content":"ok"}]}`,
		`{"role":"user","text":"again"}`,
		`{"role":"assistant","calls":[{"id":"c","name":"bash"}]}`,
		`{"role":"tool","resu`,
	)

	_, messages, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	checkInvariants(t, messages)
	var interrupted []string
	for _, m := range messages {
		for _, r := range m.Results {
			if r.Interrupted {
				interrupted = append(interrupted, r.CallID)
			}
		}
	}
	if strings.Join(interrupted, ",") != "b,c" {
		t.Fatalf("interrupted = %v, want [b c]", interrupted)
	}
}

// A question the provider never answered leaves nothing to continue.
func TestRunWithoutAnAnswerLeavesNoTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("unreachable")}}}
	a, _ := newTestAgent(t, p, nil, 5)
	s := NewSession(path, "m", "/work")
	a.cfg.Session = s

	if err := a.Run(context.Background(), "hello"); err == nil {
		t.Fatal("Run succeeded without the provider")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("transcript with no answer was kept: %v", err)
	}
}

// A continued transcript survives a turn that got no answer: it already holds
// a conversation.
func TestFailedTurnKeepsAContinuedTranscript(t *testing.T) {
	path := writeTranscript(t,
		`{"v":3,"cwd":"/work"}`,
		`{"role":"user","text":"q"}`,
		`{"role":"assistant","text":"a"}`,
	)
	s, history, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("unreachable")}}}
	a, _ := newTestAgent(t, p, nil, 5)
	a.cfg.Session = s
	a.Restore(history)

	if err := a.Run(context.Background(), "again"); err == nil {
		t.Fatal("Run succeeded without the provider")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("continued transcript was removed: %v", err)
	}
}

func TestOpenSessionRejectsAnotherVersion(t *testing.T) {
	newer := writeTranscript(t, fmt.Sprintf(`{"v":%d,"cwd":"/work"}`, SessionVersion+1), `{"role":"user","text":"q"}`)
	if _, _, err := OpenSession(newer); err == nil {
		t.Fatal("OpenSession accepted a newer transcript")
	}

	path := writeTranscript(t, `{"v":2,"seq":1,"type":"meta","cwd":"/work"}`, `{"seq":2,"role":"user","text":"q"}`)

	if _, _, err := OpenSession(path); err == nil {
		t.Fatal("OpenSession accepted a version 2 transcript")
	}
	if _, err := SessionCwd(path); err == nil {
		t.Fatal("SessionCwd accepted a version 2 transcript")
	}
}

func TestRecordClipsToolOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	s := NewSession(path, "m", "/work")
	long := strings.Repeat("x", 10*transcriptBytes)
	msg := openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: long}}}
	if err := s.recordMessage(msg); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	if msg.Results[0].Content != long {
		t.Fatal("recording clipped the live message")
	}
	line := readLines(t, path)[1]
	if len(line) > 2*transcriptBytes || !strings.Contains(line, "[tau: transcript keeps 1024 of 10240 bytes]") {
		t.Fatalf("recorded line = %d bytes: %.200s", len(line), line)
	}
}

// A version 3 transcript, which has no /compact boundary, is still read.
func TestOpenSessionReadsVersion3(t *testing.T) {
	path := writeTranscript(t,
		`{"v":3,"cwd":"/work"}`,
		`{"role":"user","text":"q"}`,
		`{"role":"assistant","text":"a"}`,
	)

	_, messages, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if len(messages) != 2 || messages[1].Text != "a" {
		t.Fatalf("messages = %+v, want the conversation", messages)
	}
	if cwd, err := SessionCwd(path); err != nil || cwd != "/work" {
		t.Fatalf("SessionCwd = %q, %v", cwd, err)
	}
}

func TestTranscriptWriteFailureIsAnnouncedOnce(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "one"}}},
		{chunks: []openai.Chunk{{Text: "two"}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	a.cfg.Session = NewSession(filepath.Join(blocker, "s.jsonl"), "m", "/work")

	for _, q := range []string{"first", "second"} {
		if err := a.Run(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}

	var notices []string
	for _, e := range *events {
		if e.Kind == EventNotice {
			notices = append(notices, e.Notice.Text)
		}
	}
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "transcript not saved: ") {
		t.Fatalf("notices = %q, want one", notices)
	}
}

func TestOpenSessionAfterATornLineKeepsTheNextRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	torn := `{"v":3,"model":"m","cwd":"/w"}` + "\n" + `{"role":"user","text":"q1"}` + "\n" + `{"role":"assistant","te`
	if err := os.WriteFile(path, []byte(torn), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if err := s.recordMessage(openai.Message{Role: openai.RoleUser, Text: "q2"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	_, history, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if last := history[len(history)-1]; last.Text != "q2" {
		t.Fatalf("history ends with %+v, want q2", last)
	}
}
