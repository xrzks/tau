package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// editServer answers the first request with one tool call and every later one
// with text, which is a turn that stages an edit and then says so.
func editServer(t *testing.T, name string, args map[string]any) *httptest.Server {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			delta := map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_1",
				"function": map[string]any{"name": name, "arguments": string(encoded)},
			}}}
			frame, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": "tool_calls"}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", frame)
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	return srv
}

// project is a launch directory holding one file, which the test runs in.
func project(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	return dir
}

func TestOnceEditPrintsPatch(t *testing.T) {
	cliEnv(t)
	dir := project(t, "f.txt", "hello world\n")
	srv := editServer(t, "edit", map[string]any{"path": "f.txt", "old": "world", "new": "tau"})

	code, stdout, stderr := once(t, "", "--base-url", srv.URL, "rename world to tau")
	if code != 0 {
		t.Fatalf("exit = %d; stderr = %q", code, stderr)
	}
	for _, want := range []string{"done\n", "diff --git a/f.txt b/f.txt", "-hello world", "+hello tau"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(data) != "hello world\n" {
		t.Fatalf("file = %q; a patch must not be applied", data)
	}
}

func TestOnceEditAppliesWithYes(t *testing.T) {
	cliEnv(t)
	dir := project(t, "f.txt", "hello world\n")
	srv := editServer(t, "edit", map[string]any{"path": "f.txt", "old": "world", "new": "tau"})

	code, stdout, stderr := once(t, "", "--base-url", srv.URL, "--yes", "rename world to tau")
	if code != 0 {
		t.Fatalf("exit = %d; stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "diff --git") {
		t.Fatalf("stdout carries a patch under --yes:\n%s", stdout)
	}
	if !strings.Contains(stderr, "applied M f.txt") {
		t.Fatalf("stderr = %q, want the applied file named", stderr)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(data) != "hello tau\n" {
		t.Fatalf("file = %q", data)
	}
}

func TestOnceReadOnlyWithholdsEditing(t *testing.T) {
	cliEnv(t)
	dir := project(t, "f.txt", "hello world\n")
	srv := editServer(t, "edit", map[string]any{"path": "f.txt", "old": "world", "new": "tau"})

	code, stdout, stderr := once(t, "", "--base-url", srv.URL, "-ro", "--yes", "rename world to tau")
	if code != 0 {
		t.Fatalf("exit = %d; stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "diff --git") {
		t.Fatalf("a read-only run produced a patch:\n%s", stdout)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(data) != "hello world\n" {
		t.Fatalf("file = %q", data)
	}
}
