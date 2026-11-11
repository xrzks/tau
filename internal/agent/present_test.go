package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// recorder is a sink that keeps the forms it receives, so one test can walk
// every kind a front end sees and every fact a transcript keeps.
type recorder struct {
	calls []string
	last  any
}

func (r *recorder) log(kind string, v any) {
	r.calls = append(r.calls, kind)
	r.last = v
}

func (r *recorder) Text(text string) { r.log("text", text) }

func (r *recorder) Call(c Call) {
	if c.Started {
		r.log("start", c.Part.Name+" "+c.Summary)

		return
	}
	r.log("end", c.Result)
	if c.IsError {
		r.calls = append(r.calls, "error")
	}
}

func (r *recorder) Notice(n Notice) {
	switch n.Kind {
	case NoticeRetry:
		r.log("retry", n.Text)
	case NoticeCompacted:
		r.log("compact", n.Compaction.Removed)
	default:
		r.log("notice", n.Text)
	}
}

func (r *recorder) Usage(*openai.Usage)      { r.log("usage", nil) }
func (r *recorder) Steer(text string)        { r.log("steer", text) }
func (r *recorder) Done(error)               { r.calls = append(r.calls, "done") }
func (r *recorder) Message(m openai.Message) { r.log("message", m.Text) }
func (r *recorder) New()                     { r.log("new", nil) }

func (r *recorder) Config(c SessionConfig) { r.log("config", c.Effort) }

func (r *recorder) Compacted(c Compaction) { r.log("compacted", c.Removed) }

func TestPresentRoutesEveryFrontEndKind(t *testing.T) {
	events := []Event{
		{Kind: EventText, Text: "hi"},
		{Kind: EventCall, Call: Call{Part: openai.CallPart{ID: "c1", Name: "bash"}, Summary: "go test", Started: true}},
		{Kind: EventCall, Call: Call{Part: openai.CallPart{ID: "c1", Name: "bash"}, Text: "ok\nexit code 1\n", IsError: true}},
		{Kind: EventUsage, Usage: &openai.Usage{Out: 3}},
		{Kind: EventNotice, Notice: Notice{Text: "truncated"}},
		{Kind: EventNotice, Notice: Notice{Kind: NoticeRetry, Text: "slow down"}},
		{Kind: EventNotice, Notice: Notice{Kind: NoticeCompacted, Compaction: Compaction{Removed: 4, Kept: 2}}},
		{Kind: EventSteer, Text: "also this"},
		{Kind: EventDone, Err: context.Canceled},
	}

	var r recorder
	for _, e := range events {
		e.Present(&r)
	}

	want := []string{"text", "start", "end", "error", "usage", "notice", "retry", "compact", "steer", "done"}
	if strings.Join(r.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", r.calls, want)
	}
}

// The transcript's own facts reach a recorder, and a front end never sees them.
func TestRecordRoutesEveryTranscriptFact(t *testing.T) {
	events := []Event{
		{Kind: EventMessage, Message: &openai.Message{Role: openai.RoleUser, Text: "hi"}},
		{Kind: EventConfig, Config: &SessionConfig{Effort: "max"}},
		{Kind: EventNotice, Notice: Notice{Kind: NoticeCompacted, Compaction: Compaction{Removed: 4, Kept: 2}}},
		{Kind: EventNew},
	}

	var r recorder
	for _, e := range events {
		e.Record(&r)
	}

	want := []string{"message", "config", "compacted", "new"}
	if strings.Join(r.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", r.calls, want)
	}
}

// A result's status and rows reach the sink already resolved, so a front end
// never summarises a result a second time.
func TestPresentResolvesTheCallResult(t *testing.T) {
	var r recorder
	call := openai.CallPart{ID: "c1", Name: "bash"}
	Event{Kind: EventCall, Call: Call{Part: call, Text: "boom\nexit code 1\n", IsError: true}}.Present(&r)

	res, ok := r.last.(tool.Result)
	if !ok {
		t.Fatalf("last = %T, want a tool.Result", r.last)
	}
	if res.Meta != "exit 1 · 1 line" {
		t.Fatalf("meta = %q, want the exit code and the line count", res.Meta)
	}
	if len(res.Preview) != 1 || res.Preview[0] != "boom" {
		t.Fatalf("preview = %v, want the output's tail", res.Preview)
	}
}

// An event without the payload it belongs to says nothing a consumer can draw.
func TestPresentSkipsIncompleteEvents(t *testing.T) {
	var r recorder
	Event{Kind: EventMessage}.Present(&r)
	Event{Kind: EventConfig}.Record(&r)
	Event{Kind: EventNotice, Notice: Notice{Text: "a plain note"}}.Record(&r)

	if len(r.calls) != 0 {
		t.Fatalf("calls = %v, want nothing drawn or recorded", r.calls)
	}
}
