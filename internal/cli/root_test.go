package cli

import (
	"bytes"
	"context"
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
	"github.com/xrzks/tau/internal/sandbox"
)

// runMain runs the command as main does: an error is printed as "error: …"
// and exits 1, and a cancelled context exits 130 without a word.
func runMain(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := New("test")
	cmd.Reader, cmd.Writer, cmd.ErrWriter = stdin, stdout, stderr
	err := cmd.Run(ctx, append([]string{"tau"}, args...))
	switch {
	case err == nil:
		return 0
	case ctx.Err() != nil:
		return 130
	default:
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
}

// once runs tau with stdin and stdout that are not terminals, which is the
// one-shot path.
func once(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runMain(context.Background(), args, strings.NewReader(stdin), &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// requestBody records the last chat request a server received.
func requestBody(t *testing.T, answer string) (url string, body func() string) {
	t.Helper()
	var last []byte
	srv := sseServer(t, answer, func(r *http.Request) { last, _ = io.ReadAll(r.Body) })

	return srv.URL, func() string { return string(last) }
}

func TestMainHelpDescribesTau(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")

	code, stdout, stderr := once(t, "", "-h")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	for _, want := range []string{
		"tau [flags] [question...]",
		"requires DEEPSEEK_API_KEY",
		"--continue, -c",
		"--resume ",
		"--no-tools",
		"--web ",
		"--draft string, -d string",
		"--reasoning-effort string, -e string",
		"default low",
		"--no-cwd",
		"scratch directory",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("usage missing %q:\n%s", want, stdout)
		}
	}
	for _, removed := range []string{"-p ", "--context-budget", "--compact-model", "--tmp", ", -r"} {
		if strings.Contains(stdout, removed) {
			t.Fatalf("usage still advertises %q:\n%s", removed, stdout)
		}
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestMainRequiresDeepSeekAPIKey(t *testing.T) {
	cliEnv(t)
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "not-a-deepseek-key")

	code, stdout, stderr := once(t, "", "hi")
	if code != 1 || stderr != "error: DEEPSEEK_API_KEY is not set\n" {
		t.Fatalf("exit = %d, stderr = %q; want the missing key error", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("unexpected stdout: %q", stdout)
	}
}

func TestMainAnswersAQuestionFromArguments(t *testing.T) {
	var gotAuth, gotModel, gotSystem string
	var gotMessages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	srv := sseServer(t, "ok", func(r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotModel = body.Model
		if len(body.Messages) > 0 {
			gotSystem = body.Messages[0].Content
			gotMessages = body.Messages[1:]
		}
	})
	cliEnv(t)
	t.Setenv("DEEPSEEK_API_KEY", "deepseek-test-key")

	code, stdout, stderr := once(t, "", "--base-url", srv.URL, "--model", "deepseek-custom", "what", "is", "tau?")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if stdout != "ok\n" {
		t.Fatalf("stdout = %q, want the answer", stdout)
	}
	if gotAuth != "Bearer deepseek-test-key" || gotModel != "deepseek-custom" {
		t.Fatalf("auth = %q, model = %q", gotAuth, gotModel)
	}
	if len(gotMessages) != 1 || gotMessages[0].Content != "what is tau?" {
		t.Fatalf("messages = %+v, want the question", gotMessages)
	}
	cwd, _ := os.Getwd()
	for _, want := range []string{"cwd: " + cwd + " (writable", "scratch: ", "quick questions"} {
		if !strings.Contains(gotSystem, want) {
			t.Fatalf("system prompt missing %q:\n%s", want, gotSystem)
		}
	}
}

// Piped input is attached to the question, or is the question when there are
// no words.
func TestMainAttachesPipedInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "with a question", stdin: "panic: boom\n", args: []string{"why?"}, want: "why?\n\n<stdin>\npanic: boom\n</stdin>"},
		{name: "input alone", stdin: "what is 2+2?\n", want: "what is 2+2?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, body := requestBody(t, "ok")
			cliEnv(t)

			code, stdout, stderr := once(t, tc.stdin, append([]string{"--base-url", url}, tc.args...)...)
			if code != 0 || stdout != "ok\n" {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			want, _ := json.Marshal(tc.want)
			if !strings.Contains(body(), string(want)) {
				t.Fatalf("request = %s, want the user message %s", body(), want)
			}
		})
	}
}

// Without a terminal there is no prompt to fall back to, so a missing question
// never reaches the provider.
func TestMainWithoutAQuestionNeedsATerminal(t *testing.T) {
	srv := sseServer(t, "ok", func(*http.Request) { t.Error("an empty question reached the provider") })
	state := cliEnv(t)

	code, stdout, stderr := once(t, "  \n", "--base-url", srv.URL)
	if code != 1 || !strings.Contains(stderr, "no question") || !strings.Contains(stderr, "(see tau --help)") {
		t.Fatalf("exit = %d, stderr = %q; want a usage error", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want nothing", stdout)
	}
	if sessions, _ := filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl")); len(sessions) != 0 {
		t.Fatalf("session files = %v, want none", sessions)
	}
}

// Under --no-cwd the launcher names the hidden directory: the model is not told
// it, the session still records it for -c, and relative paths land in scratch.
func TestMainHidesTheLaunchDirectory(t *testing.T) {
	url, body := requestBody(t, "ok")
	state := cliEnv(t)
	launch := t.TempDir()
	t.Setenv(sandbox.NoCwdEnv, launch)
	t.Chdir(t.TempDir())

	code, _, stderr := once(t, "", "--base-url", url, "hi")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(body(), launch) || !strings.Contains(body(), "cwd: (hidden") {
		t.Fatalf("request = %s, want the launch directory withheld", body())
	}
	sessions, _ := filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl"))
	if len(sessions) != 1 {
		t.Fatalf("sessions = %v, want one", sessions)
	}
	data, _ := os.ReadFile(sessions[0])
	if !strings.Contains(string(data), `"cwd":"`+launch+`"`) {
		t.Fatalf("session = %s, want the launch directory recorded", data)
	}
	cwd, _ := os.Getwd()
	want, _ := filepath.EvalSymlinks(filepath.Join(state, "tau", "scratch"))
	if !strings.HasPrefix(cwd, want) {
		t.Fatalf("cwd = %s, want a scratch directory under %s", cwd, want)
	}
}

func TestMainAnnouncesNoSandbox(t *testing.T) {
	srv := sseServer(t, "ok", nil)

	for _, tc := range []struct{ reason, want string }{
		{sandbox.DisabledReason, "read and write anywhere"},
		{sandbox.ForeignReason, "did not launch"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			cliEnv(t)
			t.Setenv(sandbox.NoSandboxEnv, tc.reason)

			code, _, stderr := once(t, "", "--base-url", srv.URL, "hi")
			if code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want a notice naming %q", stderr, tc.want)
			}
		})
	}
}

