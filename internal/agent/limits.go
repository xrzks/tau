package agent

import "time"

// The run's fixed bounds. New copies them onto the agent, so a test can
// tighten one.
const (
	defaultMaxSteps    = 200
	defaultToolBudget  = 65536
	defaultToolTimeout = 120 * time.Second
	defaultMaxRetries  = 3
	defaultRetryWait   = 500 * time.Millisecond

	// maxParallelCalls bounds how many parallel calls of one batch execute at
	// once.
	maxParallelCalls = 8
)
