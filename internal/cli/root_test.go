package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/agent"
)

func TestPromptGiven(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "absent", args: nil, want: false},
		{name: "empty value", args: []string{"-p", ""}, want: true},
		{name: "value", args: []string{"-p", "fix the tests"}, want: true},
		{name: "other flag only", args: []string{"--debug"}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("tau", flag.ContinueOnError)
			fs.SetOutput(&bytes.Buffer{})
			fs.String("p", "", "")
			fs.Bool("debug", false, "")

			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse(%q): %v", tc.args, err)
			}
			if got := promptGiven(fs); got != tc.want {
				t.Fatalf("promptGiven(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestMainEmptyPromptRunsHeadless(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	t.Setenv("DEEPSEEK_API_KEY", "test")
	t.Setenv("TAU_MODEL", "")
	t.Setenv("TAU_BASE_URL", "")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)

	var stdout, stderr bytes.Buffer
	code := Main([]string{"-p", "", "--base-url", srv.URL}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if got := stdout.String(); got != "ok\n" {
		t.Fatalf("stdout = %q, want the headless answer", got)
	}

	sessions, err := filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("session files = %v, err = %v; want exactly one", sessions, err)
	}
	data, err := os.ReadFile(sessions[0])
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("session has %d lines, want meta and the assistant turn:\n%s", len(lines), data)
	}

	var meta struct {
		Type    string   `json:"type"`
		Version int      `json:"v"`
		Model   string   `json:"model"`
		Cwd     string   `json:"cwd"`
		Argv    []string `json:"argv"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &meta); err != nil {
		t.Fatalf("meta line: %v (%q)", err, lines[0])
	}
	cwd, _ := os.Getwd()
	if meta.Type != "meta" || meta.Version != agent.SessionVersion || meta.Model == "" || meta.Cwd != cwd || len(meta.Argv) == 0 {
		t.Fatalf("meta = %+v", meta)
	}

	// The message line repeats the run's context, so it reads without the meta
	// line: that is what makes a single line or a tail useful.
	var msg struct {
		Version int    `json:"v"`
		Seq     int    `json:"seq"`
		Ts      string `json:"ts"`
		Sid     string `json:"sid"`
		Model   string `json:"model"`
		Cwd     string `json:"cwd"`
		Role    string `json:"role"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &msg); err != nil {
		t.Fatalf("message line: %v (%q)", err, lines[1])
	}
	stem := strings.TrimSuffix(filepath.Base(sessions[0]), ".jsonl")
	if msg.Role != "assistant" || msg.Text != "ok" {
		t.Fatalf("message = %+v, want the assistant turn", msg)
	}
	if msg.Version != agent.SessionVersion || msg.Seq != 2 || msg.Ts == "" || msg.Sid != stem ||
		msg.Model != meta.Model || msg.Cwd != cwd {
		t.Fatalf("message context = %+v, want version %d, seq 2, sid %q, model %q, cwd %q",
			msg, agent.SessionVersion, stem, meta.Model, cwd)
	}
}

func TestMainListsSkillsInSystemPrompt(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	skill := filepath.Join(home, ".agents", "skills", "review")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(skill, "SKILL.md")
	if err := os.WriteFile(path, []byte("---\nname: review\ndescription: Review a diff.\n---\n"), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	t.Setenv("HOME", home)
	t.Setenv("DEEPSEEK_API_KEY", "test")
	t.Setenv("TAU_MODEL", "")
	t.Setenv("TAU_BASE_URL", "")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-p", "hi", "--base-url", srv.URL}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}

	req := string(body)
	for _, want := range []string{"# Skills", "- review: Review a diff.", path} {
		if !strings.Contains(req, want) {
			t.Fatalf("request body missing %q: %s", want, req)
		}
	}
}

func TestInvalidReasoningEffortIsUsageError(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "test")
	t.Setenv("TAU_REASONING_EFFORT", "")

	var stdout, stderr bytes.Buffer
	code := Main([]string{"-p", "hi", "-reasoning-effort", "huge"}, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "low, high or max") {
		t.Fatalf("stderr = %q, want the accepted levels", stderr.String())
	}
}

type failingWriter struct {
	writesBeforeFailure int
	err                 error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.writesBeforeFailure == 0 {
		return 0, w.err
	}
	w.writesBeforeFailure--
	return len(p), nil
}

func TestMainHeadlessOutputFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	t.Setenv("DEEPSEEK_API_KEY", "test")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	for _, tc := range []struct {
		name                string
		writesBeforeFailure int
	}{
		{name: "answer"},
		{name: "final newline", writesBeforeFailure: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeErr := errors.New("output unavailable")
			stdout := &failingWriter{writesBeforeFailure: tc.writesBeforeFailure, err: writeErr}
			var stderr bytes.Buffer
			code := Main([]string{"-p", "hi", "--base-url", srv.URL, "--reasoning-effort", "high"}, stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "tau: output: "+writeErr.Error()) {
				t.Fatalf("stderr = %q, want the output error", stderr.String())
			}
		})
	}
}

func TestHeadlessSinkReturnsFirstOutputError(t *testing.T) {
	for _, tc := range []struct {
		name                string
		text                string
		writesBeforeFailure int
	}{
		{name: "write", text: strings.Repeat("x", 8192)},
		{name: "flush", text: "ok"},
		{name: "already terminated", text: "ok\n"},
		{name: "final newline", text: "ok", writesBeforeFailure: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeErr := errors.New("first output error")
			stdout := &failingWriter{writesBeforeFailure: tc.writesBeforeFailure, err: writeErr}
			sink, finish := headlessSink(stdout, io.Discard)
			sink(agent.Event{Kind: agent.EventTextDelta, Text: tc.text})
			if err := finish(); !errors.Is(err, writeErr) {
				t.Fatalf("finish() = %v, want %v", err, writeErr)
			}

			stdout.err = errors.New("later output error")
			sink(agent.Event{Kind: agent.EventTextDelta, Text: "more"})
			if err := finish(); !errors.Is(err, writeErr) {
				t.Fatalf("finish() after more output = %v, want the first error %v", err, writeErr)
			}
		})
	}
}

func TestHeadlessSinkReportsToolErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	sink, _ := headlessSink(&stdout, &stderr)

	sink(agent.Event{Kind: agent.EventCallEnd, Text: "boom\nexit code 1", IsError: true})
	sink(agent.Event{Kind: agent.EventCallEnd, Text: "ok"})

	if !strings.Contains(stderr.String(), "[tool] error: boom\nexit code 1\n") {
		t.Fatalf("stderr = %q, want the tool error", stderr.String())
	}
	if !strings.Contains(stderr.String(), "[tool] done (2 bytes)") {
		t.Fatalf("stderr = %q, want the done line", stderr.String())
	}
}
