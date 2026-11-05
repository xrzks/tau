package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// maxRetryWait caps one wait, including a Retry-After hint.
const maxRetryWait = 30 * time.Second

// transient returns the server's Retry-After hint and whether err is worth
// another request.
func transient(err error) (time.Duration, bool) {
	var t *openai.TransientError
	if !errors.As(err, &t) {
		return 0, false
	}

	return t.RetryAfter, true
}

// retryWait is the pause before the next attempt.
func retryWait(base time.Duration, attempt int, after time.Duration) time.Duration {
	if after > 0 {
		if after > maxRetryWait {
			return maxRetryWait
		}

		return after
	}

	d := base << attempt
	if d <= 0 || d > maxRetryWait {
		d = maxRetryWait
	}

	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

// sleepWait pauses for d, or returns early when the run is cancelled.
func sleepWait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryText is the notice a front end shows while it waits.
func retryText(err error, wait time.Duration, attempt, max int) string {
	return fmt.Sprintf("%s: retrying in %s (attempt %d of %d)",
		text.Clip(err.Error(), 200), wait.Round(100*time.Millisecond), attempt+1, max)
}
