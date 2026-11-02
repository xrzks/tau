package cli

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/core"
)

func TestHeadlessSinkToolOutput(t *testing.T) {
	for _, debug := range []bool{false, true} {
		name := "without debug"
		if debug {
			name = "with debug"
		}
		t.Run(name, func(t *testing.T) {
			var stdout, stderr, debugLog bytes.Buffer
			var logger *log.Logger
			if debug {
				logger = log.New(&debugLog, "", 0)
			}
			sink, finish := headlessSink(&stdout, &stderr, logger)
			call := &core.CallPart{Name: "read", Args: []byte(`{"path":"file.go"}`)}

			sink(agent.Event{Kind: agent.EventTextDelta, Text: "answer"})
			sink(agent.Event{Kind: agent.EventCallStart, Call: call, Summary: "file.go"})
			sink(agent.Event{Kind: agent.EventCallEnd, Call: call, Text: "é"})
			sink(agent.Event{Kind: agent.EventCallEnd, Text: ""})
			sink(agent.Event{Kind: agent.EventCallEnd, Text: "boom", IsError: true})
			sink(agent.Event{Kind: agent.EventCallEnd, IsError: true})
			if err := finish(); err != nil {
				t.Fatal(err)
			}

			if got := stdout.String(); got != "answer\n" {
				t.Fatalf("stdout = %q, want only the answer", got)
			}
			want := "[tool] read file.go\n[tool] read -> 1 line\n[tool] error: boom\n[tool] error\n"
			if got := stderr.String(); got != want {
				t.Fatalf("stderr = %q, want %q", got, want)
			}
			wantLog := ""
			if debug {
				wantLog = "[tool] done (2 bytes)\n"
			}
			if got := debugLog.String(); got != wantLog {
				t.Fatalf("debug log = %q, want %q", got, wantLog)
			}
		})
	}
}

// Each result goes to stderr with the tail of a failure: a pipeline cannot
// open the rest afterwards, so the tail is the only copy there is.
func TestHeadlessSinkResults(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr, nil)

	bash := &core.CallPart{Name: "bash"}
	sink(agent.Event{Kind: agent.EventCallEnd, Call: bash, Text: "ok\n"})
	sink(agent.Event{Kind: agent.EventCallEnd, Call: bash, Text: "boom\nexit code 1\n", IsError: true})

	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want the answer stream only", stdout.String())
	}
	// The exit note is lifted into the status line, so it is not repeated
	// below it.
	want := "[tool] bash -> 1 line\n  ok\n[tool] bash -> exit 1 · 1 line\n  boom\n"
	if got := stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

// The failure tail is bounded, so a runaway command cannot bury the answer it
// belongs to.
func TestHeadlessFailureTailIsBounded(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr, nil)

	text := strings.Repeat("line\n", failureTail+5)
	sink(agent.Event{Kind: agent.EventCallEnd, Call: &core.CallPart{Name: "bash"}, Text: text, IsError: true})

	got := strings.Count(stderr.String(), "  line\n")
	if got != failureTail {
		t.Fatalf("tail rows = %d, want %d", got, failureTail)
	}
	if !strings.Contains(stderr.String(), "exit code") && !strings.Contains(stderr.String(), "  line") {
		t.Fatalf("stderr = %q, want the output's tail", stderr.String())
	}
}

// A compaction, a retry, a notice and the terminal error are all harness
// remarks: headless reports them on stderr and leaves stdout to the answer. An
// interrupt is the user's own doing and stays silent.
func TestHeadlessSinkRemarks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event agent.Event
		want  string
	}{
		{
			name:  "compaction",
			event: agent.Event{Kind: agent.EventCompacted, Compaction: &agent.Compaction{Removed: 41, Kept: 8}},
			want:  "[compact] 41 messages summarized, 8 kept\n",
		},
		{
			name:  "retry",
			event: agent.Event{Kind: agent.EventRetry, Text: "provider: 429: slow down: retrying in 2s (attempt 1 of 3)"},
			want:  "[retry] provider: 429: slow down: retrying in 2s (attempt 1 of 3)\n",
		},
		{
			name:  "notice",
			event: agent.Event{Kind: agent.EventNotice, Text: "provider: response truncated (finish_reason: length)"},
			want:  "[notice] provider: response truncated (finish_reason: length)\n",
		},
		{
			name:  "done",
			event: agent.Event{Kind: agent.EventDone, Err: errors.New("provider: 401: bad key")},
			want:  "tau: provider: 401: bad key\n",
		},
		{
			name:  "interrupt is silent",
			event: agent.Event{Kind: agent.EventDone, Err: context.Canceled},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			sink, finish := headlessSink(&stdout, &stderr, nil)

			sink(tc.event)
			if err := finish(); err != nil {
				t.Fatal(err)
			}

			if got := stderr.String(); got != tc.want {
				t.Fatalf("stderr = %q, want %q", got, tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want only the answer", stdout.String())
			}
		})
	}
}

// An image read shows nothing on stdout, but its notice reaches stderr: the
// successful read preview is intentionally hidden.
func TestHeadlessImageNotice(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, finish := headlessSink(&stdout, &stderr, nil)
	call := &core.CallPart{Name: "read", Args: []byte(`{"path":"/tmp/shot.png"}`)}
	text := "PNG image: 4x3 -> 2x1; resized; source: /tmp/shot.png"

	sink(agent.Event{Kind: agent.EventCallStart, Call: call, Summary: "/tmp/shot.png"})
	sink(agent.Event{Kind: agent.EventNotice, Text: text})
	sink(agent.Event{Kind: agent.EventCallEnd, Call: call, Text: text})
	if err := finish(); err != nil {
		t.Fatal(err)
	}

	if got := stdout.String(); got != "" {
		t.Fatalf("stdout = %q, want nothing", got)
	}
	want := "[tool] read /tmp/shot.png\n[notice] " + text + "\n[tool] read -> 1 line\n"
	if got := stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}
