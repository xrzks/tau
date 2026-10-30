package cli

import (
	"bytes"
	"encoding/json"
	"errors"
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

func TestMainHelpDescribesDeepSeek(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	for _, want := range []string{
		"DeepSeek coding agent; requires DEEPSEEK_API_KEY",
		"DeepSeek model (default deepseek-flash; overrides TAU_MODEL)",
		"advanced: override the DeepSeek API base URL for chat, search and fetch",
		"default https://api.deepseek.com; overrides TAU_BASE_URL",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("usage missing %q:\n%s", want, stderr.String())
		}
	}
}

func TestMainRequiresDeepSeekAPIKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "not-a-deepseek-key")
	t.Setenv("OPENROUTER_API_KEY", "not-a-deepseek-key")
	t.Setenv("TAU_REASONING_EFFORT", "high")

	for _, tc := range []struct {
		name    string
		args    []string
		baseURL string
	}{
		{name: "defaults"},
		{name: "custom endpoint flag", args: []string{"--model", "custom", "--base-url", "https://proxy.example.com"}},
		{name: "custom endpoint environment", baseURL: "https://proxy.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TAU_MODEL", "")
			t.Setenv("TAU_BASE_URL", tc.baseURL)
			var stdout, stderr bytes.Buffer
			args := append([]string{"-p", "hi"}, tc.args...)
			if code := Main(args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
			}
			if got := stderr.String(); got != "tau: DEEPSEEK_API_KEY is not set\n" {
				t.Fatalf("stderr = %q, want the missing DeepSeek key error", got)
			}
			if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout.String())
			}
		})
	}
}

func TestMainCustomEndpointUsesDeepSeekKey(t *testing.T) {
	for _, source := range []string{"environment", "flags"} {
		t.Run(source, func(t *testing.T) {
			var gotAuth, gotPath, gotModel string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
				var body struct {
					Model string `json:"model"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				gotModel = body.Model
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(srv.Close)

			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
			t.Setenv("TAU_REASONING_EFFORT", "high")
			t.Setenv("DEEPSEEK_API_KEY", "deepseek-test-key")
			t.Setenv("OPENAI_API_KEY", "wrong-key")
			t.Setenv("OPENROUTER_API_KEY", "wrong-key")
			t.Setenv("TAU_MODEL", "deepseek-custom")
			t.Setenv("TAU_BASE_URL", srv.URL)
			args := []string{"-p", "hi"}
			if source == "flags" {
				t.Setenv("TAU_MODEL", "wrong-model")
				t.Setenv("TAU_BASE_URL", "https://unused.example.com")
				args = append(args, "--model", "deepseek-custom", "--base-url", srv.URL)
			}

			var stdout, stderr bytes.Buffer
			if code := Main(args, &stdout, &stderr); code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
			}
			if gotAuth != "Bearer deepseek-test-key" || gotPath != "/chat/completions" || gotModel != "deepseek-custom" {
				t.Fatalf("request auth = %q, path = %q, model = %q", gotAuth, gotPath, gotModel)
			}
			if got := stdout.String(); got != "ok\n" {
				t.Fatalf("stdout = %q, want the headless answer", got)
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
			sink, finish := headlessSink(stdout, io.Discard, nil)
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
	sink, _ := headlessSink(&stdout, &stderr, nil)

	sink(agent.Event{Kind: agent.EventCallEnd, Text: "boom\nexit code 1", IsError: true})
	sink(agent.Event{Kind: agent.EventCallEnd, Text: "ok"})

	if got := stderr.String(); got != "[tool] error: boom\nexit code 1\n" {
		t.Fatalf("stderr = %q, want only the tool error", got)
	}
	if stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
}

func TestMainHelpOnlyListsTerminalModes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	for _, want := range []string{"USAGE:", "tau [flags]", "interactive TUI", "-p", "-model"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("usage missing %q:\n%s", want, stderr.String())
		}
	}
	for _, removed := range []string{"serve", "-addr", "-token", "-allow-remote"} {
		if strings.Contains(stderr.String(), removed) {
			t.Fatalf("usage still advertises %q:\n%s", removed, stderr.String())
		}
	}
}

func TestMainRejectsWebInterfaceArguments(t *testing.T) {
	// Removed entry points must fail before environment setup, even without a key.
	t.Setenv("DEEPSEEK_API_KEY", "")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "subcommand", args: []string{"serve"}, want: `unexpected argument "serve"`},
		{name: "subcommand help", args: []string{"serve", "-h"}, want: `unexpected argument "serve"`},
		{name: "launcher flag", args: []string{"--serve"}, want: "flag provided but not defined"},
		{name: "address", args: []string{"-addr", "127.0.0.1:0"}, want: "flag provided but not defined"},
		{name: "token", args: []string{"-token", "secret"}, want: "flag provided but not defined"},
		{name: "remote", args: []string{"-allow-remote"}, want: "flag provided but not defined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Main(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout.String())
			}
		})
	}
}
