package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/change"
)

// Panel layout: at most listRows files are listed at once, and the diff gets at
// least minDiffRows however small the terminal.
const (
	listRows    = 8
	minDiffRows = 3
	// fallbackHeight is used before the terminal has reported its size.
	fallbackHeight = 24
)

// reviewPane is the panel /changes opens: the changed files in a list, the
// selected file's diff under it, and keys that decide each file. It lives in
// the transcript's place, so only what became of each file reaches it.
type reviewPane struct {
	open bool
	// paths are the files still to decide, in the order they were changed.
	paths []string
	// sel is the selected file, and scroll the first diff row shown.
	sel, scroll int
	// diff is the selected file's diff, one styled row per line.
	diff []string
	// noting reports the note input in place of the key help.
	noting bool
	note   textinput.Model
	// verdicts are what the model is told, one line per file.
	verdicts []string
	// sentBack counts files returned with a note.
	sentBack int
}

// clear drops the review and everything bound to it.
func (p *reviewPane) clear() {
	*p = reviewPane{}
}

// openChanges opens the panel on every file waiting for a decision.
func (m *model) openChanges() tea.Cmd {
	if m.opts.Changes == nil {
		m.print(noteLine("this session cannot edit"), "")
		return nil
	}
	var paths []string
	for _, c := range m.opts.Changes.Pending() {
		paths = append(paths, c.Path)
	}
	if len(paths) == 0 {
		m.print(noteLine("no changes to review"), "")
		return nil
	}
	m.flushAnswer()
	m.review = reviewPane{open: true, paths: paths}
	m.input.Blur()

	return m.selectFile(0)
}

// selectFile shows the file at i, first dropping files that are no longer
// pending, and ends the review when none is left.
func (m *model) selectFile(i int) tea.Cmd {
	live := m.review.paths[:0]
	for _, p := range m.review.paths {
		if _, ok := m.opts.Changes.Get(p); ok {
			live = append(live, p)
		}
	}
	m.review.paths = live
	if len(live) == 0 {
		return m.finishReview()
	}
	m.review.sel = min(max(0, i), len(live)-1)
	m.review.scroll = 0
	m.review.diff = nil
	if c, ok := m.opts.Changes.Get(live[m.review.sel]); ok {
		m.review.diff = m.diffRows(c)
	}

	return nil
}

// diffRows is one file's diff, styled, without the file headers the list
// already gives.
func (m *model) diffRows(c change.Change) []string {
	if c.Unreadable != "" {
		return []string{styleIndicator.Render(printable(c.Unreadable))}
	}
	var rows []string
	for _, line := range diffBody(m.opts.Changes.Diff(c)) {
		rows = append(rows, styleDiffLine(line))
	}

	return rows
}

// diffBody is a diff without its file headers.
func diffBody(diff string) []string {
	var out []string
	inHunks := false
	for _, line := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		if strings.HasPrefix(line, "@@") {
			inHunks = true
		}
		if inHunks {
			out = append(out, line)
		}
	}

	return out
}

// styleDiffLine colours one diff line by what it does. The line is a file's
// content, so its control characters are dropped before it is styled.
func styleDiffLine(line string) string {
	line = printable(strings.ReplaceAll(line, "\t", "    "))
	switch {
	case strings.HasPrefix(line, "@@"):
		return styleDiffHunk.Render(line)
	case strings.HasPrefix(line, "+"):
		return styleDiffAdd.Render(line)
	case strings.HasPrefix(line, "-"):
		return styleDiffDel.Render(line)
	}

	return styleDiffContext.Render(line)
}

// reviewKey routes one key while the panel is open.
func (m *model) reviewKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.review.noting {
		switch msg.String() {
		case "enter":
			return m.decide(verdictSendBack, strings.TrimSpace(m.review.note.Value()))
		case "esc":
			m.review.noting = false
			return nil
		case "ctrl+c":
			return m.interruptReview()
		}
		var cmd tea.Cmd
		m.review.note, cmd = m.review.note.Update(msg)
		return cmd
	}

	page := max(1, m.diffHeight()/2)
	switch msg.String() {
	case "up", "k":
		return m.selectFile(m.review.sel - 1)
	case "down", "j", "tab":
		return m.selectFile(m.review.sel + 1)
	case "pgdown", "ctrl+d", "space":
		m.scrollDiff(page)
	case "pgup", "ctrl+u":
		m.scrollDiff(-page)
	case "y":
		return m.decide(verdictKeep, "")
	case "n":
		return m.decide(verdictRevert, "")
	case "r":
		m.review.noting = true
		m.review.note = newNoteInput(m.width)
		return m.review.note.Focus()
	case "a":
		return m.keepAll()
	case "esc", "q":
		return m.stopReview()
	case "ctrl+c":
		return m.interruptReview()
	}

	return nil
}

