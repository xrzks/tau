package agent

import (
	_ "embed"
	"fmt"
	"runtime"
	"time"
)

//go:embed system.md
var systemMD string // the embedded system prompt

// buildSystem prepends the run preamble to base and appends the session's
// posture and the available skills. The result is computed once per run so
// every step sends an identical prefix; /ro cannot be flipped mid-run.
func buildSystem(base, cwd, shell string, now time.Time, skills []Skill, readOnly bool) string {
	return fmt.Sprintf(
		"cwd: %s\nos/arch: %s/%s\ndate: %s\nshell: %s\n\n%s%s%s",
		cwd, runtime.GOOS, runtime.GOARCH, now.Format("2006-01-02"), shell, base, readOnlySection(readOnly), skillSection(skills),
	)
}

// readOnlySection tells the model the session is read-only. The tools are
// withheld and bash is sandboxed, but a model that is not told spends turns
// trying to write and reporting sandbox errors instead of planning. It returns
// "" in write mode, so a writable run carries no extra instructions.
func readOnlySection(readOnly bool) string {
	if !readOnly {
		return ""
	}

	return "\n\n# Read-only mode\n\n" +
		"This session is read-only. `write` and `edit` are not available, and every\n" +
		"`bash` command runs in a sandbox whose filesystem is read-only, so commands\n" +
		"that write fail. Do not try to change files: inspect and plan instead, and\n" +
		"tell the user the mode is on when a task needs changes.\n"
}
