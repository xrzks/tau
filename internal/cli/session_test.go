package cli

import (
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
			cfg := config{effort: "max", baseURL: "https://example.invalid"}
			before := cfg
			for range 2 {
				_, _, closeSession, err := openResumedSession(path, agent.Info{}, &cfg)
				if closeSession != nil {
					closeSession()
				}
				if err == nil || errors.Is(err, errSessionInUse) {
					t.Fatalf("resume error = %v, want load failure with no leaked lock", err)
				}
				if cfg != before {
					t.Fatalf("failed resume changed configuration: %+v", cfg)
				}
			}
		})
	}
}

func TestSuccessfulResumeAdoptsAndRecordsConfiguration(t *testing.T) {
	isolateState(t)
	path := writeSession(t, "20261102T120000.000-4", t.TempDir(), "low", false, []openai.Message{
		{Role: openai.RoleUser, Text: "before"},
	})
	cfg := config{effort: "max", baseURL: "https://example.invalid"}
	_, replay, closeSession, err := openResumedSession(path, agent.Info{}, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	if cfg.effort != "low" || replay.Effort != "low" {
		t.Fatalf("configuration not restored: %+v, replay=%+v", cfg, replay)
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
	if recorded.Effort != cfg.effort || recorded.BaseURL != cfg.baseURL || !recorded.Resumed {
		t.Fatalf("recorded config = %+v, want effective runtime configuration", recorded)
	}
}

// writeSession creates one transcript in the configured state directory.
func writeSession(t *testing.T, sid, cwd, effort string, noCwd bool, msgs []openai.Message) string {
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
	if err := s.RecordMeta(agent.Meta{Effort: effort, NoCwd: noCwd}); err != nil {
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

	code, stdout, stderr := once(t, "", "-c", "--base-url", srv.URL, "follow", "up")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if stdout != "resumed\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	for _, want := range []string{"earlier question", "earlier answer", "follow up"} {
		if !strings.Contains(requests[0], want) {
			t.Fatalf("request missing %q: %s", want, requests[0])
		}
	}
	if !strings.Contains(stderr, "continuing session 20261028T120000.000-1") {
		t.Fatalf("stderr = %q, want a resume notice", stderr)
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

func TestMainContinueRestoresRuntimeConfig(t *testing.T) {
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
	if err := s.RecordConfig(agent.SessionConfig{Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if code, _, stderr := once(t, "", "-c", "--base-url", srv.URL, "after"); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(body, `"reasoning_effort":"max"`) {
		t.Fatalf("request did not carry the resumed effort: %s", body)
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

	code, _, stderr := once(t, "", "-c", "--base-url", srv.URL, "again")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "final record was incomplete") {
		t.Fatalf("stderr = %q, want the truncation notice", stderr)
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

	code, _, stderr := once(t, "", "--continue", "again")
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "can no longer be continued") {
		t.Fatalf("stderr = %q, want the unresumable session's error", stderr)
	}
}
