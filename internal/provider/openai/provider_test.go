package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/core"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	return newTestClientConfig(t, Config{}, handler)
}

func newTestClientConfig(t *testing.T, cfg Config, handler http.HandlerFunc) *Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg.APIKey, cfg.BaseURL = "test", srv.URL

	return New(cfg)
}

func writeSSE(t *testing.T, w http.ResponseWriter, payload string) {
	t.Helper()
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func textFrame(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": text}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func callFrame(t *testing.T, index int, id, name, args string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"delta": map[string]any{
				"tool_calls": []any{map[string]any{
					"index": index,
					"id":    id,
					"type":  "function",
					"function": map[string]any{
						"name":      name,
						"arguments": args,
					},
				}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func finishFrame(t *testing.T, reason string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": reason}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func collect(t *testing.T, stream core.Stream) (string, []*core.CallPart, *core.Usage) {
	t.Helper()
	text, calls, usage, err := collectResult(t, stream)
	if err != io.EOF {
		t.Fatalf("Recv: %v", err)
	}
	return text, calls, usage
}

// collectResult preserves both emitted chunks and the terminal error.
func collectResult(t *testing.T, stream core.Stream) (string, []*core.CallPart, *core.Usage, error) {
	t.Helper()
	defer func() { _ = stream.Close() }()

	var (
		text  strings.Builder
		calls []*core.CallPart
		usage *core.Usage
	)
	for {
		chunk, err := stream.Recv()
		if err != nil {
			return text.String(), calls, usage, err
		}
		text.WriteString(chunk.Text)
		if chunk.Call != nil {
			calls = append(calls, chunk.Call)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
}

// collectNotices also returns the harness-facing notices a stream emits.
func collectNotices(t *testing.T, stream core.Stream) (string, []*core.CallPart, []string, error) {
	t.Helper()
	defer func() { _ = stream.Close() }()

	var (
		text    strings.Builder
		calls   []*core.CallPart
		notices []string
	)
	for {
		chunk, err := stream.Recv()
		if err != nil {
			return text.String(), calls, notices, err
		}
		text.WriteString(chunk.Text)
		if chunk.Call != nil {
			calls = append(calls, chunk.Call)
		}
		if chunk.Notice != "" {
			notices = append(notices, chunk.Notice)
		}
	}
}

func start(t *testing.T, c *Client) core.Stream {
	t.Helper()
	stream, err := c.Stream(context.Background(), core.Request{
		Model:    "test",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	return stream
}

func TestSSESplitUTF8AndCRLF(t *testing.T) {
	frame := "data: " + textFrame(t, "héllo") + "\r\n\r\n"
	runeStart := bytes.Index([]byte(frame), []byte("é"))
	split := runeStart + 1 // middle of the two-byte rune

	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": keep-alive\r\n\r\n")
		_, _ = io.WriteString(w, frame[:split])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = io.WriteString(w, frame[split:])
		writeSSE(t, w, finishFrame(t, "stop"))
		writeSSE(t, w, "[DONE]")
	})

	text, calls, _ := collect(t, start(t, c))
	if text != "héllo" {
		t.Fatalf("text = %q, want héllo", text)
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %d, want 0", len(calls))
	}
}

func TestSSEInterleavedParallelCalls(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, callFrame(t, 0, "c0", "read", `{"pa`))
		writeSSE(t, w, callFrame(t, 1, "c1", "bash", `{"com`))
		writeSSE(t, w, callFrame(t, 0, "", "", `th":"a"}`))
		writeSSE(t, w, callFrame(t, 1, "", "", `mand":"ls"}`))
		writeSSE(t, w, finishFrame(t, "tool_calls"))
		writeSSE(t, w, `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":3}}}`)
		writeSSE(t, w, "[DONE]")
	})

	text, calls, usage := collect(t, start(t, c))
	if text != "" {
		t.Fatalf("text = %q, want empty", text)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if calls[0].ID != "c0" || calls[0].Name != "read" || string(calls[0].Args) != `{"path":"a"}` {
		t.Fatalf("call 0 = %+v", calls[0])
	}
	if calls[1].ID != "c1" || calls[1].Name != "bash" || string(calls[1].Args) != `{"command":"ls"}` {
		t.Fatalf("call 1 = %+v", calls[1])
	}
	if usage == nil || usage.In != 11 || usage.Out != 7 || usage.CacheRead != 3 {
		t.Fatalf("usage = %+v, want 11/7 cache 3", usage)
	}
}

func TestSSELengthIsTruncatedSuccessWithCalls(t *testing.T) {
	for _, done := range []bool{false, true} {
		t.Run(fmt.Sprintf("done=%t", done), func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				writeSSE(t, w, textFrame(t, "partial"))
				writeSSE(t, w, callFrame(t, 0, "c0", "read", `{"path":"x"}`))
				writeSSE(t, w, finishFrame(t, "length"))
				if done {
					writeSSE(t, w, "[DONE]")
				}
			})
			text, calls, notices, err := collectNotices(t, start(t, c))
			if err != io.EOF {
				t.Fatalf("error = %v, want io.EOF", err)
			}
			if text != "partial" || len(calls) != 1 || string(calls[0].Args) != `{"path":"x"}` {
				t.Fatalf("text = %q, calls = %+v; want partial text and the complete call", text, calls)
			}
			if len(notices) != 1 || !strings.Contains(notices[0], "truncated") {
				t.Fatalf("notices = %q, want one truncation notice", notices)
			}
		})
	}
}

