package agent

import (
	_ "embed"
	"fmt"
	"runtime"
	"strings"
	"time"
)

//go:embed system.md
var systemMD string // the embedded system prompt

// Review modes: when the user sees the changes the model stages.
const (
	// ReviewEnd reviews every pending change once the turn ends.
	ReviewEnd = "end"
	// ReviewEach reviews each change as soon as it is staged.
	ReviewEach = "each"
)

// buildSystem prepends the run preamble to base: where the model may read and
// write, and what it runs on. review is the review mode, or empty when the
// session cannot edit; an editing session gets the editing rules appended.
func buildSystem(base, cwd, scratch, shell, review string, now time.Time) string {
	where := "cwd: (hidden; the user started tau with --no-cwd, so do not look for project files)\n"
	switch {
	case cwd != "" && review != "":
		where = fmt.Sprintf("cwd: %s (editable; changes are staged for the user's approval)\n", cwd)
	case cwd != "":
		where = fmt.Sprintf("cwd: %s (read-only)\n", cwd)
	}

	system := fmt.Sprintf(
		"%sscratch: %s (writable; bash runs here)\nos/arch: %s/%s\ndate: %s\nshell: %s\n\n%s",
		where, scratch, runtime.GOOS, runtime.GOARCH, now.Format("2006-01-02"), shell, base,
	)
	if cwd == "" || review == "" {
		return system
	}
	when := "after your turn ends"
	if review == ReviewEach {
		when = "as each call stages it; the call's result says what they decided"
	}

	return strings.TrimRight(system, "\n") + "\n\n" + strings.ReplaceAll(editRules, "{when}", when)
}

// editRules tell an editing session how its changes reach the files.
const editRules = `Editing:

- The user may ask for small edits. Make them with ` + "`edit`" + ` (one exact
  snippet), ` + "`replace`" + ` (the same change across files), ` + "`write`" + ` (a
  whole file), ` + "`delete`" + ` and ` + "`move`" + `. Change only what was asked.
- Nothing is written when you call them: each change is staged, and the user
  approves, rejects or sends back each file {when}. Do not paste the diff; the
  user sees it. Say in a line or two what you changed.
- You can edit files under cwd and paths the user named with ` + "`@path`" + `. For
  anything else, ask the user to mention it.
- Read a file before editing it, unless the change is a mechanical ` + "`replace`" + `.
  ` + "`read`" + ` shows your pending changes; ` + "`grep`" + `, ` + "`glob`" + ` and ` + "`bash`" + ` see the files
  on disk.
- To produce a file with a command, such as a formatter or jq, run it on a copy
  in scratch and stage the result with ` + "`write`" + ` and ` + "`from`" + `.
- Do not build or run tests to check an edit unless asked.
- A message may start with a [review] block: what the user did with your
  pending changes. Revise a file sent back with a note by editing it again; its
  pending change is still staged.
`
