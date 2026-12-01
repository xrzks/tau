package openai

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestSSELineLimit(t *testing.T) {
	for _, prefix := range []string{"data: ", ":", "event: "} {
		for _, ending := range []string{"\n", "\r\n", ""} {
			for _, size := range []int{maxSSELineBytes - 1, maxSSELineBytes, maxSSELineBytes + 1} {
				t.Run(fmt.Sprintf("%q/%q/%d", prefix, ending, size), func(t *testing.T) {
					payload := strings.Repeat("x", size-len(prefix)-len(ending))
					body := prefix + payload + ending
					if ending != "" {
						body += "\ndata: [DONE]\n\n"
					}
					s := newSSEStream(io.NopCloser(strings.NewReader(body)), false)
					defer func() { _ = s.Close() }()
					frame, err := s.nextData()
					if size > maxSSELineBytes {
						if !errors.Is(err, errSSELineLimit) || frame != "" {
							t.Fatalf("frame length = %d, error = %v; want line limit error and no data", len(frame), err)
						}
						if _, again := s.nextData(); !errors.Is(again, err) {
							t.Fatalf("second error = %v, want %v", again, err)
						}
						return
					}
					want, wantErr := "[DONE]", error(nil)
					if prefix == "data: " {
						want = payload
					} else if ending == "" {
						want, wantErr = "", io.EOF
					}
					if frame != want || !errors.Is(err, wantErr) {
						t.Fatalf("frame length = %d, error = %v; want length %d, error %v", len(frame), err, len(want), wantErr)
					}
				})
			}
		}
	}
}

func TestSSEUnterminatedLineStopsReading(t *testing.T) {
	r := &repeatingByteReader{}
	s := newSSEStream(io.NopCloser(r), false)
	defer func() { _ = s.Close() }()
	if _, err := s.Recv(); err == nil || !strings.Contains(err.Error(), "SSE line exceeds") {
		t.Fatalf("error = %v, want line limit error", err)
	}
	if r.read > maxSSELineBytes+s.reader.Size() {
		t.Fatalf("read %d bytes before rejecting line", r.read)
	}
}

// An always-active peer that never sends a newline or EOF.
type repeatingByteReader struct{ read int }

func (r *repeatingByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	r.read += len(p)
	return len(p), nil
}

func TestSSEEventLimit(t *testing.T) {
	for _, size := range []int{maxSSEEventBytes - 1, maxSSEEventBytes, maxSSEEventBytes + 1} {
		for _, terminated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/terminated=%t", size, terminated), func(t *testing.T) {
				// Start with an empty data field and include comments/unknown fields.
				var body strings.Builder
				body.WriteString("data:\n:keepalive\nevent: message\n")
				remaining := size
				for remaining > 0 {
					n := min(remaining-1, maxSSELineBytes-7)
					body.WriteString("data: ")
					body.WriteString(strings.Repeat("x", n))
					body.WriteByte('\n')
					remaining -= n + 1
				}
				if terminated {
					body.WriteByte('\n')
				}
				s := newSSEStream(io.NopCloser(strings.NewReader(body.String())), false)
				defer func() { _ = s.Close() }()
				frame, err := s.nextData()
				if size > maxSSEEventBytes {
					if err == nil || !strings.Contains(err.Error(), "SSE event exceeds") || frame != "" {
						t.Fatalf("frame length = %d, error = %v; want event limit error and no data", len(frame), err)
					}
					if _, again := s.nextData(); !errors.Is(again, err) {
						t.Fatalf("second error = %v, want %v", again, err)
					}
				} else if err != nil || len(frame) != size {
					t.Fatalf("frame length = %d, error = %v; want %d bytes", len(frame), err, size)
				}
			})
		}
	}
}

func TestSSEOversizedLineDiscardsPartialEvent(t *testing.T) {
	// A valid payload before an oversized ignored line must not be delivered.
	body := "data: " + textFrame(t, "must not escape") + "\n:" + strings.Repeat("x", maxSSELineBytes)
	s := newSSEStream(io.NopCloser(strings.NewReader(body)), false)
	defer func() { _ = s.Close() }()
	chunk, err := s.Recv()
	if err == nil || !strings.Contains(err.Error(), "SSE line exceeds") || chunk.Text != "" {
		t.Fatalf("chunk = %+v, error = %v; want line limit error and no text", chunk, err)
	}
}

