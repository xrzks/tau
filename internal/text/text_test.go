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

func TestBytesKeepsLineBoundaries(t *testing.T) {
	s := "line1\nline2\nline3\nline4\nline5\n"
	cut := Bytes(s, 12, 12)

	if want := "line1\nline2\n"; cut.Head != want {
		t.Fatalf("head = %q, want %q", cut.Head, want)
	}
	if want := "line5\n"; cut.Tail != want {
		t.Fatalf("tail = %q, want %q", cut.Tail, want)
	}
	if want := "line3\nline4\n"; cut.Elided != want {
		t.Fatalf("elided = %q, want %q", cut.Elided, want)
	}
}

func TestBytesDoesNotOverlap(t *testing.T) {
	cut := Bytes("abcdef", 3, 3)
	if cut.Head+cut.Tail != "abcdef" {
		t.Fatalf("head = %q, tail = %q, want the whole string once", cut.Head, cut.Tail)
	}
	if cut.Elided != "" {
		t.Fatalf("elided = %q, want nothing", cut.Elided)
	}
}

func TestCutJoinsItsEnds(t *testing.T) {
	cut := Cut{Head: "a\n", Tail: "b\n"}
	if got, want := cut.Inline("cut"), "a\ncut\nb\n"; got != want {
		t.Fatalf("inline = %q, want %q", got, want)
	}
	if got, want := cut.Block("cut"), "a\n\ncut\n\nb\n"; got != want {
		t.Fatalf("block = %q, want %q", got, want)
	}
}

func TestCutClosesAnOpenHeadLine(t *testing.T) {
	cut := Cut{Head: "a", Tail: "b"}
	if got, want := cut.Inline("cut"), "a\ncut\nb"; got != want {
		t.Fatalf("inline = %q, want %q", got, want)
	}
}

func TestOneLineCollapsesWhitespace(t *testing.T) {
	if got, want := OneLine("a\n\tb   c"), "a b c"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestOneLineClips(t *testing.T) {
	got := OneLine(strings.Repeat("x", 200))
	if want := strings.Repeat("x", 120) + Ellipsis; got != want {
		t.Fatalf("got %q, want the first 120 bytes and a clip", got)
	}
}

func TestBufferKeepsAStreamUnderTheCap(t *testing.T) {
	b := NewBuffer(64, 64)
	want := "line1\nline2\nline3\n"
	if _, err := b.Write([]byte(want)); err != nil {
		t.Fatal(err)
	}
	cut, dropped := b.Cut()
	if dropped != 0 {
		t.Fatalf("dropped = %d, want none", dropped)
	}
	if got := cut.Head + cut.Tail; got != want {
		t.Fatalf("got %q, want the whole stream %q", got, want)
	}
}

func TestBufferKeepsTheHeadAndTail(t *testing.T) {
	b := NewBuffer(6, 6)
	if _, err := b.Write([]byte("head\nmiddle\nlast\n")); err != nil {
		t.Fatal(err)
	}
	cut, dropped := b.Cut()
	if want := "head\n"; cut.Head != want {
		t.Fatalf("head = %q, want %q", cut.Head, want)
	}
	if want := "last\n"; cut.Tail != want {
		t.Fatalf("tail = %q, want %q", cut.Tail, want)
	}
	if want := 7; dropped != want {
		t.Fatalf("dropped = %d, want %d", dropped, want)
	}
}

func TestBufferDropsBytesAcrossManyWrites(t *testing.T) {
	b := NewBuffer(4, 4)
	for _, chunk := range []string{"aa\n", "bb\n", "cc\n", "dd\n"} {
		if _, err := b.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	cut, dropped := b.Cut()
	if want := "aa\n"; cut.Head != want {
		t.Fatalf("head = %q, want %q", cut.Head, want)
	}
	if want := "dd\n"; cut.Tail != want {
		t.Fatalf("tail = %q, want %q", cut.Tail, want)
	}
	if want := 6; dropped != want {
		t.Fatalf("dropped = %d, want %d", dropped, want)
	}
}

func TestBufferKeepsRunesWhole(t *testing.T) {
	b := NewBuffer(2, 2)
	if _, err := b.Write([]byte("é中")); err != nil {
		t.Fatal(err)
	}
	cut, dropped := b.Cut()
	if got, want := cut.Head, "é"; got != want {
		t.Fatalf("head = %q, want %q", got, want)
	}
	if cut.Tail != "" {
		t.Fatalf("tail = %q, want the split rune dropped", cut.Tail)
	}
	if want := 3; dropped != want {
		t.Fatalf("dropped = %d, want %d", dropped, want)
	}
}