func TestSSEInsufficientSystemResourceIsTransient(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, finishFrame(t, "insufficient_system_resource"))
		writeSSE(t, w, "[DONE]")
	})
	_, _, _, err := collectResult(t, start(t, c))
	var transient *core.TransientError
	if !errors.As(err, &transient) || !strings.Contains(err.Error(), "insufficient system resource") {
		t.Fatalf("error = %v, want a transient insufficient system resource error", err)
	}
}

func TestSSEContentFilterIsTerminal(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, finishFrame(t, "content_filter"))
		writeSSE(t, w, "[DONE]")
	})
	_, _, _, err := collectResult(t, start(t, c))
	var transient *core.TransientError
	if err == nil || errors.As(err, &transient) || !strings.Contains(err.Error(), "content filter") {
		t.Fatalf("error = %v, want a terminal content filter error", err)
	}
}

func TestSSEUnsuccessfulFinishReasons(t *testing.T) {
	for _, reason := range []string{"content_filter", "insufficient_system_resource", "unknown"} {
		for _, args := range []string{`{"path":`, `{"path":"x"}`} {
			for _, done := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/args=%s/done=%t", reason, args, done), func(t *testing.T) {
					c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
						writeSSE(t, w, callFrame(t, 0, "c0", "read", args))
						writeSSE(t, w, finishFrame(t, reason))
						if done {
							writeSSE(t, w, "[DONE]")
						}
					})
					_, calls, _, err := collectResult(t, start(t, c))
					if err == nil || err == io.EOF {
						t.Fatalf("error = %v, want failed completion", err)
					}
					if len(calls) != 0 {
						t.Fatalf("calls = %+v, want none", calls)
					}
				})
			}
		}
	}
}

func TestSSEPreservesCallIDs(t *testing.T) {
	for _, terminal := range []string{"[DONE]", finishFrame(t, "tool_calls")} {
		t.Run(terminal, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				writeSSE(t, w, callFrame(t, 4, "", "read", `{"path":"x"}`))
				writeSSE(t, w, callFrame(t, 2, "duplicate", "read", `{"path":"y"}`))
				writeSSE(t, w, callFrame(t, 7, "duplicate", "read", `{"path":"z"}`))
				writeSSE(t, w, terminal)
			})

			_, calls, _ := collect(t, start(t, c))
			wantIDs := []string{"", "duplicate", "duplicate"}
			if len(calls) != len(wantIDs) {
				t.Fatalf("calls = %+v, want %d calls", calls, len(wantIDs))
			}
			for i, want := range wantIDs {
				if calls[i].ID != want {
					t.Errorf("call %d ID = %q, want %q", i, calls[i].ID, want)
				}
			}
		})
	}
}

