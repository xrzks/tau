package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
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

// A transcript an earlier tau wrote still reads from its last /new on: this
// tau writes no such line, /new starting a transcript of its own.
func TestOpenSessionContinuesSinceTheLastNew(t *testing.T) {
	path := writeTranscript(t,
		`{"v":4,"model":"m","cwd":"/work"}`,
		`{"role":"user","text":"first"}`,
		`{"role":"assistant","text":"one"}`,
		`{"type":"new"}`,
		`{"role":"user","text":"second"}`,
		`{"role":"assistant","text":"two"}`,
	)

	info, err := ReadSessionInfo(path)
	if err != nil {
		t.Fatalf("ReadSessionInfo: %v", err)
	}
	if info.First != "second" || info.Questions != 1 {
		t.Fatalf("First = %q, Questions = %d, want the conversation since /new", info.First, info.Questions)
	}

	s, messages, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if len(messages) != 2 || messages[0].Text != "second" || messages[1].Text != "two" {
		t.Fatalf("messages = %+v, want the conversation since /new", messages)
	}

	// A continued session appends without a second header.
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "three"}}}}}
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

// /new starts a transcript of its own, so a session never records a boundary.
func TestSessionRecordsNoNewBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "hi"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)
	s := NewSession(path, "m", "/work")
	a.cfg.Session = s
	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(readLines(t, path), "\n"); strings.Contains(got, `"type":"new"`) {
		t.Fatalf("transcript =\n%s\nwant no /new boundary", got)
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
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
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

// A result is written whole up to recordBytes, and cut beyond it without
// touching the live message.
func TestRecordKeepsToolOutputUpToItsCap(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		marker string
	}{
		{name: "whole", size: 10 * transcriptBytes},
		{name: "at the cap", size: recordBytes},
		{name: "over the cap", size: 2 * recordBytes, marker: fmt.Sprintf("[tau: transcript keeps %d of %d bytes]", recordBytes, 2*recordBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			s := NewSession(path, "m", "/work")
			long := strings.Repeat("x", tc.size)
			msg := openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: long}}}
			if err := s.recordMessage(msg); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()

			if msg.Results[0].Content != long {
				t.Fatal("recording clipped the live message")
			}
			line := readLines(t, path)[1]
			if tc.marker == "" {
				if !strings.Contains(line, long) || strings.Contains(line, clipMarker) {
					t.Fatalf("recorded line = %d bytes, want the result whole", len(line))
				}
				return
			}
			if len(line) > recordBytes+200 || !strings.Contains(line, tc.marker) {
				t.Fatalf("recorded line = %d bytes: %.200s", len(line), line)
			}
		})
	}
}

// toolTranscript is a transcript of one question whose calls returned
// results of the given sizes, oldest first.
func toolTranscript(t *testing.T, version int, sizes ...int) string {
	t.Helper()
	lines := []string{fmt.Sprintf(`{"v":%d,"cwd":"/work"}`, version), `{"role":"user","text":"q"}`}
	for i, n := range sizes {
		id := fmt.Sprintf("c%d", i)
		lines = append(lines,
			fmt.Sprintf(`{"role":"assistant","calls":[{"id":%q,"name":"read"}]}`, id),
			fmt.Sprintf(`{"role":"tool","results":[{"call_id":%q,"content":%q}]}`, id, strings.Repeat(string(rune('a'+i)), n)),
		)
	}
	lines = append(lines, `{"role":"assistant","text":"done"}`)

	return writeTranscript(t, lines...)
}

// results are the contents and clipped flags of every result, oldest first.
func results(messages []openai.Message) []openai.ResultPart {
	var out []openai.ResultPart
	for _, m := range messages {
		out = append(out, m.Results...)
	}

	return out
}

// A continued session reads the newest results whole within resumeBytes and
// the older ones cut, and only cut ones are marked.
func TestOpenSessionKeepsTheNewestResultsWhole(t *testing.T) {
	const big = 64 << 10
	for _, tc := range []struct {
		name    string
		sizes   []int
		clipped []bool
	}{
		{name: "all fit", sizes: []int{big, big, big, big}, clipped: []bool{false, false, false, false}},
		{name: "older ones cut", sizes: []int{big, big, big, big, big, big}, clipped: []bool{true, true, false, false, false, false}},
		// Once one result is cut, every one before it is too, so the cut is
		// one line in the history; a short one is left as it is.
		{name: "cut is a boundary", sizes: []int{big, 10, 200 << 10, 100 << 10}, clipped: []bool{true, false, true, false}},
		{name: "small results never cut", sizes: []int{transcriptBytes, 300 << 10}, clipped: []bool{false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, messages, err := OpenSession(toolTranscript(t, SessionVersion, tc.sizes...))
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			checkInvariants(t, messages)
			got := results(messages)
			if len(got) != len(tc.sizes) {
				t.Fatalf("results = %d, want %d", len(got), len(tc.sizes))
			}
			for i, r := range got {
				if r.Clipped != tc.clipped[i] {
					t.Fatalf("result %d clipped = %v, want %v", i, r.Clipped, tc.clipped[i])
				}
				switch {
				case r.Clipped && (len(r.Content) > 2*transcriptBytes || !strings.Contains(r.Content, fmt.Sprintf("%s%d of %d bytes]", clipMarker, transcriptBytes, tc.sizes[i]))):
					t.Fatalf("result %d = %d bytes, want it cut with a marker", i, len(r.Content))
				case !r.Clipped && len(r.Content) != tc.sizes[i]:
					t.Fatalf("result %d = %d bytes, want %d", i, len(r.Content), tc.sizes[i])
				}
			}
		})
	}
}

// A version 3 transcript is still read: its results were cut as they were
// written, so those carrying the marker are marked and not cut again.
func TestOpenSessionReadsVersion3(t *testing.T) {
	cut := "head [tau: transcript keeps 1024 of 9000 bytes] tail"
	path := writeTranscript(t,
		`{"v":3,"cwd":"/work"}`,
		`{"role":"user","text":"q"}`,
		`{"role":"assistant","calls":[{"id":"a","name":"bash"},{"id":"b","name":"bash"}]}`,
		`{"role":"tool","results":[{"call_id":"a","content":"`+cut+`"}]}`,
		`{"role":"tool","results":[{"call_id":"b","content":"short"}]}`,
		`{"role":"assistant","text":"done"}`,
	)

	_, messages, err := OpenSession(path)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	got := results(messages)
	if len(got) != 2 || !got[0].Clipped || got[1].Clipped {
		t.Fatalf("results = %+v, want the cut one marked", got)
	}
	if got[0].Content != cut {
		t.Fatalf("content = %q, want %q as written", got[0].Content, cut)
	}
	if !hasClipped(messages) {
		t.Fatal("hasClipped = false")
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