// scrollDiff moves the diff by n rows, keeping its last row at the bottom.
func (m *model) scrollDiff(n int) {
	last := max(0, len(m.review.diff)-m.diffHeight())
	m.review.scroll = min(max(0, m.review.scroll+n), last)
}

// interruptReview closes the panel and, like ctrl+c anywhere else, stops the
// run in flight.
func (m *model) interruptReview() tea.Cmd {
	cmd := m.stopReview()
	m.run.interrupt()

	return cmd
}

// newNoteInput is the one-line input for a note on a file sent back.
func newNoteInput(width int) textinput.Model {
	in := textinput.New()
	in.Prompt = "note › "
	in.Placeholder = "what to change (optional)"
	in.CharLimit = 2000
	in.SetWidth(max(10, width-len(in.Prompt)-1))

	return in
}

// verdict is one decision about a file.
type verdict int

const (
	verdictKeep verdict = iota
	verdictRevert
	verdictSendBack
)

// decide acts on the selected file and moves to the next.
func (m *model) decide(v verdict, note string) tea.Cmd {
	sel := m.review.sel
	path := m.review.paths[sel]
	name := m.opts.Changes.Display(path)
	switch v {
	case verdictKeep:
		m.keepOne(path)
	case verdictRevert:
		if err := m.opts.Changes.Revert(path); err != nil {
			m.print(errorLine("not reverted " + name + ": " + err.Error()))
			m.review.verdicts = append(m.review.verdicts, "- "+name+": the user tried to revert it, but it "+err.Error())
			// A file that cannot be reverted would only come back at every
			// review: it is the user's now.
			m.opts.Changes.Keep(path)
			break
		}
		m.print(noteLine("reverted " + name))
		m.review.verdicts = append(m.review.verdicts, "- "+name+": reverted")
	case verdictSendBack:
		// The change stays pending, so the model revises it rather than
		// starting over.
		m.review.sentBack++
		line := "- " + name + ": sent back"
		shown := "sent back " + name
		if note != "" {
			line += ": " + note
			shown += ": " + note
		}
		m.print(noteLine(shown))
		m.review.verdicts = append(m.review.verdicts, line)
	}
	m.review.noting = false
	m.review.paths = append(m.review.paths[:sel:sel], m.review.paths[sel+1:]...)

	return m.selectFile(sel)
}

// keepAll keeps every file still in the panel.
func (m *model) keepAll() tea.Cmd {
	for _, path := range m.review.paths {
		m.keepOne(path)
	}
	m.review.paths = nil

	return m.finishReview()
}

// keepOne keeps path's change and says so, on screen and in the verdicts.
func (m *model) keepOne(path string) {
	name := m.opts.Changes.Display(path)
	m.opts.Changes.Keep(path)
	m.print(styleApplied.Render(markKept) + styleNoteText.Render("kept "+printable(name)))
	m.review.verdicts = append(m.review.verdicts, "- "+name+": kept")
}

// stopReview closes the panel early. Undecided files stay pending for the next
// /changes; the model hears of them only when the user decided something else.
func (m *model) stopReview() tea.Cmd {
	if len(m.review.verdicts) > 0 {
		for _, path := range m.review.paths {
			m.review.verdicts = append(m.review.verdicts, "- "+m.opts.Changes.Display(path)+": the user has not decided yet")
		}
	}
	m.review.paths = nil

	return m.finishReview()
}

// finishReview keeps the verdicts for the model's next turn: at once when
// files were sent back, with the user's next question otherwise.
func (m *model) finishReview() tea.Cmd {
	text := strings.Join(m.review.verdicts, "\n")
	sentBack, decided := m.review.sentBack, len(m.review.verdicts) > 0
	m.review.clear()
	if decided {
		m.print("")
	}
	m.input.Focus()
	if text == "" {
		return nil
	}
	report := reviewOpen + "\n" + text + "\n" + reviewClose
	if sentBack == 0 {
		m.report = report
		return nil
	}
	m.print(noteLine(fmt.Sprintf("revising %d %s", sentBack, plural(sentBack, "file", "files"))), "")

	return m.startRun(report + "\n" + reviseAsk)
}

// The review's verdicts reach the model as a block ahead of the question, and
// a send-back as that block and reviseAsk alone.
const (
	reviewOpen  = "[review]"
	reviewClose = "[/review]"
	reviseAsk   = "Revise the files sent back; they are as you left them."
)

