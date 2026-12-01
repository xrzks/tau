package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAskOfferedOnlyWithAnAsker(t *testing.T) {
	if offered(Default(Config{}), "ask") {
		t.Error("ask was offered without an asker")
	}

	asker := func(context.Context, []Question) (string, error) { return "- a: b", nil }
	if !offered(Default(Config{Ask: asker}), "ask") {
		t.Error("ask was withheld with an asker configured")
	}
}

// offered reports whether the tool set advertises the named tool.
func offered(ts Tools, name string) bool {
	for _, s := range ts.Schemas() {
		if s.Name == name {
			return true
		}
	}

	return false
}

func TestAskPassesTheFormToTheAsker(t *testing.T) {
	var got []Question
	a := Ask{ask: func(_ context.Context, qs []Question) (string, error) {
		got = qs

		return "- scope: tui\n- extras: read", nil
	}}

	res, err := a.Run(context.Background(), json.RawMessage(`{
		"questions": [
			{"question": "Scope?", "type": "single", "options": ["tool", "tui"], "default": "tui", "allow_other": true},
			{"id": "extras", "question": "Extras?", "type": "multi", "options": ["read", "bash"]}
		]}`))
	out := res.Text
	if err != nil {
		t.Fatal(err)
	}
	if out != "- scope: tui\n- extras: read" {
		t.Errorf("result = %q", out)
	}
	if len(got) != 2 {
		t.Fatalf("asker saw %d questions", len(got))
	}
	if got[0].ID != "q1" {
		t.Errorf("first id = %q, want the default q1", got[0].ID)
	}
	if !got[0].AllowOther || got[0].Default != "tui" {
		t.Errorf("question 1 = %+v", got[0])
	}
	if got[1].ID != "extras" {
		t.Errorf("second id = %q", got[1].ID)
	}
}

func TestAskRejectsMalformedForms(t *testing.T) {
	cases := map[string]string{
		"no questions":     `{}`,
		"no question text": `{"questions":[{"type":"text"}]}`,
		"unknown type":     `{"questions":[{"question":"Q?","type":"slider"}]}`,
		"too few options":  `{"questions":[{"question":"Q?","type":"single","options":["only one"]}]}`,
		"duplicate ids":    `{"questions":[{"id":"a","question":"Q?","type":"text"},{"id":"a","question":"R?","type":"text"}]}`,
	}

	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			a := Ask{ask: func(context.Context, []Question) (string, error) {
				t.Error("the asker ran on a malformed form")

				return "", nil
			}}
			if _, err := a.Run(context.Background(), json.RawMessage(args)); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestAskPropagatesADismissal(t *testing.T) {
	a := Ask{ask: func(context.Context, []Question) (string, error) { return "", ErrDismissed }}

	_, err := a.Run(context.Background(), json.RawMessage(`{"questions":[{"question":"Q?","type":"confirm"}]}`))
	if !errors.Is(err, ErrDismissed) {
		t.Errorf("err = %v, want ErrDismissed", err)
	}
}

func TestAskIsUnboundedAndSummarised(t *testing.T) {
	tools := Default(Config{Ask: func(context.Context, []Question) (string, error) { return "- a: b", nil }})
	if !tools.Meta("ask", nil).Unbounded {
		t.Error("ask is timed out like a shell command")
	}
	if tools.Meta("bash", nil).Unbounded {
		t.Error("bash is not bounded")
	}

	summary := tools.Meta("ask", json.RawMessage(`{"questions":[
		{"question":"Which scope should this cover?","type":"single","options":["a","b"]},
		{"question":"Proceed?","type":"confirm"}]}`)).Summary
	if want := "Which scope should this cover? (+1 more)"; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
	if got := tools.Meta("ask", json.RawMessage(`{"questions":[{"question":"Line\nbreak?","type":"text"}]}`)).Summary; strings.Contains(got, "\n") {
		t.Errorf("summary is not one line: %q", got)
	}
}
