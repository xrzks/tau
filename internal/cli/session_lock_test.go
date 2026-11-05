package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

func TestResumedSessionHasExclusiveOwnership(t *testing.T) {
	isolateState(t)
	var messages []openai.Message
	for range 5 {
		messages = append(messages,
			openai.Message{Role: openai.RoleUser, Text: "question"},
			openai.Message{Role: openai.RoleAssistant, Text: "answer"})
	}
	path := writeSession(t, "20261102T120000.000-1", t.TempDir(), "high", false, messages)
	cfg := config{effort: "high"}
	mode := tool.NewMode(true)
	s, _, closeSession, err := openResumedSession(path, agent.Info{}, &cfg, mode)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A failed switch must not adopt the target's writable/high settings.
	cfg.effort = "max"
	mode.SetReadOnly(true)
	if _, _, closeOther, err := openResumedSession(path, agent.Info{}, &cfg, mode); !errors.Is(err, errSessionInUse) {
		if closeOther != nil {
			closeOther()
		}
		t.Fatalf("second resume = %v, want session in use", err)
	}
	if cfg.effort != "max" || !mode.ReadOnly() {
		t.Fatalf("failed switch changed runtime state: effort=%s, readOnly=%v", cfg.effort, mode.ReadOnly())
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("failed resume changed the transcript: %v", err)
	}

	// The owner can continue and compact without another writer invalidating
	// its message counts or sequence numbers.
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "next"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(openai.Message{Role: openai.RoleAssistant, Text: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCompaction(agent.SessionCompaction{Removed: 4, Kept: 8, Summary: "first two turns"}); err != nil {
		t.Fatal(err)
	}
	closeSession()
	_, replay, closeNext, err := openResumedSession(path, agent.Info{}, &cfg, mode)
	if err != nil {
		t.Fatal(err)
	}
	defer closeNext()
	if len(replay.Messages) != 9 || replay.Compactions != 1 {
		t.Fatalf("replay = %+v, want summary and eight kept messages", replay)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec struct {
			Seq int `json:"seq"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Seq != i+1 {
			t.Fatalf("line %d: seq = %d, want %d", i+1, rec.Seq, i+1)
		}
	}
}

func TestFreshSessionIsLockedUntilClosed(t *testing.T) {
	isolateState(t)
	s, closeSession := openSession(agent.Info{Model: "m"}, agent.Meta{Effort: "high"})
	defer closeSession()
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	paths, err := sessionFiles()
	if err != nil || len(paths) != 1 {
		t.Fatalf("session files = %v, err = %v", paths, err)
	}
	// A fresh writer must also refuse to append if its path is already owned.
	rival := &lazyFile{dir: filepath.Dir(paths[0]), name: filepath.Base(paths[0])}
	if n, err := rival.Write([]byte("unexpected\n")); n != 0 || !errors.Is(err, errSessionInUse) {
		t.Fatalf("rival write = %d, %v; want no write and session in use", n, err)
	}
	if rival.f != nil {
		t.Fatal("failed fresh writer leaked its descriptor")
	}
	cfg := config{effort: "high"}
	mode := tool.NewMode(true)
	if _, _, closeOther, err := openResumedSession(paths[0], agent.Info{}, &cfg, mode); !errors.Is(err, errSessionInUse) {
		if closeOther != nil {
			closeOther()
		}
		t.Fatalf("resume fresh session = %v, want session in use", err)
	}
	closeSession()
	_, _, closeNext, err := openResumedSession(paths[0], agent.Info{}, &cfg, mode)
	if err != nil {
		t.Fatal(err)
	}
	closeNext()
}

func TestResumeLocksBeforeReadingOrRepairing(t *testing.T) {
	isolateState(t)
	path := writeSession(t, "20261102T120000.000-2", t.TempDir(), "low", false, []openai.Message{
		{Role: openai.RoleUser, Text: "before"},
	})
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := lockSession(f); err != nil {
		t.Fatal(err)
	}
	// A malformed complete line would fail replay; a partial final line would
	// be truncated by repair. Neither may be inspected or changed by a rival.
	if _, err := f.WriteString("not json\n{\"seq\":"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{effort: "max"}
	mode := tool.NewMode(true)
	mode.SetReadOnly(true)
	if _, _, closeOther, err := openResumedSession(path, agent.Info{}, &cfg, mode); !errors.Is(err, errSessionInUse) {
		if closeOther != nil {
			closeOther()
		}
		t.Fatalf("resume = %v, want lock failure before replay", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("locked transcript changed: %v", err)
	}
	if cfg.effort != "max" || !mode.ReadOnly() {
		t.Fatalf("failed resume changed runtime state: effort=%s, readOnly=%v", cfg.effort, mode.ReadOnly())
	}
}

// This helper runs in a subprocess so the parent can check both cross-process
// exclusion and the operating system releasing a lock after an abrupt exit.
func TestSessionLockProcess(t *testing.T) {
	path := os.Getenv("TAU_TEST_LOCK_PATH")
	if path == "" {
		t.Skip("subprocess helper")
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := lockSession(f); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(os.Stdout, "locked\n"); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestSessionLockReleasedOnProcessExit(t *testing.T) {
	isolateState(t)
	path := writeSession(t, "20261102T120000.000-3", t.TempDir(), "high", false, []openai.Message{
		{Role: openai.RoleUser, Text: "hello"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSessionLockProcess$")
	child.Env = append(os.Environ(), "TAU_TEST_LOCK_PATH="+path)
	child.Stderr = os.Stderr
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("child readiness = %q, %v", line, err)
	}
	cfg := config{effort: "high"}
	mode := tool.NewMode(true)
	if _, _, closeOther, err := openResumedSession(path, agent.Info{}, &cfg, mode); !errors.Is(err, errSessionInUse) {
		if closeOther != nil {
			closeOther()
		}
		t.Fatalf("resume while child owns lock = %v", err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	_, _, closeNext, err := openResumedSession(path, agent.Info{}, &cfg, mode)
	if err != nil {
		t.Fatalf("resume after child exit: %v", err)
	}
	closeNext()
}
