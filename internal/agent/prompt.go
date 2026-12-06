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

//go:embed system_web.md
var systemWebMD string // the embedded system prompt of a web-only session

// buildSystem prepends the run preamble to base: where the model may read and
// write, and what it runs on. An editing session gets the editing rules
// appended.
func buildSystem(base, cwd, scratch, shell string, editable bool, now time.Time) string {
	where := "cwd: (hidden; the user started tau with --no-cwd, so do not look for project files)\n"
	runs := "bash runs here"
	switch {
	case cwd != "" && editable:
		where = fmt.Sprintf("cwd: %s (writable, except .env files and git config and hooks; bash runs here)\n", cwd)
		runs = "for throwaway files"
	case cwd != "":
		where = fmt.Sprintf("cwd: %s (read-only)\n", cwd)
	}

	system := fmt.Sprintf(
		"%sscratch: %s (writable; %s)\nos/arch: %s/%s\ndate: %s\nshell: %s\n\n%s",
		where, scratch, runs, runtime.GOOS, runtime.GOARCH, now.Format("2006-01-02"), shell, base,
	)
	if cwd == "" || !editable {
		return system
	}

	return strings.TrimRight(system, "\n") + "\n\n" + editRules
}

// editRules tell an editing session how its changes reach the files.
const editRules = `Editing:

- The user may ask for edits. Make them with ` + "`edit`" + ` (one exact snippet) and
  ` + "`write`" + ` (a whole file), or with ` + "`bash`" + ` for anything else: formatters,
  codemods, generators, ` + "`mv`" + `, ` + "`rm`" + `. Change only what was asked.
- Changes land on disk at once. After your turn the user sees every file you
  changed and keeps or reverts each one. Do not paste the diff; the user sees
  it. Say in a line or two what you changed.
- Only cwd and scratch are writable. You can commit with git when asked, but
  not change git config or hooks. .env files are read-only.
- Read a file before editing it.
- Check an edit with a build or the tests when it is cheap to; say so if you
  did not.
- A message may start with a [review] block: what the user did with your
  changes. A file sent back with a note is still as you left it; revise it.
`

// buildWebSystem prepends the date to base: a web-only session has no
// directories, shell or files to describe.
func buildWebSystem(base string, now time.Time) string {
	return fmt.Sprintf("date: %s\n\n%s", now.Format("2006-01-02"), base)
}

// noToolsNote overrides the tool rules of the system prompt when the session
// offers no tools.
const noToolsNote = `No tools: the user started tau with --no-tools, so this session has none, whatever the rules above say. Answer from what you know and what the message holds, and follow its instructions on the shape of the answer exactly.`

// webOnlyNote overrides the tool rules of a system prompt from
// TAU_SYSTEM_PROMPT_FILE when the session offers only the web tools.
const webOnlyNote = `Web only: the user started tau with --web, so this session has only ` + "`search`" + ` and ` + "`fetch`" + `, whatever the rules above say. Look things up when the answer needs current or exact facts, and cite the URL an answer rests on.`

// clippedNote tells the model that a continued conversation holds tool
// results its transcript shortened.
const clippedNote = `Resumed session: this conversation was continued from its transcript, which keeps the newest tool results whole but only the head and tail of older ones, marked "[tau: transcript keeps N of M bytes]". Do not rely on a shortened result: re-read the file or rerun the command when you need what it said.`