// stripReview is a question as the user typed it: without the review block tau
// put ahead of it, or empty for a send-back, which the user typed nothing for.
func stripReview(text string) string {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, reviewOpen+"\n") {
		return text
	}
	_, rest, ok := strings.Cut(text, "\n"+reviewClose)
	if !ok {
		return text
	}
	rest = strings.TrimSpace(rest)
	if rest == reviseAsk {
		return ""
	}

	return rest
}

// pendingLine is the reminder under an idle prompt that changes wait for a
// decision, or empty when none do.
func (m *model) pendingLine() string {
	if m.opts.Changes == nil {
		return ""
	}
	n := m.opts.Changes.Len()
	if n == 0 {
		return ""
	}
	line := styleApplied.Render(markPending) +
		styleNoteText.Render(fmt.Sprintf("%d changed %s", n, plural(n, "file", "files"))) +
		styleIndicator.Render(" · /changes to keep or revert")

	return ansi.Truncate(line, max(1, m.width), "…")
}

// panelHeight is the rows the panel may take: the whole screen.
func (m *model) panelHeight() int {
	return m.screenHeight()
}

// shownFiles is how many rows the file list takes.
func (m *model) shownFiles() int {
	return min(len(m.review.paths), listRows)
}

// diffHeight is the rows left for the diff once the header, the list, the two
// rules and the footer are drawn.
func (m *model) diffHeight() int {
	footer := 1
	if m.review.noting {
		footer = 2
	}

	return max(minDiffRows, m.panelHeight()-1-m.shownFiles()-2-footer)
}

// reviewView draws the panel: a header, the file list, the selected file's
// diff between two rules, and the keys or the note being typed.
func (m *model) reviewView() string {
	p := &m.review
	if len(p.paths) == 0 {
		return ""
	}
	width := m.renderWidth()
	set := m.opts.Changes

	n := len(p.paths)
	head := styleAskLabel.Render("changed files") +
		styleIndicator.Render(fmt.Sprintf(" · %d %s", n, plural(n, "file", "files")))
	rows := []string{head}

	// The list scrolls to keep the selection in view.
	shown := m.shownFiles()
	first := min(max(0, p.sel-shown/2), n-shown)
	for i := first; i < first+shown; i++ {
		rows = append(rows, m.fileRow(p.paths[i], i == p.sel))
	}

	height := m.diffHeight()
	end := min(len(p.diff), p.scroll+height)
	rule := strings.Repeat(".", width)
	if len(p.diff) > height {
		pos := fmt.Sprintf(" %d–%d of %d ", p.scroll+1, end, len(p.diff))
		rule = ".." + pos + strings.Repeat(".", max(0, width-2-len([]rune(pos))))
	}
	rows = append(rows, styleMdRule.Render(rule))
	rows = append(rows, p.diff[p.scroll:end]...)
	rows = append(rows, styleMdRule.Render(strings.Repeat(".", width)))

	if p.noting {
		rows = append(rows,
			styleAskLabel.Render("send back "+printable(set.Display(p.paths[p.sel])))+"  "+styleIndicator.Render("enter send · esc back"),
			p.note.View())
	} else {
		rows = append(rows, styleIndicator.Render("y keep · n revert · r send back · a keep all · ↑↓ file · pgdn/pgup scroll · esc close"))
	}

	for i, row := range rows {
		rows[i] = ansi.Truncate(row, width, "…")
	}

	return strings.Join(rows, "\n")
}

// fileRow is one file in the list: its kind, its name and how much it changes.
func (m *model) fileRow(path string, selected bool) string {
	set := m.opts.Changes
	c, ok := set.Get(path)
	if !ok {
		return ""
	}
	// A file name is anything the model or a command chose to write.
	display := printable(set.Display(path))
	mark, name := strings.Repeat(" ", len(markSelect)), styleNoteText.Render(display)
	if selected {
		mark, name = styleQuestionMark.Render(markSelect), styleQuestion.Render(display)
	}
	added, removed := change.Stat(c)

	return mark + styleKind(c.Kind()) + " " + name + "  " +
		styleDiffAdd.Render(fmt.Sprintf("+%d", added)) + " " + styleDiffDel.Render(fmt.Sprintf("-%d", removed))
}

// styleKind colours a change's one-letter kind.
func styleKind(kind string) string {
	switch kind {
	case "A":
		return styleDiffAdd.Render(kind)
	case "D":
		return styleDiffDel.Render(kind)
	}

	return styleDiffHunk.Render(kind)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}
