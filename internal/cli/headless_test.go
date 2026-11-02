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

// A compaction is a harness action, so headless reports it on stderr and leaves
// stdout to the answer.
func TestHeadlessSinkCompaction(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, finish := headlessSink(&stdout, &stderr, nil)

	sink(agent.Event{Kind: agent.EventCompacted, Compaction: &agent.Compaction{Removed: 41, Kept: 8}})
	if err := finish(); err != nil {
		t.Fatal(err)
	}

	if got := stderr.String(); got != "[compact] 41 messages summarized, 8 kept\n" {
		t.Fatalf("stderr = %q", got)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want only the answer", stdout.String())
	}
}

// A retry is a pause, so headless says so on stderr: an answer that arrives
// after a silence should not look like a hang.
func TestHeadlessSinkRetry(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr, nil)

	sink(agent.Event{Kind: agent.EventRetry, Text: "provider: 429: slow down: retrying in 2s (attempt 1 of 3)"})

	if got := stderr.String(); got != "[retry] provider: 429: slow down: retrying in 2s (attempt 1 of 3)\n" {
		t.Fatalf("stderr = %q", got)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want only the answer", stdout.String())
	}
}

// A notice is a harness remark, so headless reports it on stderr and leaves
// stdout to the answer.
func TestHeadlessSinkNotice(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr, nil)

	sink(agent.Event{Kind: agent.EventNotice, Text: "provider: response truncated (finish_reason: length)"})

	if got := stderr.String(); got != "[notice] provider: response truncated (finish_reason: length)\n" {
		t.Fatalf("stderr = %q", got)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want only the answer", stdout.String())
	}
}

// The terminal error arrives as the run's Done event; an interrupt is the
// user's own doing and stays silent.
func TestHeadlessSinkDone(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr, nil)

	sink(agent.Event{Kind: agent.EventDone, Err: errors.New("provider: 401: bad key")})
	sink(agent.Event{Kind: agent.EventDone, Err: context.Canceled})

	if got, want := stderr.String(), "tau: provider: 401: bad key\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want only the answer", stdout.String())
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
