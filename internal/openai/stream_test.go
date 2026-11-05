package openai

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSSEFinalFrameWithoutNewline(t *testing.T) {
	for _, terminal := range []string{"[DONE]", finishFrame(t, "stop")} {
		t.Run(terminal, func(t *testing.T) {
			body := "data: " + textFrame(t, "ok") + "\n\ndata: " + terminal
			stream := newSSEStream(io.NopCloser(strings.NewReader(body)), false)
			text, calls, _ := collect(t, stream)
			if text != "ok" || len(calls) != 0 {
				t.Fatalf("text = %q, calls = %+v; want ok and no calls", text, calls)
			}
		})
	}
}

func TestSSELengthIsTruncatedSuccess(t *testing.T) {
	body := "data: " + textFrame(t, "partial") + "\n\ndata: " + finishFrame(t, "length") + "\n\ndata: [DONE]\n\n"
	stream := newSSEStream(io.NopCloser(strings.NewReader(body)), false)
	text, calls, notices, err := collectNotices(t, stream)
	if err != io.EOF {
		t.Fatalf("error = %v, want io.EOF", err)
	}
	if text != "partial" || len(calls) != 0 {
		t.Fatalf("text = %q, calls = %+v; want partial and no calls", text, calls)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "truncated") || !strings.Contains(notices[0], "length") {
		t.Fatalf("notices = %q, want one truncation notice", notices)
	}
	// The truncation is terminal, so another receive must not repeat it.
	if _, again := stream.Recv(); again != io.EOF {
		t.Fatalf("second error = %v, want io.EOF", again)
	}
}

func TestSSEPreservesReadErrorAfterFinalData(t *testing.T) {
	readErr := errors.New("connection failed")
	for _, terminal := range []string{"", finishFrame(t, "tool_calls"), "[DONE]"} {
		t.Run("finish="+terminal, func(t *testing.T) {
			body := "data: " + callFrame(t, 0, "c0", "read", `{}`) + "\n\n"
			if terminal != "" {
				body += "data: " + terminal // data and error returned by the same ReadString
			}
			reader := io.MultiReader(strings.NewReader(body), &onceErrorReader{err: readErr})
			stream := newSSEStream(io.NopCloser(reader), false)
			_, calls, _, err := collectResult(t, stream)
			if !errors.Is(err, readErr) {
				t.Fatalf("error = %v, want original read error", err)
			}
			if len(calls) != 0 {
				t.Fatalf("calls = %+v, want none after read error", calls)
			}
		})
	}
}

// onceErrorReader reports a transport failure once, then EOF.
type onceErrorReader struct {
	err error
}

func (r *onceErrorReader) Read([]byte) (int, error) {
	if r.err != nil {
		err := r.err
		r.err = nil
		return 0, err
	}
	return 0, io.EOF
}
