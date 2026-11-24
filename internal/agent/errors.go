package agent

import (
	"context"
	"errors"

	"github.com/xrzks/tau/internal/openai"
)

// ErrStepLimit means the run reached max_steps without a final answer.
var ErrStepLimit = errors.New("step limit reached")

// ErrorText is the user-facing text shared by the prompt and one-shot output.
func ErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, openai.ErrContext), errors.Is(err, openai.ErrRequestTooLarge):
		return "the conversation is full; /compact summarizes it, /new starts a fresh one"
	case errors.Is(err, ErrStepLimit):
		return "step limit reached"
	case errors.Is(err, context.Canceled):
		return "interrupted"
	default:
		return err.Error()
	}
}
