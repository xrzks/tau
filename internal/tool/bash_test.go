package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBashNonzeroExit(t *testing.T) {
	out, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo out; exit 3"}`))
	if err == nil {
		t.Fatal("error = nil, want exit failure")
	}
	if !strings.Contains(out, "out") {
		t.Fatalf("output = %q, want stdout", out)
	}
	if !strings.HasSuffix(out, "exit code 3") {
		t.Fatalf("output = %q, want trailing exit code 3", out)
	}
}

func TestBashErrorOutput(t *testing.T) {
	out, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo boom >&2; exit 2"}`))
	if err == nil {
		t.Fatal("error = nil, want exit failure")
	}
	if !strings.Contains(out, "boom") {
		t.Fatalf("output = %q, want the stderr text", out)
	}
	if !strings.HasSuffix(out, "exit code 2") {
		t.Fatalf("output = %q, want trailing exit code 2", out)
	}
}

func TestTrimExitNote(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"boom\nexit code 1", "boom"},
		{"boom\nexit code -1", "boom"},
		{"exit code 2", ""},
		{"boom", "boom"},
		{"boom\nexit code nope", "boom\nexit code nope"},
	}

	for _, tt := range tests {
		if got := TrimExitNote(tt.in); got != tt.want {
			t.Errorf("TrimExitNote(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestBashTimeoutKillsProcessGroup(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "alive")
	command := "(sleep 1; echo alive > " + marker + ") & sleep 5"

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	started := time.Now()
	out, err := Bash{}.Run(ctx, []byte(`{"command":`+quote(command)+`}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want a deadline", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("call took %s, want the process group killed", elapsed)
	}
	if out != "" {
		t.Fatalf("output = %q, want nothing before the timeout", out)
	}

	// The background child would create the marker after one second if the
	// process group survived.
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("background child survived the process-group kill")
	}
}

func TestBashContextCancelDiscardsOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	out, err := Bash{}.Run(ctx, []byte(`{"command":"echo partial; sleep 5"}`))
	if err == nil {
		t.Fatal("error = nil, want cancellation")
	}
	if out != "" {
		t.Fatalf("output = %q, want it discarded on interrupt", out)
	}
}

func TestBashTimeoutOverrideClamps(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{`{"timeout_ms":1}`, time.Second},
		{`{"timeout_ms":600000}`, 10 * time.Minute},
		{`{"timeout_ms":10000000}`, 10 * time.Minute},
		{`{}`, 0},
	} {
		if got := (Bash{}).Timeout([]byte(tc.in)); got != tc.want {
			t.Errorf("Timeout(%s) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

// quote returns a JSON string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func TestWriteRequiresContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	for _, args := range []string{
		`{"path":"` + path + `"}`,
		`{"path":"` + path + `","content":null}`,
	} {
		if _, err := (Write{}).Run(context.Background(), []byte(args)); err == nil {
			t.Fatalf("Run(%s) succeeded, want a missing-content error", args)
		}
		if _, err := os.Stat(path); err == nil {
			t.Fatal("file was created by a malformed write")
		}
	}

	if _, err := (Write{}).Run(context.Background(), []byte(`{"path":"`+path+`","content":""}`)); err != nil {
		t.Fatalf("empty content should be valid: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("empty write: info=%v err=%v", info, err)
	}
}

func TestEditRequiresNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, args := range []string{
		`{"path":"` + path + `","old":"hello"}`,
		`{"path":"` + path + `","old":"hello","new":null}`,
	} {
		if _, err := (Edit{}).Run(context.Background(), []byte(args)); err == nil {
			t.Fatalf("Run(%s) succeeded, want a missing-new error", args)
		}
		data, _ := os.ReadFile(path)
		if string(data) != "hello\n" {
			t.Fatalf("file changed by malformed edit: %q", data)
		}
	}

	if _, err := (Edit{}).Run(context.Background(), []byte(`{"path":"`+path+`","old":"hello","new":""}`)); err != nil {
		t.Fatalf("empty new should be valid: %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "\n" {
		t.Fatalf("file = %q, want newline", data)
	}
}

func TestReadAndEditRejectNonRegularFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}

	for _, tc := range []struct {
		name string
		run  func(context.Context, json.RawMessage) (string, error)
		args string
	}{
		{"read", (Read{}).Run, `{"path":"` + path + `"}`},
		{"edit", (Edit{}).Run, `{"path":"` + path + `","old":"x","new":"y"}`},
	} {
		done := make(chan error, 1)
		go func() {
			_, err := tc.run(context.Background(), []byte(tc.args))
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s accepted a FIFO", tc.name)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s blocked on a FIFO", tc.name)
		}
	}
}

func TestBashOutputIsBounded(t *testing.T) {
	out, err := Bash{}.Run(context.Background(), []byte(`{"command":"yes x | head -c 8000000"}`))
	if err != nil {
		t.Fatalf("bash: %v", err)
	}
	if len(out) > maxBashBytes+128 {
		t.Fatalf("output = %d bytes, want it capped near %d", len(out), maxBashBytes)
	}
	if !strings.HasPrefix(out, "x\n") {
		t.Fatalf("bounded output does not start with the head: %q", out[:20])
	}
	if !strings.Contains(out, "more bytes of output dropped") {
		t.Fatal("bounded output does not say that the cap dropped bytes")
	}
}

func TestOutputBufferKeepsHeadAndCountsTheRest(t *testing.T) {
	b := &outputBuffer{}
	head := strings.Repeat("x\n", maxBashBytes/2)
	if _, err := b.Write([]byte(head)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}

	if got := b.text(); !strings.HasPrefix(got, head) {
		t.Fatalf("text lost the head: %d bytes", len(got))
	}
	if b.drop != 4 {
		t.Fatalf("drop = %d, want the 4 bytes past the cap", b.drop)
	}
	if got := b.text(); !strings.HasSuffix(got, "[tau: 4 more bytes of output dropped]\n") {
		t.Fatalf("text = %q, want it to report the dropped bytes", got[len(got)-40:])
	}
}

func TestBashDoesNotWaitForBackgroundChild(t *testing.T) {
	started := time.Now()
	out, err := Bash{}.Run(context.Background(), []byte(`{"command":"(sleep 5 &) ; echo started"}`))
	if err != nil {
		t.Fatalf("bash: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("Bash waited %s for a background child", elapsed)
	}
	if !strings.Contains(out, "started") {
		t.Fatalf("output = %q, want the echoed line", out)
	}
	if !strings.Contains(out, "background children") {
		t.Fatalf("output = %q, want a note about the background children", out)
	}
}