func TestInvalidReasoningEffortIsUsageError(t *testing.T) {
	cliEnv(t)

	code, _, stderr := once(t, "", "-e", "huge", "hi")
	if code != 1 || !strings.Contains(stderr, "low, high or max") || !strings.Contains(stderr, "(see tau --help)") {
		t.Fatalf("exit = %d, stderr = %q; want the accepted levels", code, stderr)
	}
}

func TestMainRejectsRemovedFlags(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	for _, args := range [][]string{{"-p", "hi"}, {"--context-budget", "1"}, {"--compact-model", "m"}} {
		code, stdout, stderr := once(t, "", args...)
		if code != 1 || !strings.Contains(stderr, "flag provided but not defined") || !strings.Contains(stderr, "(see tau --help)") {
			t.Fatalf("%q: exit = %d, stderr = %q", args, code, stderr)
		}
		// One diagnostic: urfave's banner, its help dump and main's copy of the
		// same error must not stack up as three ways of saying it.
		if got := strings.Count(stderr, "flag provided but not defined"); got != 1 {
			t.Fatalf("%q: stderr says it %d times, want once:\n%s", args, got, stderr)
		}
		if stdout != "" {
			t.Fatalf("%q: unexpected stdout: %q", args, stdout)
		}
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

func TestMainOutputFailure(t *testing.T) {
	srv := sseServer(t, "ok", nil)
	cliEnv(t)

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
			code := runMain(context.Background(), []string{"--base-url", srv.URL, "hi"}, strings.NewReader(""), stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "error: failed to write answer: "+writeErr.Error()) {
				t.Fatalf("stderr = %q, want the output error", stderr.String())
			}
		})
	}
}

func TestOnceSinkReturnsFirstOutputError(t *testing.T) {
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
			sink, finish := onceSink(stdout, io.Discard, false)
			sink(agent.Event{Kind: agent.EventText, Text: tc.text})
			if err := finish(); !errors.Is(err, writeErr) {
				t.Fatalf("finish() = %v, want %v", err, writeErr)
			}

			stdout.err = errors.New("later output error")
			sink(agent.Event{Kind: agent.EventText, Text: "more"})
			if err := finish(); !errors.Is(err, writeErr) {
				t.Fatalf("finish() after more output = %v, want the first error %v", err, writeErr)
			}
		})
	}
}

func TestWithInput(t *testing.T) {
	for _, tc := range []struct{ question, input, want string }{
		{"why?", "", "why?"},
		{"", "log", "log"},
		{"why?", "log", "why?\n\n<stdin>\nlog\n</stdin>"},
	} {
		if got := withInput(tc.question, tc.input); got != tc.want {
			t.Errorf("withInput(%q, %q) = %q, want %q", tc.question, tc.input, got, tc.want)
		}
	}
}

