package agent

import (
	"context"
	"errors"

	"github.com/xrzks/tau/internal/openai"
)

// ErrStepLimit means the run reached max_steps without a final answer.
var ErrStepLimit = errors.New("step limit reached")

// recoverable reports whether compacting the history can make the request
// succeed: either the provider rejected the prompt as too long, or tau refused
// to send it as too large.
func recoverable(err error) bool {
	return errors.Is(err, openai.ErrContext) || errors.Is(err, openai.ErrRequestTooLarge)
}

// ErrorText is the user-facing text shared by the TUI and headless output.
func ErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, openai.ErrContext):
		return "session full, start a new one"
	case errors.Is(err, ErrStepLimit):
		return "step limit reached"
	case errors.Is(err, ErrNothingToCompact):
		return "nothing to compact yet"
	case errors.Is(err, context.Canceled):
		return "interrupted"
	default:
		return err.Error()
	}
}
