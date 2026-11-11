package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

func TestFailedResumePreservesConfigurationAndReleasesLock(t *testing.T) {
	for _, content := range []string{
		"",
		`{"v":1,"type":"meta","effort":"low","read_only":false}` + "\n",
		`{"v":1,"seq":1,"type":"meta","effort":"low","read_only":false}` + "\ninvalid\n",
	} {
		t.Run(fmt.Sprintf("%d bytes", len(content)), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := config{effort: "max", baseURL: "https://example.invalid", budget: 1234}
			before := cfg
			mode := tool.NewMode(true)
			mode.SetReadOnly(true)
			for range 2 {
				_, _, closeSession, err := openResumedSession(path, agent.Info{}, &cfg, mode)
				if closeSession != nil {
					closeSession()
				}
				if err == nil || errors.Is(err, errSessionInUse) {
					t.Fatalf("resume error = %v, want load failure with no leaked lock", err)
				}
				if cfg != before || !mode.ReadOnly() {
					t.Fatalf("failed resume changed configuration: %+v, readOnly=%v", cfg, mode.ReadOnly())
				}
			}
		})
	}
}

func TestSuccessfulResumeAdoptsAndRecordsConfiguration(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprint(readOnly), func(t *testing.T) {
			isolateState(t)
			path := writeSession(t, "20261102T120000.000-4", t.TempDir(), "low", readOnly, []openai.Message{
				{Role: openai.RoleUser, Text: "before"},
			})
			cfg := config{effort: "max", baseURL: "https://example.invalid", budget: 1234}
			mode := tool.NewMode(true)
			mode.SetReadOnly(!readOnly)
			_, replay, closeSession, err := openResumedSession(path, agent.Info{}, &cfg, mode)
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
			if cfg.effort != "low" || mode.ReadOnly() != readOnly || replay.Effort != "low" {
				t.Fatalf("configuration not restored: %+v, readOnly=%v, replay=%+v", cfg, mode.ReadOnly(), replay)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			var recorded agent.SessionConfig
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &recorded); err != nil {
				t.Fatal(err)
			}
			if recorded.Effort != cfg.effort || recorded.ReadOnly == nil || *recorded.ReadOnly != readOnly ||
				recorded.BaseURL != cfg.baseURL || recorded.ContextBudget != cfg.budget || !recorded.Resumed {
				t.Fatalf("recorded config = %+v, want effective runtime configuration", recorded)
			}
		})
	}
}

// writeSession creates one transcript in the configured state directory.
func writeSession(t *testing.T, sid, cwd, effort string, readOnly bool, msgs []openai.Message) string {
	t.Helper()

	path := filepath.Join(fsutil.SessionDir(), sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	s := agent.NewSession(f, agent.Info{Session: sid, Model: "deepseek-flash", Cwd: cwd})
	if err := s.RecordMeta(agent.Meta{Effort: effort, ReadOnly: readOnly}); err != nil {
		t.Fatalf("meta: %v", err)
	}
	for _, m := range msgs {
		if err := s.Record(m); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	return path
}

func TestMainContinuesTheNewestSessionInTheDirectory(t *testing.T) {
	var requests []string
	srv := sseServer(t, "resumed", func(r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		requests = append(requests, string(data))
	})
	state := cliEnv(t)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeSession(t, "20261028T120000.000-1", cwd, "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "earlier question"},
		{Role: openai.RoleAssistant, Text: "earlier answer"},
	})

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-p", "follow up", "--continue", "--base-url", srv.URL}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if got := stdout.String(); got != "resumed\n" {
		t.Fatalf("stdout = %q", got)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	for _, want := range []string{"earlier question", "earlier answer", "follow up"} {
		if !strings.Contains(requests[0], want) {
			t.Fatalf("request missing %q: %s", want, requests[0])
		}
	}
	if !strings.Contains(stderr.String(), "resumed session 20261028T120000.000-1") {
		t.Fatalf("stderr = %q, want a resume notice", stderr.String())
	}

	// The turn is appended to the same transcript, with no second meta line and
	// no second file.
	paths, err := filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("session files = %v, err = %v, want one", paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if n := strings.Count(string(data), `"type":"meta"`); n != 1 {
		t.Fatalf("meta records = %d, want the original one only:\n%s", n, data)
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatalf("last record: %v", err)
	}
	if last["role"] != "assistant" || last["text"] != "resumed" {
		t.Fatalf("last record = %v, want the new answer", last)
	}
	// The session names itself once, on the header the first run wrote.
	var header map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &header); err != nil {
		t.Fatalf("header: %v", err)
	}
	if got, want := header["sid"], "20261028T120000.000-1"; got != want {
		t.Fatalf("sid = %v, want %v", got, want)
	}
}

func TestMainResumeRestoresRuntimeConfig(t *testing.T) {
	var body string
	srv := sseServer(t, "ok", func(r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
	})
	cliEnv(t)
	t.Setenv("TAU_REASONING_EFFORT", "high")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path := writeSession(t, "20261028T120000.123-2", cwd, "low", false, []openai.Message{
		{Role: openai.RoleUser, Text: "before"},
	})
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	s := agent.NewSession(f, agent.Info{Session: "20261028T120000.123-2", Model: "deepseek-flash", Cwd: cwd})
	s.Resume(2)
	readOnly := false
	if err := s.RecordConfig(agent.SessionConfig{Effort: "max", ReadOnly: &readOnly}); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-p", "after", "--resume", "20261028T120000.123-2", "--base-url", srv.URL}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(body, `"reasoning_effort":"max"`) {
		t.Fatalf("request did not carry the resumed effort: %s", body)
	}
}

