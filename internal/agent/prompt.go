package agent

import (
	_ "embed"
	"fmt"
	"runtime"
	"time"
)

//go:embed system.md
var systemMD string // the embedded system prompt

// buildSystem prepends the run preamble to base and appends the available
// skills. The result is computed once per run so every step sends an identical
// prefix.
func buildSystem(base, cwd, shell string, now time.Time, skills []Skill) string {
	return fmt.Sprintf(
		"cwd: %s\nos/arch: %s/%s\ndate: %s\nshell: %s\n\n%s%s",
		cwd, runtime.GOOS, runtime.GOARCH, now.Format("2006-01-02"), shell, base, skillSection(skills),
	)
}
