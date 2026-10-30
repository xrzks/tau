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

// readOnlyBody is what the model is told whenever the session is read-only,
// whether it learns it from the system prompt or from a /ro flip.
const readOnlyBody = "This session is read-only. `write` and `edit` are not available, and every\n" +
	"`bash` command runs in a sandbox whose filesystem is read-only, so commands\n" +
	"that write fail. Do not try to change files: inspect and plan instead, and\n" +
	"tell the user the mode is on when a task needs changes. If the user asks you\n" +
	"to implement, fix or otherwise change something, refuse and say the session\n" +
	"is read-only; you may still explain what you would change. If you decide you\n" +
	"cannot achieve the task at all in this mode, stop and report why instead of\n" +
	"continuing to try.\n"

// readOnlySection tells the model the session is read-only. The tools are
// withheld and bash is sandboxed, but a model that is not told spends turns
// trying to write and reporting sandbox errors instead of planning. It returns
// "" in write mode, so a writable run carries no extra instructions.
func readOnlySection(readOnly bool) string {
	if !readOnly {
		return ""
	}

	return "\n\n# Read-only mode\n\n" + readOnlyBody
}

// modeNote is the system message a /ro flip appends to the transcript. The
// system prompt carries the posture too, but it is rebuilt per run and a model
// does not re-read it between turns: a switch that leaves no message is one the
// model never notices once the conversation is under way, and it keeps planning
// writes it can no longer make.
func modeNote(readOnly bool) string {
	if readOnly {
		return "Read-only mode is now on.\n\n" + readOnlyBody
	}

	return "Read-only mode is now off. `write`, `edit` and unsandboxed `bash` are\navailable again.\n"
}