func TestSSESuccessfulFinishWithoutDone(t *testing.T) {
	for _, reason := range []string{"stop", "tool_calls", "function_call"} {
		for _, args := range []string{`{"path":"x"}`, ""} {
			t.Run(reason+"/args="+args, func(t *testing.T) {
				c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					writeSSE(t, w, textFrame(t, "ok"))
					writeSSE(t, w, callFrame(t, 0, "c0", "read", args))
					writeSSE(t, w, finishFrame(t, reason))
					writeSSE(t, w, `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
				})

				text, calls, usage := collect(t, start(t, c))
				if text != "ok" {
					t.Fatalf("text = %q, want ok", text)
				}
				wantArgs := args
				if wantArgs == "" {
					wantArgs = "{}"
				}
				if len(calls) != 1 || calls[0].ID != "c0" || calls[0].Name != "read" || string(calls[0].Args) != wantArgs {
					t.Fatalf("calls = %+v, want read(%s)", calls, wantArgs)
				}
				if usage == nil || usage.In != 11 || usage.Out != 7 {
					t.Fatalf("usage = %+v, want 11/7 after finish", usage)
				}
			})
		}
	}
}

func TestSSEDoneOnly(t *testing.T) {
	for _, args := range []string{`{"path":"x"}`, ""} {
		t.Run("args="+args, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				writeSSE(t, w, callFrame(t, 0, "c0", "read", args))
				writeSSE(t, w, "[DONE]")
			})
			_, calls, _ := collect(t, start(t, c))
			wantArgs := args
			if wantArgs == "" {
				wantArgs = "{}"
			}
			if len(calls) != 1 || string(calls[0].Args) != wantArgs {
				t.Fatalf("calls = %+v, want arguments %s", calls, wantArgs)
			}
		})
	}
	t.Run("no chunks", func(t *testing.T) {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			writeSSE(t, w, "[DONE]")
		})
		text, calls, usage := collect(t, start(t, c))
		if text != "" || len(calls) != 0 || usage != nil {
			t.Fatalf("text = %q, calls = %+v, usage = %+v; want empty result", text, calls, usage)
		}
	})
}

func TestSSEDoneWithTrailingSpace(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, textFrame(t, "ok"))
		writeSSE(t, w, "[DONE] ")
	})

	text, calls, _ := collect(t, start(t, c))
	if text != "ok" {
		t.Fatalf("text = %q, want ok", text)
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %d, want 0", len(calls))
	}
}

func TestSSEEOFWithoutTerminalSignal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame string
		text  string
	}{
		{name: "empty body"},
		{name: "partial text", frame: textFrame(t, "partial"), text: "partial"},
		{name: "partial tool arguments", frame: callFrame(t, 0, "c0", "read", `{"path":`)},
		{name: "valid tool arguments", frame: callFrame(t, 0, "c0", "read", `{"path":"x"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.frame != "" {
					writeSSE(t, w, tc.frame)
				}
			})
			text, calls, usage, err := collectResult(t, start(t, c))
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
			}
			if text != tc.text || len(calls) != 0 || usage != nil {
				t.Fatalf("text = %q, calls = %+v, usage = %+v; want text %q and no calls/usage", text, calls, usage, tc.text)
			}
		})
	}
}

func TestSSEInvalidArgumentsRejectAllCalls(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"truncated", `{"path":`},
		{"malformed", `{"path":oops}`},
		{"array", `[]`},
		{"null", `null`},
		{"string", `"path"`},
		{"number", `42`},
		{"boolean", `true`},
		{"trailing JSON", `{} {}`},
		{"trailing garbage", `{} trailing`},
	} {
		for _, terminal := range []string{"[DONE]", "stop", "tool_calls", "function_call"} {
			t.Run(tc.name+"/"+terminal, func(t *testing.T) {
				c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
					// A valid earlier call must not escape if a later call fails validation.
					writeSSE(t, w, callFrame(t, 0, "c0", "read", `{"path":"x"}`))
					writeSSE(t, w, callFrame(t, 4, "", "read", tc.args))
					if terminal == "[DONE]" {
						writeSSE(t, w, terminal)
					} else {
						writeSSE(t, w, finishFrame(t, terminal))
					}
				})
				_, calls, _, err := collectResult(t, start(t, c))
				const wantErr = "provider: invalid arguments for tool call index 4 (read): expected a JSON object"
				if err == nil || err.Error() != wantErr {
					t.Fatalf("error = %v, want %q", err, wantErr)
				}
				if len(calls) != 0 {
					t.Fatalf("calls = %+v, want none", calls)
				}
			})
		}
	}
}

