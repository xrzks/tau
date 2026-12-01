package openai

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func FuzzSSEParser(f *testing.F) {
	for _, seed := range []string{
		"",
		"data: [DONE]\n\n",
		": keepalive\r\nevent: message\r\ndata: {\r\ndata: \"choices\": []}\r\n\r\n",
		"data:\ndata:\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\ndata: [DONE]\n\n",
		"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}",
		"data: {\"error\":{\"message\":\"failed\"}}\n\n",
		"data: \xff\x00\r\n\n",
		":" + strings.Repeat("x", maxSSELineBytes),
	} {
		f.Add(seed, uint8(0))
	}
	f.Fuzz(func(t *testing.T, input string, width uint8) {
		// Vary transport fragmentation independently of SSE line boundaries.
		newStream := func() *sseStream {
			return newSSEStream(io.NopCloser(&fragmentedSSEReader{
				Reader: strings.NewReader(input), width: int(width) + 1,
			}), false)
		}
		s := newStream()
		defer func() { _ = s.Close() }()
		for events := 0; ; events++ {
			if events > len(input) {
				t.Fatal("parser did not make progress")
			}
			frame, err := s.nextData()
			if len(frame) > maxSSEEventBytes {
				t.Fatalf("event exceeds limit: %d bytes", len(frame))
			}
			if err != nil {
				if _, again := s.nextData(); !errors.Is(again, err) {
					t.Fatalf("terminal error changed: %v -> %v", err, again)
				}
				break
			}
		}

		s = newStream()
		defer func() { _ = s.Close() }()
		for chunks := 0; ; chunks++ {
			if chunks > len(input)+maxStreamToolCalls+1 {
				t.Fatal("stream did not make progress")
			}
			_, err := s.Recv()
			if len(s.calls) > maxStreamToolCalls || s.argumentBytes > maxTotalArgumentBytes {
				t.Fatal("stream exceeded its accumulation limits")
			}
			for _, call := range s.calls {
				if call.args.Len() > maxToolArgumentBytes {
					t.Fatal("call exceeded its argument limit")
				}
			}
			if err != nil {
				if _, again := s.Recv(); !errors.Is(again, err) {
					t.Fatalf("terminal error changed: %v -> %v", err, again)
				}
				break
			}
		}
	})
}

type fragmentedSSEReader struct {
	*strings.Reader
	width int
}

func (r *fragmentedSSEReader) Read(p []byte) (int, error) {
	return r.Reader.Read(p[:min(len(p), r.width)])
}