func TestSSEToolArgumentLimit(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("extra=%d", extra), func(t *testing.T) {
			var body strings.Builder
			body.WriteString("data: " + callFrame(t, 1, "earlier", "read", `{}`) + "\n\n")
			body.WriteString("data: " + callFrame(t, 0, "large", "write", `{"content":"`) + "\n\n")
			remaining := maxToolArgumentBytes - len(`{"content":""}`) + extra
			for remaining > 0 {
				n := min(remaining, 64<<10)
				body.WriteString("data: " + callFrame(t, 0, "", "", strings.Repeat("x", n)) + "\n\n")
				remaining -= n
			}
			body.WriteString("data: " + callFrame(t, 0, "", "", `"}`) + "\n\ndata: [DONE]\n\n")
			s := newSSEStream(io.NopCloser(strings.NewReader(body.String())), false)
			_, calls, _, err := collectResult(t, s)
			if extra == 0 {
				if !errors.Is(err, io.EOF) || len(calls) != 2 || len(calls[1].Args) != maxToolArgumentBytes {
					t.Fatalf("error = %v, calls = %d; want two calls at argument limit", err, len(calls))
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "arguments for tool call index 0 exceed") || len(calls) != 0 {
					t.Fatalf("error = %v, calls = %d; want argument limit error and no calls", err, len(calls))
				}
				if s.calls[0].args.Len() > maxToolArgumentBytes {
					t.Fatal("oversized argument fragment was buffered")
				}
				if _, again := s.Recv(); !errors.Is(again, err) {
					t.Fatalf("second error = %v, want %v", again, err)
				}
			}
		})
	}
}

func TestSSETotalArgumentLimit(t *testing.T) {
	const fragmentBytes = 64 << 10
	var first, rest [8]string
	for i := range first {
		first[i] = "data: " + callFrame(t, i, "", "write", "{}"+strings.Repeat(" ", fragmentBytes-2)) + "\n\n"
		rest[i] = "data: " + callFrame(t, i, "", "", strings.Repeat(" ", fragmentBytes)) + "\n\n"
	}
	for _, extra := range []bool{false, true} {
		t.Run(fmt.Sprintf("extra=%t", extra), func(t *testing.T) {
			var readers []io.Reader
			for i := 0; i < maxTotalArgumentBytes/fragmentBytes; i++ {
				// Interleave calls so no single call exceeds its own budget.
				frame := rest[i%8]
				if i < 8 {
					frame = first[i]
				}
				readers = append(readers, strings.NewReader(frame))
			}
			if extra {
				readers = append(readers, strings.NewReader("data: "+callFrame(t, 0, "", "", " ")+"\n\n"))
			}
			readers = append(readers, strings.NewReader("data: [DONE]\n\n"))
			s := newSSEStream(io.NopCloser(io.MultiReader(readers...)), false)
			_, calls, _, err := collectResult(t, s)
			if extra {
				if err == nil || !strings.Contains(err.Error(), "total tool arguments exceed") || len(calls) != 0 {
					t.Fatalf("error = %v, calls = %d; want total argument limit error and no calls", err, len(calls))
				}
				if _, again := s.Recv(); !errors.Is(again, err) {
					t.Fatalf("second error = %v, want %v", again, err)
				}
			} else if !errors.Is(err, io.EOF) || len(calls) != 8 {
				t.Fatalf("error = %v, calls = %d; want 8 calls", err, len(calls))
			}
			if s.argumentBytes != maxTotalArgumentBytes {
				t.Fatalf("argument bytes = %d, want %d", s.argumentBytes, maxTotalArgumentBytes)
			}
		})
	}
}

func TestSSEToolCallLimit(t *testing.T) {
	var body strings.Builder
	for i := 0; i < maxStreamToolCalls; i++ {
		body.WriteString("data: " + callFrame(t, i, "", "read", "") + "\n\n")
	}
	for _, extra := range []bool{false, true} {
		t.Run(fmt.Sprintf("extra=%t", extra), func(t *testing.T) {
			input := body.String()
			if extra {
				input += "data: " + callFrame(t, maxStreamToolCalls, "", "read", "") + "\n\n"
			}
			input += "data: [DONE]\n\n"
			s := newSSEStream(io.NopCloser(strings.NewReader(input)), false)
			_, calls, _, err := collectResult(t, s)
			if extra {
				if err == nil || !strings.Contains(err.Error(), "tool call limit") || len(calls) != 0 {
					t.Fatalf("error = %v, calls = %d; want call limit error and no calls", err, len(calls))
				}
			} else if !errors.Is(err, io.EOF) || len(calls) != maxStreamToolCalls {
				t.Fatalf("error = %v, calls = %d; want %d calls", err, len(calls), maxStreamToolCalls)
			}
			if len(s.calls) != maxStreamToolCalls {
				t.Fatalf("buffered %d calls, want %d", len(s.calls), maxStreamToolCalls)
			}
		})
	}
}
