package agent

import (
	_ "embed"
	"fmt"
	"runtime"
	"time"
)

//go:embed system.md
var systemMD string // the embedded system prompt

// buildSystem prepends the run preamble to base: where the model may read and
// write, and what it runs on.
func buildSystem(base, cwd, scratch, shell string, now time.Time) string {
	where := "cwd: (hidden; the user started tau with --no-cwd, so do not look for project files)\n"
	if cwd != "" {
		where = fmt.Sprintf("cwd: %s (read-only)\n", cwd)
	}

	return fmt.Sprintf(
		"%sscratch: %s (writable; bash runs here)\nos/arch: %s/%s\ndate: %s\nshell: %s\n\n%s",
		where, scratch, runtime.GOOS, runtime.GOARCH, now.Format("2006-01-02"), shell, base,
	)
}
