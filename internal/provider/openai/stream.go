package openai

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/xrzks/tau/internal/core"
)

type sseStream struct {
	body   io.ReadCloser
	reader *bufio.Reader

	calls   map[int]*callAccum
	order   []int
	usage   *core.Usage
	pending []core.Chunk
	done    bool
}

type callAccum struct {
	id   string
	name string
	args strings.Builder
}

func newSSEStream(body io.ReadCloser) *sseStream {
	return &sseStream{
		body:   body,
		reader: bufio.NewReader(body),
		calls:  make(map[int]*callAccum),
	}
}

// Recv implements core.Stream. A stream ends at [DONE] or at EOF; both emit
// the assembled calls and usage exactly once.
func (s *sseStream) Recv() (core.Chunk, error) {
	for {
		if len(s.pending) > 0 {
			chunk := s.pending[0]
			s.pending = s.pending[1:]

			return chunk, nil
		}
		if s.done {
			return core.Chunk{}, io.EOF
		}

		frame, err := s.nextData()
		if err == io.EOF {
			s.pending = s.finalize()
			continue
		}
		if err != nil {
			return core.Chunk{}, fmt.Errorf("provider: read stream: %w", err)
		}
		if strings.TrimSpace(frame) == "[DONE]" {
			s.pending = s.finalize()
			continue
		}

		text, err := s.handleFrame([]byte(frame))
		if err != nil {
			return core.Chunk{}, err
		}
		if text != "" {
			return core.Chunk{Text: text}, nil
		}
	}
}

// nextData returns one SSE data payload. Comments and blank lines are skipped.
func (s *sseStream) nextData() (string, error) {
	var data []string
	for {
		line, err := s.reader.ReadString('\n')
		if line != "" {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			switch {
			case line == "":
				if len(data) > 0 {
					return strings.Join(data, "\n"), nil
				}
			case strings.HasPrefix(line, ":"):
				// comment / keep-alive
			case strings.HasPrefix(line, "data:"):
				v := strings.TrimPrefix(line, "data:")
				v = strings.TrimPrefix(v, " ")
				data = append(data, v)
			}
		}
		if err != nil {
			if len(data) > 0 {
				return strings.Join(data, "\n"), nil
			}

			return "", err
		}
	}
}

type sseFrame struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func (s *sseStream) handleFrame(frame []byte) (string, error) {
	var f sseFrame
	if err := json.Unmarshal(frame, &f); err != nil {
		return "", fmt.Errorf("provider: invalid SSE frame: %w", err)
	}
	if f.Error != nil {
		msg := f.Error.Message
		if msg == "" {
			msg = "unknown error"
		}
		if f.Error.Type != "" {
			msg = f.Error.Type + ": " + msg
		}

		return "", fmt.Errorf("provider: stream error: %s", msg)
	}

	var text strings.Builder
	for _, choice := range f.Choices {
		text.WriteString(choice.Delta.Content)
		for _, tc := range choice.Delta.ToolCalls {
			acc := s.calls[tc.Index]
			if acc == nil {
				acc = &callAccum{}
				s.calls[tc.Index] = acc
				s.order = append(s.order, tc.Index)
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				acc.name = tc.Function.Name
			}
			acc.args.WriteString(tc.Function.Arguments)
		}
	}

	if f.Usage != nil {
		u := core.Usage{In: f.Usage.PromptTokens, Out: f.Usage.CompletionTokens}
		if f.Usage.PromptTokensDetails != nil {
			u.CacheRead = f.Usage.PromptTokensDetails.CachedTokens
		}
		s.usage = &u
	}

	return text.String(), nil
}

// finalize assembles the calls and usage seen so far. It runs once, at [DONE]
// or at EOF.
func (s *sseStream) finalize() []core.Chunk {
	s.done = true

	chunks := make([]core.Chunk, 0, len(s.order)+1)
	for _, index := range s.order {
		acc := s.calls[index]
		id := acc.id
		if id == "" {
			id = fmt.Sprintf("call_%d", index)
		}
		args := acc.args.String()
		if args == "" {
			args = "{}"
		}
		chunks = append(chunks, core.Chunk{
			Call: &core.CallPart{
				ID:   id,
				Name: acc.name,
				Args: json.RawMessage(args),
			},
		})
	}

	if s.usage != nil {
		chunks = append(chunks, core.Chunk{Usage: s.usage})
	}

	return chunks
}

// Close implements core.Stream. It is safe to call more than once.
func (s *sseStream) Close() error {
	return s.body.Close()
}
