package agent

import "time"

// The run's fixed bounds. No Config field exposes them, because no user sets
// them; a test that needs a smaller bound goes through tune.
const (
	defaultMaxSteps     = 200
	defaultToolBudget   = 65536
	defaultToolTimeout  = 120 * time.Second
	defaultMaxRetries   = 3
	defaultRetryWait    = 500 * time.Millisecond
	defaultKeepMessages = 8

	// maxParallelCalls bounds how many parallel calls of one batch execute at
	// once.
	maxParallelCalls = 8

	// stuckFailures is how many times in a row the same call may fail before
	// the model is told to change approach.
	stuckFailures = 3
)

// agentOpts are the bounds one agent runs within, gathered so a test varies them
// in one place instead of through a field per bound.
type agentOpts struct {
	maxSteps     int
	toolBudget   int
	toolTimeout  time.Duration
	maxRetries   int
	retryWait    time.Duration
	keepMessages int
	// compactAtTokens overrides the compaction trigger in tokens when positive.
	compactAtTokens int
}

// defaultOpts are the bounds New gives every agent.
func defaultOpts() agentOpts {
	return agentOpts{
		maxSteps:     defaultMaxSteps,
		toolBudget:   defaultToolBudget,
		toolTimeout:  defaultToolTimeout,
		maxRetries:   defaultMaxRetries,
		retryWait:    defaultRetryWait,
		keepMessages: defaultKeepMessages,
	}
}