func TestMainResumeRejectsUnknownOrConflictingFlags(t *testing.T) {
	cliEnv(t)
	srv := sseServer(t, "ok", func(*http.Request) {
		t.Error("an invalid resume reached the provider")
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown id", args: []string{"-p", "hi", "--resume", "missing"}, want: `no session matches "missing"`},
		{name: "both flags", args: []string{"-p", "hi", "--continue", "--resume", "x"}, want: "cannot be used together"},
		{name: "empty id", args: []string{"-p", "hi", "--resume", " "}, want: "--resume needs a session id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := append(tc.args, "--base-url", srv.URL)
			if code := Main(args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
}

func TestResolveSessionIDAcceptsUniquePrefix(t *testing.T) {
	isolateState(t)
	cwd := t.TempDir()
	writeSession(t, "20261028T120000.000-1", cwd, "high", false, nil)
	writeSession(t, "20261029T120000.000-2", cwd, "high", false, nil)

	path, err := resolveSessionID("20261028")
	if err != nil {
		t.Fatalf("resolveSessionID: %v", err)
	}
	if got := filepath.Base(path); got != "20261028T120000.000-1.jsonl" {
		t.Fatalf("path = %q", got)
	}
	if _, err := resolveSessionID("2026102"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous id error = %v", err)
	}
}

// A record cut off by a killed process is dropped before appending, so it
// cannot swallow the resumed turn.
func TestResumeTruncatesAPartialFinalRecord(t *testing.T) {
	srv := sseServer(t, "ok", nil)
	cliEnv(t)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(fsutil.SessionDir(), "20261028T120000.000-9.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("{\"v\":1,\"seq\":1,\"sid\":\"20261028T120000.000-9\",\"model\":\"m\",\"cwd\":%q,\"type\":\"meta\",\"read_only\":false}\n", cwd) +
		fmt.Sprintf("{\"v\":1,\"seq\":2,\"sid\":\"20261028T120000.000-9\",\"model\":\"m\",\"cwd\":%q,\"role\":\"user\",\"text\":\"old\"}\n", cwd) +
		`{"v":1,"seq":3,"sid":"20261028T120000.000-9","mod`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-p", "again", "--resume", "20261028T120000.000-9", "--base-url", srv.URL}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "final record was incomplete") {
		t.Fatalf("stderr = %q, want the truncation notice", stderr.String())
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	replay, err := agent.LoadSession(f)
	if err != nil {
		t.Fatalf("LoadSession after resume: %v", err)
	}
	if replay.Truncated {
		t.Fatal("the resumed file still ends in a partial record")
	}
	if len(replay.Messages) < 3 || replay.Messages[len(replay.Messages)-1].Text != "ok" {
		t.Fatalf("messages = %+v, want the resumed answer", replay.Messages)
	}
}

// --continue names the newest session in the directory even when that file is
// not resumable; silently falling back to an older conversation would be wrong.
func TestContinueReportsTheNewestUnresumableSession(t *testing.T) {
	cliEnv(t)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeSession(t, "20261028T120000.000-1", cwd, "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "older"},
	})
	newer := filepath.Join(fsutil.SessionDir(), "20261029T120000.000-2.jsonl")
	if err := os.MkdirAll(filepath.Dir(newer), 0o700); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("{\"v\":1,\"seq\":1,\"sid\":\"20261029T120000.000-2\",\"model\":\"m\",\"cwd\":%q,\"type\":\"meta\",\"read_only\":false}\n", cwd) +
		fmt.Sprintf("{\"v\":1,\"seq\":2,\"sid\":\"20261029T120000.000-2\",\"model\":\"m\",\"cwd\":%q,\"role\":\"user\",\"text\":\"newer\"}\n", cwd) +
		fmt.Sprintf("{\"v\":1,\"seq\":3,\"sid\":\"20261029T120000.000-2\",\"model\":\"m\",\"cwd\":%q,\"type\":\"compact\",\"removed\":1,\"kept\":0}\n", cwd)
	if err := os.WriteFile(newer, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Main([]string{"-p", "again", "--continue"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no recorded summary") {
		t.Fatalf("stderr = %q, want the unresumable session's error", stderr.String())
	}
}

// /resume lists only the transcripts recorded in the working directory, newest
// first.
func TestSessionSummariesFiltersByDirectory(t *testing.T) {
	isolateState(t)
	here := t.TempDir()
	elsewhere := t.TempDir()

	writeSession(t, "20261028T120000.000-1", here, "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "older"},
	})
	writeSession(t, "20261029T120000.000-2", here, "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "newer"},
	})
	writeSession(t, "20261030T120000.000-3", elsewhere, "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "other directory"},
	})
	// A transcript from before the current envelope cannot be replayed, so the
	// list does not offer it.
	legacy := filepath.Join(fsutil.SessionDir(), "20261031T120000.000-4.jsonl")
	if err := os.WriteFile(legacy, []byte(`{"kind":"header","cwd":"`+here+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	list, err := sessionSummaries(here, "")
	if err != nil {
		t.Fatalf("sessionSummaries: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("sessions = %+v, want the two resumable ones in this directory", list)
	}
	if list[0].Sid != "20261029T120000.000-2" || list[0].First != "newer" {
		t.Fatalf("first = %+v, want the newest session", list[0])
	}
	if list[1].Sid != "20261028T120000.000-1" || list[1].First != "older" {
		t.Fatalf("second = %+v, want the older session", list[1])
	}
}

// The list leads with the session last worked in, not the last one started,
// and leaves out the one this process is appending to.
func TestSessionSummariesOrderByActivity(t *testing.T) {
	isolateState(t)
	here := t.TempDir()
	write := func(sid, ts string) {
		t.Helper()
		content := fmt.Sprintf("{\"v\":2,\"seq\":1,\"ts\":\"2026-10-28T12:00:00.000Z\",\"sid\":%q,\"model\":\"m\",\"cwd\":%q,\"type\":\"meta\",\"read_only\":false}\n", sid, here) +
			fmt.Sprintf("{\"seq\":2,\"role\":\"user\",\"text\":%q}\n", sid) +
			fmt.Sprintf("{\"seq\":3,\"ts\":%q,\"role\":\"assistant\",\"text\":\"ok\"}\n", ts)
		if err := os.WriteFile(filepath.Join(fsutil.SessionDir(), sid+".jsonl"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(fsutil.SessionDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	write("20261028T120000.000-1", "2026-11-02T09:00:00.000Z")
	write("20261029T120000.000-2", "2026-10-29T12:05:00.000Z")
	write("20261030T120000.000-3", "2026-11-05T09:00:00.000Z")

	list, err := sessionSummaries(here, "20261030T120000.000-3")
	if err != nil {
		t.Fatalf("sessionSummaries: %v", err)
	}
	if len(list) != 2 || list[0].Sid != "20261028T120000.000-1" || list[1].Sid != "20261029T120000.000-2" {
		t.Fatalf("sessions = %+v, want the older but more recently active session first, and the current one left out", list)
	}
}
