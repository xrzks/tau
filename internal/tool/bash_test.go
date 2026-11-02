package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/core"
)

func TestBashNonzeroExit(t *testing.T) {
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo out; exit 3"}`))
	out := res.Text

	var exit *ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("error = %v, want an ExitError", err)
	}
	if exit.Code != 3 {
		t.Fatalf("code = %d, want 3", exit.Code)
	}
	if got, want := out, "out\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestBashErrorOutput(t *testing.T) {
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"echo boom >&2; exit 2"}`))
	out := res.Text

	var exit *ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("error = %v, want an ExitError", err)
	}
	if exit.Code != 2 {
		t.Fatalf("code = %d, want 2", exit.Code)
	}
	if got, want := out, "boom\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestBashTimeoutKillsProcessGroup(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "alive")
	command := "(sleep 1; echo alive > " + marker + ") & sleep 5"

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	started := time.Now()
	res, err := Bash{}.Run(ctx, []byte(`{"command":`+quote(command)+`}`))
	out := res.Text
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

	res, err := Bash{}.Run(ctx, []byte(`{"command":"echo partial; sleep 5"}`))
	out := res.Text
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
		if got := (Bash{}).Meta([]byte(tc.in)).Timeout; got != tc.want {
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
		`{"path":"` + path + `","edits":[{"old":"hello"}]}`,
		`{"path":"` + path + `","edits":[{"old":"hello","new":null}]}`,
	} {
		if _, err := (Edit{}).Run(context.Background(), []byte(args)); err == nil {
			t.Fatalf("Run(%s) succeeded, want a missing-new error", args)
		}
		data, _ := os.ReadFile(path)
		if string(data) != "hello\n" {
			t.Fatalf("file changed by malformed edit: %q", data)
		}
	}

	if _, err := (Edit{}).Run(context.Background(), []byte(`{"path":"`+path+`","edits":[{"old":"hello","new":""}]}`)); err != nil {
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
		run  func(context.Context, json.RawMessage) (core.ToolOutput, error)
		args string
	}{
		{"read", (Read{}).Run, `{"path":"` + path + `"}`},
		{"edit", (Edit{}).Run, `{"path":"` + path + `","edits":[{"old":"x","new":"y"}]}`},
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
	// The flood comes first and the failure last, because the tail is the part
	// worth keeping: the cap has to hold on to it.
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"yes x | head -c 8000000; echo boom >&2; exit 1"}`))
	out := res.Text

	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 1 {
		t.Fatalf("error = %v, want an exit code of 1", err)
	}
	if len(out) > maxBashBytes+128 {
		t.Fatalf("output = %d bytes, want it capped near %d", len(out), maxBashBytes)
	}
	if !strings.HasPrefix(out, "x\n") {
		t.Fatalf("bounded output does not start with the head: %q", out[:20])
	}
	if !strings.Contains(out, "bytes elided") {
		t.Fatal("bounded output does not say that the cap elided bytes")
	}
	if !strings.HasSuffix(out, "boom\n") {
		t.Fatalf("output = %q, want it to end with the failure", out[len(out)-40:])
	}

	// The failure is what the reader sees unasked.
	if got := strings.Join(Summarise("bash", out, true).Preview, "\n"); !strings.Contains(got, "boom") {
		t.Fatalf("preview = %q, want the failure in it", got)
	}
}

func TestOutputBufferIsWholeUnderTheCap(t *testing.T) {
	b := &outputBuffer{}
	var want strings.Builder
	for i := range 5000 {
		line := fmt.Sprintf("line %d\n", i)
		want.WriteString(line)
		if _, err := b.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	if got := b.text(); got != want.String() {
		t.Fatalf("text = %d bytes, want the whole %d", len(got), want.Len())
	}
}

func TestOutputBufferKeepsHeadAndElidesTheMiddle(t *testing.T) {
	b := &outputBuffer{}
	head := strings.Repeat("x\n", bashHeadBytes/2)
	if _, err := b.Write([]byte(head)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}

	got := b.text()
	if !strings.HasPrefix(got, head) {
		t.Fatalf("text lost the head: %d bytes", len(got))
	}
	if !strings.HasSuffix(got, "tail\n") {
		t.Fatalf("text = %q, want it to end with the tail", got[len(got)-40:])
	}
	if b.total != len(head)+4 {
		t.Fatalf("total = %d, want the bytes written", b.total)
	}
	if strings.Contains(got, "[tau:") {
		t.Fatalf("text elided bytes under the cap: %q", got[len(got)-40:])
	}
}

func TestOutputBufferTailWraps(t *testing.T) {
	b := &outputBuffer{}
	// Enough noise to fill the head and wrap the ring several times over.
	noise := []byte("noise\n")
	for range maxBashBytes/len(noise) + 1024 {
		if _, err := b.Write(noise); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Write([]byte("boom\n")); err != nil {
		t.Fatal(err)
	}

	got := b.text()
	if !strings.HasSuffix(got, "boom\n") {
		t.Fatalf("text = %q, want it to end with the last line", got[len(got)-40:])
	}
	if !strings.HasPrefix(got, "noise\n") {
		t.Fatalf("text = %q, want it to start with the head", got[:20])
	}
	if n := strings.Count(got, "[tau: "); n != 1 {
		t.Fatalf("markers = %d, want exactly one", n)
	}
	if len(got) > maxBashBytes+128 {
		t.Fatalf("text = %d bytes, want it capped near %d", len(got), maxBashBytes)
	}
}

func TestBashDoesNotWaitForBackgroundChild(t *testing.T) {
	started := time.Now()
	res, err := Bash{}.Run(context.Background(), []byte(`{"command":"(sleep 5 &) ; echo started"}`))
	out := res.Text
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