func TestContextLength400(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"maximum context length is 8192 tokens"}}`)
	})

	stream, err := c.Stream(context.Background(), core.Request{Model: "test"})
	if stream != nil {
		t.Fatal("stream is non-nil on a provider error")
	}
	var pe *ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("error = %v, want *ProviderError", err)
	}
	if pe.Status != 400 || !strings.Contains(pe.Body, "context length") {
		t.Fatalf("provider error = %+v", pe)
	}
}

func TestRequestWireFormat(t *testing.T) {
	reqCh := make(chan map[string]any, 1)
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test" {
			t.Errorf("authorization = %q", auth)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		reqCh <- body
		writeSSE(t, w, textFrame(t, "done"))
		writeSSE(t, w, "[DONE]")
	})

	stream, err := c.Stream(context.Background(), core.Request{
		Model:  "test-model",
		System: "sys",
		Messages: []core.Message{
			{Role: core.RoleUser, Text: "hi"},
			{Role: core.RoleAssistant, Text: "calling", Calls: []core.CallPart{
				{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"x"}`)},
			}},
			{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "ok"}}},
		},
		Tools:           []core.Schema{{Name: "read", Description: "read a file", Params: json.RawMessage(`{"type":"object"}`)}},
		ReasoningEffort: "max",
	})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, stream)
	got := <-reqCh

	if got["model"] != "test-model" || got["stream"] != true {
		t.Fatalf("request = %#v", got)
	}
	opts, _ := got["stream_options"].(map[string]any)
	if opts["include_usage"] != true {
		t.Fatalf("stream_options = %#v", got["stream_options"])
	}
	if got["max_tokens"] != nil {
		t.Fatalf("max_tokens = %#v, want it omitted", got["max_tokens"])
	}
	if got["reasoning_effort"] != "max" {
		t.Fatalf("reasoning_effort = %#v, want max", got["reasoning_effort"])
	}

	msgs, _ := got["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("messages = %d, want 4", len(msgs))
	}
	if msg := msgs[0].(map[string]any); msg["role"] != "system" || msg["content"] != "sys" {
		t.Fatalf("system message = %#v", msg)
	}
	assistant := msgs[2].(map[string]any)
	if assistant["content"] != "calling" {
		t.Fatalf("assistant = %#v", assistant)
	}
	calls, _ := assistant["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("tool_calls = %#v", assistant["tool_calls"])
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "read" || fn["arguments"] != `{"path":"x"}` {
		t.Fatalf("function = %#v", fn)
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "c1" || toolMsg["content"] != "ok" {
		t.Fatalf("tool message = %#v", toolMsg)
	}

	tools, _ := got["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %#v", got["tools"])
	}
	tool := tools[0].(map[string]any)["function"].(map[string]any)
	if _, exists := tool["arguments"]; exists {
		t.Fatalf("tool schema leaked an arguments key: %#v", tool)
	}
	if tool["name"] != "read" || tool["description"] != "read a file" {
		t.Fatalf("tool schema = %#v", tool)
	}
}

