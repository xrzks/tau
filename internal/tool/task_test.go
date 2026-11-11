package tool

import (
	"context"
	"errors"
	"testing"
)

func TestTaskIsOfferedOnlyWithADelegate(t *testing.T) {
	if offered(Default(Config{}), "task") {
		t.Fatal("task offered without a delegate")
	}
	run := func(context.Context, string) (string, error) { return "", nil }
	if !offered(Default(Config{Delegate: run}), "task") {
		t.Fatal("task withheld with a delegate")
	}
	for _, tl := range Explore(Config{}) {
		if tl.Name() == "task" || tl.Name() == "bash" || tl.Name() == "write" || tl.Name() == "edit" {
			t.Fatalf("explore offers %s", tl.Name())
		}
	}
}

func TestTaskReturnsTheReport(t *testing.T) {
	var got string
	task := Task{run: func(_ context.Context, prompt string) (string, error) {
		got = prompt

		return "report", nil
	}}
	meta := task.Meta([]byte(`{"description":"look around","prompt":"long prompt"}`))
	if meta.Summary != "look around" || !meta.Parallel || meta.Timeout != taskTimeout {
		t.Fatalf("meta = %+v", meta)
	}
	out, err := task.Run(context.Background(), []byte(`{"prompt":"long prompt"}`))
	if err != nil || out.Text != "report" || got != "long prompt" {
		t.Fatalf("Run = %q, %v (prompt %q)", out.Text, err, got)
	}
}

func TestTaskFailureKeepsThePartialReport(t *testing.T) {
	task := Task{run: func(context.Context, string) (string, error) {
		return "half", errors.New("step limit")
	}}
	out, err := task.Run(context.Background(), []byte(`{"prompt":"p"}`))
	if err == nil || out.Text != "half" {
		t.Fatalf("Run = %q, %v", out.Text, err)
	}
	if _, err := task.Run(context.Background(), []byte(`{}`)); err == nil {
		t.Fatal("task ran without a prompt")
	}
}
