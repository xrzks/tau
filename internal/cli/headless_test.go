package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// Without a terminal on stderr a one-shot answer is quiet: the answer goes to
// stdout and only what the user has to know reaches stderr. An interrupt is the
// user's own doing and stays silent.
func TestOnceSinkIsQuietOffATerminal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []agent.Event
		stdout string
		stderr string
	}{
		{
			name: "answer and calls",
			events: []agent.Event{
				{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "uname", Started: true}},
				{Kind: agent.EventCall, Call: agent.Call{Part: openai.CallPart{Name: "bash"}}},
				{Kind: agent.EventText, Text: "answer"},
			},
			stdout: "answer\n",
		},
		{
			name:   "retry",
			events: []agent.Event{{Kind: agent.EventNotice, Notice: agent.Notice{Kind: agent.NoticeRetry, Text: "429: retrying in 2s"}}},
		},
		{
			name:   "notice",
			events: []agent.Event{{Kind: agent.EventNotice, Notice: agent.Notice{Text: "response truncated"}}},
			stderr: "tau: response truncated\n",
		},
		{
			// A failed run is returned to main, which reports it.
			name:   "error",
			events: []agent.Event{{Kind: agent.EventDone, Err: errors.New("provider: 401: bad key")}},
		},
		{
			name:   "interrupt",
			events: []agent.Event{{Kind: agent.EventDone, Err: context.Canceled}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			sink, finish := onceSink(&stdout, &stderr, false)
			for _, e := range tc.events {
				sink(e)
			}
			if err := finish(); err != nil {
				t.Fatal(err)
			}
			if stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Fatalf("stdout = %q, stderr = %q; want %q and %q", stdout.String(), stderr.String(), tc.stdout, tc.stderr)
			}
		})
	}
}

// What the model says before a tool call is a paragraph of its own, not glued
// to the first line of the answer.
func TestOnceSinkSeparatesTextAroundCalls(t *testing.T) {
	call := agent.Call{Part: openai.CallPart{Name: "read"}, Started: true}
	for _, tc := range []struct {
		before, want string
	}{
		{"Let me check the file.", "Let me check the file.\n\nIt exports Foo.\n"},
		{"Let me check the file.\n", "Let me check the file.\n\nIt exports Foo.\n"},
	} {
		var stdout, stderr bytes.Buffer
		sink, finish := onceSink(&stdout, &stderr, false)
		sink(agent.Event{Kind: agent.EventText, Text: tc.before})
		sink(agent.Event{Kind: agent.EventCall, Call: call})
		sink(agent.Event{Kind: agent.EventCall, Call: agent.Call{Part: call.Part}})
		sink(agent.Event{Kind: agent.EventText, Text: "It exports "})
		sink(agent.Event{Kind: agent.EventText, Text: "Foo."})
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		if stdout.String() != tc.want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), tc.want)
		}
	}
}

func TestOnceSinkDropsControlCharacters(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, finish := onceSink(&stdout, &stderr, false)
	sink(agent.Event{Kind: agent.EventText, Text: "a\x1b]52;c;eA==\x07b"})
	sink(agent.Event{Kind: agent.EventNotice, Notice: agent.Notice{Text: "bad\x1b[2Jnews"}})
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "a]52;c;eA==b\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if got, want := stderr.String(), "tau: bad[2Jnews\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

// On a terminal, stderr carries one status line that names the step and is
// erased before the answer is written.
func TestOnceSinkStatusLineGivesWayToTheAnswer(t *testing.T) {
	var stdout, stderr bytes.Buffer
	w := &onceWriter{out: bufio.NewWriter(&stdout), stderr: &stderr, newline: true, width: 40}

	w.status("thinking")
	w.Call(agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "go version", Started: true})
	w.Text("go1.27")
	w.Call(agent.Call{Part: openai.CallPart{Name: "bash"}, Summary: "later", Started: true})

	got := stderr.String()
	want := "\r" + ansi.EraseEntireLine + "· thinking" +
		"\r" + ansi.EraseEntireLine + "· bash: go version" +
		"\r" + ansi.EraseEntireLine
	if got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	if strings.Contains(got, "later") {
		t.Fatal("a status line came back after the answer started")
	}
	if stdout.String() != "go1.27" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}
