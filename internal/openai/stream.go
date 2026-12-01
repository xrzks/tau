package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// Bound model-controlled buffers independently of the stream's idle timeout.
const (
	maxSSELineBytes       = 1 << 20
	maxSSEEventBytes      = 4 << 20
	maxToolArgumentBytes  = 8 << 20
	maxTotalArgumentBytes = 32 << 20
	maxStreamToolCalls    = 128
)

var errSSELineLimit = fmt.Errorf("SSE line exceeds the %d byte limit", maxSSELineBytes)

type sseStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
	// redact withholds provider error text for a request that carried images:
	// the response can echo the payload.
	redact bool

	calls         map[int]*callAccum
	argumentBytes int
	order         []int
	usage         *Usage
	pending       []Chunk
	finishReason  string
	notice        string
	readErr       error
	err           error
	done          bool
}

type callAccum struct {
	id   string
	name string
	args strings.Builder
}

func newSSEStream(body io.ReadCloser, redact bool) *sseStream {
	return &sseStream{
		body:   body,
		reader: bufio.NewReader(body),
		redact: redact,
		calls:  make(map[int]*callAccum),
	}
}

// Recv implements Stream.
func (s *sseStream) Recv() (Chunk, error) {
	for {
		if len(s.pending) > 0 {
			chunk := s.pending[0]
			s.pending = s.pending[1:]

			return chunk, nil
		}
		if s.err != nil {
			return Chunk{}, s.err
		}
		if s.done {
			return Chunk{}, io.EOF
		}

		frame, err := s.nextData()
		switch {
		case err == nil && strings.TrimSpace(frame) == "[DONE]":
			s.pending, s.err = s.finalize()
			continue
		case err != nil && !errors.Is(err, errSSELineLimit) && s.finishReason != "":
			// The answer is complete once a finish reason arrived: only usage and
			// [DONE] can follow, and a connection lost waiting for them must not
			// throw away what the model said.
			s.pending, s.err = s.finalize()
			continue
		case errors.Is(err, io.EOF):
			s.err = &TransientError{Err: fmt.Errorf("failed to read stream: it ended without a completion signal: %w", io.ErrUnexpectedEOF)}
			continue
		case err != nil:
			s.err = readError(err)
			continue
		}

		text, err := s.handleFrame([]byte(frame))
		if err != nil {
			s.err = err
			continue
		}
		if text != "" {
			return Chunk{Text: text}, nil
		}
	}
}

// readError wraps a failed body read and marks connection trouble as
// transient, so the agent can ask again instead of ending the run.
func readError(err error) error {
	werr := fmt.Errorf("failed to read stream: %w", err)
	if transientRead(err) {
		return &TransientError{Err: werr}
	}

	return werr
}

// transientRead reports whether a failed body read says nothing about the request:
// the connection dropped or went quiet.
func transientRead(err error) bool {
	var ne net.Error

	return errors.As(err, &ne) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded)
}

// nextData returns one SSE data payload. Comments and blank lines are skipped.
func (s *sseStream) nextData() (string, error) {
	if s.readErr != nil {
		return "", s.readErr
	}
	var data strings.Builder
	hasData := false
	for {
		line, err := s.readLine()
		if errors.Is(err, errSSELineLimit) {
			s.readErr = err
			return "", err
		}
		// A read may return both data and an error.
		if err != nil {
			s.readErr = err
		}
		if line != "" {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			switch {
			case line == "":
				if hasData {
					return data.String(), nil
				}
			case strings.HasPrefix(line, ":"):
				// comment / keep-alive
			case strings.HasPrefix(line, "data:"):
				v := strings.TrimPrefix(line, "data:")
				v = strings.TrimPrefix(v, " ")
				separator := 0
				if hasData {
					separator = 1
				}
				if len(v)+separator > maxSSEEventBytes-data.Len() {
					s.readErr = fmt.Errorf("SSE event exceeds the %d byte limit", maxSSEEventBytes)
					return "", s.readErr
				}
				if hasData {
					data.WriteByte('\n')
				}
				data.WriteString(v)
				hasData = true
			}
		}
		if err != nil {
			// A clean end of stream dispatches the event it ends, as servers that
			// skip the final blank line expect. Any other error may have cut the
			// event short, so it is the error that is reported, and the agent can
			// tell a dropped connection from a bad frame.
			if hasData && errors.Is(err, io.EOF) {
				return data.String(), nil
			}

			return "", err
		}
	}
}

