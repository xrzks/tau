package tool

import (
	"strings"
	"testing"
)

func TestTruncateUnderBudget(t *testing.T) {
	text := "hello\nworld\n"
	got, truncated := Truncate(text, 100, false)
	if truncated {
		t.Fatal("truncated = true, want false")
	}
	if got != text {
		t.Fatalf("got %q, want original", got)
	}
}

func TestTruncateKeepsHeadAndTailAtLineBoundaries(t *testing.T) {
	text := "line1\nline2\nline3\nline4\nline5\n"
	got, truncated := Truncate(text, 16, false)
	if !truncated {
		t.Fatal("truncated = false, want true")
	}

	want := "line1\n\n[tau: 3 of 5 lines elided]\n\nline5\n"
	if got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestTruncateErrorWeightsTheTail(t *testing.T) {
	text := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n"

	normal, _ := Truncate(text, 30, false)
	errored, _ := Truncate(text, 30, true)

	if !strings.Contains(errored, "five") {
		t.Fatalf("error result should keep more tail, got:\n%s", errored)
	}
	if strings.Contains(normal, "five") {
		t.Fatalf("normal result should not keep that much tail, got:\n%s", normal)
	}
	if !strings.Contains(normal, "one") || !strings.Contains(errored, "one") {
		t.Fatalf("both results should keep the head: normal=%q error=%q", normal, errored)
	}
	if !strings.Contains(normal, "eight") || !strings.Contains(errored, "eight") {
		t.Fatalf("both results should keep the tail: normal=%q error=%q", normal, errored)
	}
	if !strings.Contains(normal, "[tau: ") {
		t.Fatalf("missing marker: %q", normal)
	}
}

func TestTruncateSingleLongLine(t *testing.T) {
	text := strings.Repeat("é", 200) // 400 bytes, no newlines
	got, truncated := Truncate(text, 80, false)
	if !truncated {
		t.Fatal("truncated = false")
	}
	if strings.Contains(got, "\uFFFD") {
		t.Fatalf("truncation split a rune: %q", got)
	}
	if !strings.Contains(got, "[tau: 1 of 1 lines elided]") {
		t.Fatalf("marker = %q", got)
	}
	if !strings.HasPrefix(got, strings.Repeat("é", 20)) {
		t.Fatalf("head missing: %q", got)
	}
	if !strings.HasSuffix(got, strings.Repeat("é", 20)) {
		t.Fatalf("tail missing: %q", got)
	}
}
