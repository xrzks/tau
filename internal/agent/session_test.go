package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

func TestSessionWritesOneJSONObjectPerMessage(t *testing.T) {
	var buf bytes.Buffer
	s := NewSession(&buf)

	msgs := []core.Message{
		{Role: core.RoleUser, Text: "hi\nthere"},
		{Role: core.RoleAssistant, Text: "working", Calls: []core.CallPart{
			{ID: "c1", Name: "echo", Args: json.RawMessage(`{"x":"hi"}`)},
		}},
		{Role: core.RoleTool, Results: []core.ResultPart{{CallID: "c1", Content: "hi"}}},
		{Role: core.RoleAssistant, Text: "done"},
	}
	for _, m := range msgs {
		if err := s.Record(m); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(msgs) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(lines), len(msgs), buf.String())
	}

	var got []map[string]any
	for i, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d is not JSON: %v (%q)", i, err, line)
		}
		got = append(got, m)
	}

	if got[0]["role"] != "user" || got[0]["text"] != "hi\nthere" {
		t.Fatalf("user record = %v", got[0])
	}
	calls, ok := got[1]["calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant record calls = %v", got[1]["calls"])
	}
	call := calls[0].(map[string]any)
	args, ok := call["args"].(map[string]any)
	if call["id"] != "c1" || call["name"] != "echo" || !ok || args["x"] != "hi" {
		t.Fatalf("call record = %v", call)
	}
	results, ok := got[2]["results"].([]any)
	if !ok || len(results) != 1 {
		t.Fatalf("tool record results = %v", got[2]["results"])
	}
	if result := results[0].(map[string]any); result["call_id"] != "c1" || result["content"] != "hi" {
		t.Fatalf("result record = %v", result)
	}
	// Empty fields are omitted rather than written as zero values.
	for _, key := range []string{"calls", "results"} {
		if _, present := got[3][key]; present {
			t.Fatalf("assistant record has an empty %q field", key)
		}
	}
}

func TestRunRecordsEveryTranscriptMessage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []core.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}}},
		{chunks: []core.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	var buf bytes.Buffer
	a.cfg.Session = NewSession(&buf)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The transcript and the session log must agree message for message.
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(a.messages) {
		t.Fatalf("session has %d records, transcript has %d messages", len(lines), len(a.messages))
	}
	for i, line := range lines {
		var rec record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
		if rec.Role != a.messages[i].Role || rec.Text != a.messages[i].Text {
			t.Fatalf("record %d = %+v, want role %q text %q", i, rec, a.messages[i].Role, a.messages[i].Text)
		}
	}
}
