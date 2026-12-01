package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/fsutil"
)

// writeSession creates one transcript in the configured state directory.
func writeSession(t *testing.T, sid, cwd string, lines ...string) string {
	t.Helper()

	path := filepath.Join(fsutil.SessionDir(), sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	header := fmt.Sprintf(`{"v":3,"model":"deepseek-flash","cwd":%q}`, cwd)
	content := strings.Join(append([]string{header}, lines...), "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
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
	writeSession(t, "20261028T120000.000-1", cwd,
		`{"role":"user","text":"earlier question"}`,
		`{"role":"assistant","text":"earlier answer"}`)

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

	// The turn is appended to the same transcript, with no second header and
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
	if n := strings.Count(string(data), `"v":3`); n != 1 {
		t.Fatalf("headers = %d, want the original one only:\n%s", n, data)
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatalf("last record: %v", err)
	}
	if last["role"] != "assistant" || last["text"] != "resumed" {
		t.Fatalf("last record = %v, want the new answer", last)
	}
}

// --continue passes over sessions recorded elsewhere and transcripts another
// version of tau wrote.
func TestContinueSkipsOtherDirectoriesAndVersions(t *testing.T) {
	var body string
	srv := sseServer(t, "ok", func(r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
	})
	cliEnv(t)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeSession(t, "20261028T120000.000-1", cwd, `{"role":"user","text":"wanted"}`)
	writeSession(t, "20261029T120000.000-2", "/elsewhere", `{"role":"user","text":"elsewhere"}`)
	old := filepath.Join(fsutil.SessionDir(), "20261030T120000.000-3.jsonl")
	if err := os.WriteFile(old, []byte(fmt.Sprintf(`{"v":2,"seq":1,"cwd":%q,"type":"meta"}`+"\n", cwd)), 0o600); err != nil {
		t.Fatal(err)
	}

	if code, _, stderr := once(t, "", "-c", "--base-url", srv.URL, "again"); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(body, "wanted") || strings.Contains(body, "elsewhere") {
		t.Fatalf("request = %s, want the session from this directory", body)
	}
}

func TestContinueWithoutASession(t *testing.T) {
	cliEnv(t)

	code, _, stderr := once(t, "", "--continue", "again")
	if code != 1 || !strings.Contains(stderr, "no session to continue") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
}

// A session open in another tau is not continued alongside it: the two would
// share its transcript and snapshots.
func TestContinueRefusesASessionInUse(t *testing.T) {
	cliEnv(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeSession(t, "20261028T120000.000-1", cwd, `{"role":"user","text":"earlier"}`)
	lock, err := lockSession(fsutil.SnapshotRoot(), "20261028T120000.000-1")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()

	code, stdout, stderr := once(t, "", "-c", "again")
	if code != 1 || !strings.Contains(stderr, "is open in another tau") || stdout != "" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q; want the session refused", code, stdout, stderr)
	}
}

// A session that ends cleanly takes its lock with it.
func TestSessionLockIsReleasedAtExit(t *testing.T) {
	srv := sseServer(t, "ok", nil)
	cliEnv(t)

	if code, _, stderr := once(t, "", "--base-url", srv.URL, "hi"); code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	locks, _ := filepath.Glob(filepath.Join(fsutil.SnapshotRoot(), "*"+lockSuffix))
	if len(locks) != 0 {
		t.Fatalf("locks left behind: %q", locks)
	}
}

// /resume offers this directory's sessions with a conversation, the most
// recently used first, and not the one running.
func TestResumableSessions(t *testing.T) {
	cliEnv(t)
	old := writeSession(t, "20261028T120000.000-1", "/work", `{"role":"user","text":"older"}`)
	writeSession(t, "20261029T120000.000-2", "/work", `{"role":"user","text":"newer"}`, `{"role":"assistant","text":"ok"}`)
	writeSession(t, "20261030T120000.000-3", "/work", `{"role":"user","text":"running"}`)
	writeSession(t, "20261031T120000.000-4", "/elsewhere", `{"role":"user","text":"elsewhere"}`)
	writeSession(t, "20261101T120000.000-5", "/work", `{"role":"user","text":"gone"}`, `{"type":"new"}`)
	// The older session was used last.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(old, future, future); err != nil {
		t.Fatal(err)
	}

	got, err := resumableSessions("/work", "20261030T120000.000-3")
	if err != nil {
		t.Fatal(err)
	}
	var firsts []string
	for _, s := range got {
		firsts = append(firsts, s.First)
	}
	if strings.Join(firsts, ",") != "older,newer" {
		t.Fatalf("sessions = %q, want older then newer", firsts)
	}
}

// Switching takes the new session's lock before it lets the old one go, and a
// session open elsewhere leaves the current one as it was.
func TestWorkspaceSwitch(t *testing.T) {
	cliEnv(t)
	cwd := t.TempDir()
	path := writeSession(t, "20261028T120000.000-1", cwd, `{"role":"user","text":"earlier"}`)
	cur, err := openWorkspace(agent.NewSession(filepath.Join(fsutil.SessionDir(), "20261029T120000.000-2.jsonl"), "m", cwd), nil, cwd, true, false)
	if err != nil {
		t.Fatal(err)
	}

	held, err := lockSession(fsutil.SnapshotRoot(), "20261028T120000.000-1")
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := agent.OpenSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openWorkspace(next, nil, cwd, true, false); !errors.Is(err, errSessionInUse) {
		t.Fatalf("err = %v, want the session refused while another tau holds it", err)
	}
	held.release()

	w, err := openWorkspace(next, nil, cwd, true, false)
	if err != nil {
		t.Fatal(err)
	}
	cur.close()
	defer w.close()
	if w.changes == nil || w.scratch != fsutil.ScratchDir("20261028T120000.000-1") {
		t.Fatalf("workspace = %+v, want the resumed session's scratch and changes", w)
	}
	if _, err := os.Stat(filepath.Join(fsutil.SnapshotRoot(), "20261029T120000.000-2"+lockSuffix)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old lock: %v, want it released", err)
	}
}

// --resume picks at the prompt, so it has nothing to do without one, and it
// does not combine with -c, which has already picked.
func TestResumeFlagIsRefused(t *testing.T) {
	cliEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--resume", "hi"}, "needs a terminal"},
		{[]string{"-c", "--resume", "hi"}, "pass one of them"},
		{[]string{"-r", "hi"}, "flag provided but not defined: -r"},
	} {
		code, stdout, stderr := once(t, "", tc.args...)
		if code != 1 || !strings.Contains(stderr, tc.want) || stdout != "" {
			t.Fatalf("%q: exit = %d, stdout = %q, stderr = %q; want %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
}