// readLine uses bounded fragments rather than ReadString, which can allocate
// indefinitely while a peer sends bytes without a newline.
func (s *sseStream) readLine() (string, error) {
	var line strings.Builder
	for {
		fragment, err := s.reader.ReadSlice('\n')
		if len(fragment) > maxSSELineBytes-line.Len() {
			return "", errSSELineLimit
		}
		line.Write(fragment)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line.String(), err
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
		FinishReason string `json:"finish_reason"`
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
		return "", fmt.Errorf("failed to parse SSE frame: %w", err)
	}
	if f.Error != nil {
		if s.redact {
			return "", errors.New("provider: stream error; details withheld because the request carried image data")
		}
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
		if choice.FinishReason != "" {
			switch choice.FinishReason {
			case "stop", "tool_calls", "function_call":
				s.finishReason = choice.FinishReason
			case "length":
				// The model hit its output cap: what arrived is still a usable
				// answer, so finish normally and note the truncation.
				s.finishReason = choice.FinishReason
				s.notice = "provider: response truncated (finish_reason: length)"
			case "content_filter":
				return "", fmt.Errorf("provider: response blocked by content filter (finish_reason: %s)", choice.FinishReason)
			case "insufficient_system_resource":
				return "", &TransientError{Err: fmt.Errorf("provider: insufficient system resource (finish_reason: %s)", choice.FinishReason)}
			default:
				return "", fmt.Errorf("provider: incomplete response (finish_reason: %s)", choice.FinishReason)
			}
		}
		text.WriteString(choice.Delta.Content)
		for _, tc := range choice.Delta.ToolCalls {
			acc := s.calls[tc.Index]
			if acc == nil {
				if len(s.calls) >= maxStreamToolCalls {
					return "", fmt.Errorf("provider: stream exceeds the %d tool call limit", maxStreamToolCalls)
				}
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
			n := len(tc.Function.Arguments)
			if n > maxToolArgumentBytes-acc.args.Len() {
				return "", fmt.Errorf("provider: arguments for tool call index %d exceed the %d byte limit", tc.Index, maxToolArgumentBytes)
			}
			if n > maxTotalArgumentBytes-s.argumentBytes {
				return "", fmt.Errorf("provider: total tool arguments exceed the %d byte limit", maxTotalArgumentBytes)
			}
			acc.args.WriteString(tc.Function.Arguments)
			s.argumentBytes += n
		}
	}

	if f.Usage != nil {
		u := Usage{In: f.Usage.PromptTokens, Out: f.Usage.CompletionTokens}
		if f.Usage.PromptTokensDetails != nil {
			u.CacheRead = f.Usage.PromptTokensDetails.CachedTokens
		}
		s.usage = &u
	}

	return text.String(), nil
}

// finalize validates and assembles all calls before publishing any of them.
func (s *sseStream) finalize() ([]Chunk, error) {
	chunks := make([]Chunk, 0, len(s.order)+1)
	for _, index := range s.order {
		acc := s.calls[index]
		args := acc.args.String()
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) || strings.TrimSpace(args)[0] != '{' {
			if s.finishReason == "length" {
				return nil, fmt.Errorf("provider: response truncated at the output limit inside tool call index %d (%s); ask for smaller steps, such as several shorter writes", index, acc.name)
			}

			return nil, fmt.Errorf("provider: invalid arguments for tool call index %d (%s): expected a JSON object", index, acc.name)
		}
		chunks = append(chunks, Chunk{
			Call: &CallPart{
				ID:   acc.id,
				Name: acc.name,
				Args: json.RawMessage(args),
			},
		})
	}

	if s.notice != "" {
		chunks = append(chunks, Chunk{Notice: s.notice})
	}

	if s.usage != nil {
		chunks = append(chunks, Chunk{Usage: s.usage})
	}

	s.done = true

	return chunks, nil
}

// Close implements Stream. It is safe to call more than once.
func (s *sseStream) Close() error {
	return s.body.Close()
}