// Cancelling the context, as main does on an interrupt, a termination or a
// hang-up, stops a one-shot run quietly with 130.
func TestCancelledRunExitsQuietly(t *testing.T) {
	cliEnv(t)
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	srv := sseServer(t, "ok", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var stdout, stderr bytes.Buffer
	code := runMain(ctx, []string{"--base-url", srv.URL, "hi"}, strings.NewReader(""), &stdout, &stderr)
	if code != 130 {
		t.Fatalf("exit = %d, want 130; stderr = %q", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "error:") {
		t.Fatalf("stderr = %q, want no diagnostic for a cancelled run", stderr.String())
	}
}

func TestReadInputIsBounded(t *testing.T) {
	got, err := readInput(strings.NewReader(strings.Repeat("x", maxInputBytes+10)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "[tau: input cut at 1 MiB]") || len(got) > maxInputBytes+64 {
		t.Fatalf("input = %d bytes ending %q, want it cut with a note", len(got), got[len(got)-30:])
	}
}

// A one-shot question that starts with /name is sent as the command's
// template, with piped input as its arguments, and the user's skills reach the
// system prompt.
func TestOneShotExpandsACommand(t *testing.T) {
	cliEnv(t)
	home := os.Getenv("HOME")
	for path, body := range map[string]string{
		"commands/explain.md":     "Explain this: $ARGUMENTS",
		"skills/release/SKILL.md": "---\nname: release\ndescription: cut a release\n---\nTag it.\n",
	} {
		path = filepath.Join(home, ".agents", path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var system, question string
	srv := sseServer(t, "ok", func(r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		system, question = body.Messages[0].Content, body.Messages[1].Content
	})

	code, _, stderr := once(t, "the diff", "--base-url", srv.URL, "/explain")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if want := "Explain this: <stdin>\nthe diff\n</stdin>"; question != want {
		t.Fatalf("question = %q, want %q", question, want)
	}
	if !strings.Contains(system, "- release: cut a release\n  "+filepath.Join(home, ".agents", "skills", "release", "SKILL.md")) {
		t.Fatalf("system prompt = %q, want the skill listed", system)
	}
}

// --no-tools offers the model nothing to call, tells it so, and keeps the
// launch directory read-only.
func TestMainWithoutTools(t *testing.T) {
	url, body := requestBody(t, "ok")
	cliEnv(t)

	code, stdout, stderr := once(t, "code\n", "--base-url", url, "--no-tools", "edit", "this")
	if code != 0 || stdout != "ok\n" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	var req struct {
		Tools    []json.RawMessage `json:"tools"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body()), &req); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(req.Tools) != 0 {
		t.Fatalf("tools = %d offered, want none", len(req.Tools))
	}
	system := req.Messages[0].Content
	for _, want := range []string{"No tools", "(read-only)"} {
		if !strings.Contains(system, want) {
			t.Fatalf("system prompt missing %q:\n%s", want, system)
		}
	}
	if strings.Contains(system, "Editing:") {
		t.Fatalf("system prompt carries the editing rules:\n%s", system)
	}
}

// --web offers the model only search and fetch, tells it so, and keeps the
// launch directory read-only.
func TestMainWebOnly(t *testing.T) {
	url, body := requestBody(t, "go 1.27")
	cliEnv(t)

	code, stdout, stderr := once(t, "", "--base-url", url, "--web", "latest", "go")
	if code != 0 || stdout != "go 1.27\n" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	var req struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body()), &req); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	var names []string
	for _, tl := range req.Tools {
		names = append(names, tl.Function.Name)
	}
	if strings.Join(names, ",") != "search,fetch" {
		t.Fatalf("tools = %q, want search and fetch", names)
	}
	system := req.Messages[0].Content
	if !strings.Contains(system, "Your only tools are `search`") {
		t.Fatalf("system prompt does not describe the web tools:\n%s", system)
	}
	for _, absent := range []string{"cwd:", "scratch:", "bash", "Editing:", "Web only"} {
		if strings.Contains(system, absent) {
			t.Fatalf("system prompt carries %q:\n%s", absent, system)
		}
	}
}

// --draft fills the prompt, so it needs one, and leaves no question to send.
func TestDraftIsRefusedWithoutAPrompt(t *testing.T) {
	srv := sseServer(t, "ok", func(*http.Request) { t.Error("a draft reached the provider") })
	cliEnv(t)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--draft", "fix this"}, "needs a terminal"},
		{[]string{"-d", "fix this", "and", "send"}, "pass one of them"},
	} {
		code, stdout, stderr := once(t, "", append([]string{"--base-url", srv.URL}, tc.args...)...)
		if code != 1 || !strings.Contains(stderr, tc.want) || stdout != "" {
			t.Fatalf("%q: exit = %d, stdout = %q, stderr = %q; want %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
}