func TestSystemMessageMidTranscript(t *testing.T) {
	note := "Read-only mode is now on."
	out, err := newWireRequest(core.Request{Messages: []core.Message{
		{Role: core.RoleUser, Text: "hi"},
		{Role: core.RoleSystem, Text: note},
		{Role: core.RoleUser, Text: "plan"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	if len(out.Messages) != 3 {
		t.Fatalf("messages = %+v, want three", out.Messages)
	}
	got := out.Messages[1]
	if got.Role != "system" || got.Content != note {
		t.Fatalf("mid-transcript system message = %+v", got)
	}
}

func TestEmptyReasoningEffortIsOmitted(t *testing.T) {
	req, err := newWireRequest(core.Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "reasoning_effort") {
		t.Fatalf("request = %s, want reasoning_effort omitted", body)
	}
}

func TestSSEErrorEventIsFatal(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(t, w, `{"error":{"message":"boom","type":"server_error"}}`)
		writeSSE(t, w, "[DONE]")
	})

	stream := start(t, c)
	_, err := stream.Recv()
	if err == nil {
		t.Fatal("error = nil, want stream error")
	}
	if !strings.Contains(err.Error(), "server_error") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error = %v", err)
	}
}

func TestDefaultBaseURLIsDeepSeek(t *testing.T) {
	c := New(Config{APIKey: "test"})
	if c.baseURL != "https://api.deepseek.com" {
		t.Fatalf("baseURL = %q", c.baseURL)
	}
	if got := c.baseURL + "/chat/completions"; got != "https://api.deepseek.com/chat/completions" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestDefaultHTTPClientBoundsWaits(t *testing.T) {
	c := New(Config{APIKey: "test"})

	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T, want *http.Transport", c.http.Transport)
	}
	if tr.DialContext == nil {
		t.Fatal("DialContext is nil, want a bounded dialer")
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("TLS = %s, header = %s; want both bounded", tr.TLSHandshakeTimeout, tr.ResponseHeaderTimeout)
	}
	if c.idleTimeout != defaultIdleTimeout {
		t.Fatalf("idleTimeout = %s, want %s", c.idleTimeout, defaultIdleTimeout)
	}
}

func TestSuppliedHTTPClientIsLeftAlone(t *testing.T) {
	hc := &http.Client{Timeout: time.Second}
	c := New(Config{APIKey: "test", HTTPClient: hc})
	if c.http != hc {
		t.Fatal("client did not use the supplied HTTPClient")
	}
	if c.idleTimeout != defaultIdleTimeout {
		t.Fatalf("idleTimeout = %s, want the default to still apply", c.idleTimeout)
	}
}

func TestNegativeIdleTimeoutDisablesWatchdog(t *testing.T) {
	c := New(Config{APIKey: "test", IdleTimeout: -1})
	if c.idleTimeout != 0 {
		t.Fatalf("idleTimeout = %s, want 0", c.idleTimeout)
	}
}

func TestStreamIdleTimeoutFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSSE(t, w, textFrame(t, "hi"))
		// Go quiet without closing the body.
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	c := New(Config{APIKey: "test", BaseURL: srv.URL, IdleTimeout: 100 * time.Millisecond})
	stream := start(t, c)
	defer func() { _ = stream.Close() }()

	chunk, err := stream.Recv()
	if err != nil {
		t.Fatalf("first Recv: %v", err)
	}
	if chunk.Text != "hi" {
		t.Fatalf("text = %q, want %q", chunk.Text, "hi")
	}

	began := time.Now()
	_, err = stream.Recv()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "stream idle") {
		t.Fatalf("error = %v, want it to name the idle stream", err)
	}
	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Fatalf("Recv took %s, want the idle timeout to fire", elapsed)
	}
}

func TestErrorBodyReadIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	c := New(Config{APIKey: "test", BaseURL: srv.URL, IdleTimeout: 100 * time.Millisecond})
	began := time.Now()
	_, err := c.Stream(context.Background(), core.Request{Model: "test"})
	if err == nil {
		t.Fatal("error = nil, want a provider error")
	}
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != http.StatusBadGateway {
		t.Fatalf("error = %v, want *ProviderError with status 502", err)
	}
	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Fatalf("Stream took %s, want the error body read to be bounded", elapsed)
	}
}
