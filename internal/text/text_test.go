package text

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClipKeepsRunesWhole(t *testing.T) {
	got := Clip("héllo", 2)
	if want := "h" + Ellipsis; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestClipEveryCutStaysValid(t *testing.T) {
	s := "aé日🙂z"
	for n := 0; n < len(s); n++ {
		if got := Clip(s, n); !utf8.ValidString(got) {
			t.Fatalf("Clip(%q, %d) = %q, invalid UTF-8", s, n, got)
		}
	}
}

func TestClipUnderLimitIsUnchanged(t *testing.T) {
	if got := Clip("short", 5); got != "short" {
		t.Fatalf("got %q, want original", got)
	}
}

func TestClipCells(t *testing.T) {
	if got, want := ClipCells("abcdef", 4), "abc"+Ellipsis; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := ClipCells("short", 10); got != "short" {
		t.Fatalf("got %q, want original", got)
	}
}

func TestHeadTailKeepsLineBoundaries(t *testing.T) {
	s := "line1\nline2\nline3\nline4\nline5\n"
	head, tail := HeadTail(s, 12, 12)

	if want := "line1\nline2\n"; head != want {
		t.Fatalf("head = %q, want %q", head, want)
	}
	if want := "line5\n"; tail != want {
		t.Fatalf("tail = %q, want %q", tail, want)
	}
	if elided := s[len(head) : len(s)-len(tail)]; strings.Count(elided, "\n") != 2 {
		t.Fatalf("elided = %q, want two lines", elided)
	}
}

func TestHeadTailDoesNotOverlap(t *testing.T) {
	head, tail := HeadTail("abcdef", 6, 6)
	if head+tail != "abcdef" {
		t.Fatalf("head = %q, tail = %q, want the whole string once", head, tail)
	}
}
