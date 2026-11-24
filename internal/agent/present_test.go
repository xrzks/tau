package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
)

// recorder is a sink that keeps the kinds it receives.
type recorder struct{ calls []string }

func (r *recorder) Text(string) { r.calls = append(r.calls, "text") }

func (r *recorder) Call(c Call) {
	if c.Started {
		r.calls = append(r.calls, "start")

		return
	}
	r.calls = append(r.calls, "end")
}

func (r *recorder) Notice(n Notice) {
	if n.Kind == NoticeRetry {
		r.calls = append(r.calls, "retry")

		return
	}
	r.calls = append(r.calls, "notice")
}

func (r *recorder) Usage(openai.Usage) { r.calls = append(r.calls, "usage") }

func (r *recorder) Steer(string) { r.calls = append(r.calls, "steer") }

func (r *recorder) Done(error) { r.calls = append(r.calls, "done") }

func TestPresentRoutesEveryKind(t *testing.T) {
	events := []Event{
		{Kind: EventText, Text: "hi"},
		{Kind: EventCall, Call: Call{Part: openai.CallPart{ID: "c1", Name: "bash"}, Summary: "go test", Started: true}},
		{Kind: EventCall, Call: Call{Part: openai.CallPart{ID: "c1", Name: "bash"}}},
		{Kind: EventNotice, Notice: Notice{Text: "truncated"}},
		{Kind: EventNotice, Notice: Notice{Kind: NoticeRetry, Text: "slow down"}},
		{Kind: EventUsage, Usage: openai.Usage{In: 10, Out: 2}},
		{Kind: EventSteer, Text: "also this"},
		{Kind: EventDone, Err: context.Canceled},
	}

	var r recorder
	for _, e := range events {
		e.Present(&r)
	}

	want := []string{"text", "start", "end", "notice", "retry", "usage", "steer", "done"}
	if strings.Join(r.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", r.calls, want)
	}
}
