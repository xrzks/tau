package openai

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestIdleReaderResetsOnTraffic(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })

	r := newIdleReader(pr, 300*time.Millisecond)
	t.Cleanup(func() { _ = r.Close() })

	go func() {
		for range 3 {
			time.Sleep(50 * time.Millisecond)
			if _, err := pw.Write([]byte("x")); err != nil {
				return
			}
		}
	}()

	buf := make([]byte, 1)
	for i := range 3 {
		n, err := r.Read(buf)
		if err != nil {
			t.Fatalf("Read %d: %v", i, err)
		}
		if n != 1 || buf[0] != 'x' {
			t.Fatalf("Read %d = %q, want \"x\"", i, buf[:n])
		}
	}

	_, err := r.Read(buf)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded once traffic stops", err)
	}
	if !strings.Contains(err.Error(), "stream idle") {
		t.Fatalf("error = %v, want it to name the idle stream", err)
	}
}

func TestIdleReaderPassesEOF(t *testing.T) {
	r := newIdleReader(io.NopCloser(strings.NewReader("abc")), time.Second)
	defer func() { _ = r.Close() }()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abc" {
		t.Fatalf("body = %q", got)
	}
}

func TestIdleReaderCloseUnblocksRead(t *testing.T) {
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })

	r := newIdleReader(pr, time.Hour)
	done := make(chan error, 1)
	go func() {
		_, err := r.Read(make([]byte, 1))
		done <- err
	}()

	time.Sleep(20 * time.Millisecond)
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Read returned no error after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read stayed blocked after Close")
	}
}
