package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/files"
)

// maxMentionRows bounds the menu, so a broad @ query cannot push the prompt
// off the screen.
const maxMentionRows = 6

// mentionMenu completes the @path under the cursor: the working directory's
// files, matched fuzzily, or the entries of the directory a ~/, / or ../ path
// is in.
type mentionMenu struct {
	// sel is the highlighted row.
	sel int
	// files is the working directory's file list, loaded once a mention starts
	// and kept while it lasts.
	files   []string
	loading bool
	request uint64
	cancel  context.CancelFunc
	// active reports a mention under the cursor at the last edit, so a new one
	// reloads the list.
	active bool
	// dismissed hides the menu until the mention is edited; dismissedQuery is
	// the query it was dismissed at, which may be empty for a bare @.
	dismissed      bool
	dismissedQuery string
}

// filesListedMsg is the working directory's file list for one request.
type filesListedMsg struct {
	request uint64
	files   []string
}

// mention is the @token the cursor sits in.
func (m *model) mention() (files.Mention, bool) {
	return files.At(m.input.Value(), m.input.Line(), m.input.Column())
}

// mentionItems is what the menu offers for the token under the cursor.
func (m *model) mentionItems() []string {
	mt, ok := m.mention()
	if !ok || m.mentions.dismissed && m.mentions.dismissedQuery == mt.Query {
		return nil
	}
	if files.Walks(mt.Query) {
		return files.Browse(mt.Query)
	}
	if m.mentions.loading {
		return nil
	}

	return files.Match(mt.Query, m.mentions.files)
}

// afterEdit starts loading the file list when the cursor enters a mention and
// forgets it when the cursor leaves one.
func (m *model) afterEdit(before string) tea.Cmd {
	_, ok := m.mention()
	if m.input.Value() != before {
		m.mentions.sel = 0
		m.mentions.dismissed = false
		m.commands.sel = 0
	}
	switch {
	case !ok:
		m.stopListing()
		m.mentions.active = false
		return nil
	case m.mentions.active:
		return nil
	}
	m.mentions.active = true
	m.stopListing()
	m.mentions.request++
	m.mentions.loading = true
	ctx, cancel := context.WithCancel(m.ctx)
	m.mentions.cancel = cancel
	request := m.mentions.request

	return func() tea.Msg {
		defer cancel()
		return filesListedMsg{request: request, files: files.List(ctx, ".")}
	}
}

// acceptFiles takes a file list that belongs to the request still current.
func (m *model) acceptFiles(msg filesListedMsg) {
	if !m.mentions.loading || msg.request != m.mentions.request {
		return
	}
	m.mentions.files = msg.files
	m.mentions.loading = false
	m.mentions.cancel = nil
}

func (m *model) stopListing() {
	if m.mentions.cancel != nil {
		m.mentions.cancel()
		m.mentions.cancel = nil
	}
	if m.mentions.loading {
		m.mentions.request++
		m.mentions.loading = false
	}
}

// mentionKey handles a key the menu claims, and reports whether it did.
func (m *model) mentionKey(key string) bool {
	items := m.mentionItems()
	if len(items) == 0 {
		return false
	}
	sel := clamp(m.mentions.sel, 0, len(items)-1)
	switch key {
	case "up", "ctrl+p":
		m.mentions.sel = (sel - 1 + len(items)) % len(items)
	case "down", "ctrl+n":
		m.mentions.sel = (sel + 1) % len(items)
	case "tab", "enter":
		mt, _ := m.mention()
		// Enter sends the prompt once the mention already reads as the choice.
		if key == "enter" && mt.Query == items[sel] {
			return false
		}
		value, line, col := files.Replace(m.input.Value(), mt, "@"+items[sel])
		m.setInput(value, line, col)
		m.mentions.sel = 0
	case "esc":
		mt, _ := m.mention()
		m.mentions.dismissed = true
		m.mentions.dismissedQuery = mt.Query
	default:
		return false
	}

	return true
}

// setInput replaces the prompt's value and puts the cursor at line and column.
func (m *model) setInput(value string, line, col int) {
	m.input.SetValue(value)
	for m.input.Line() > 0 {
		m.input.CursorUp()
	}
	m.input.CursorStart()
	for m.input.Line() < line {
		m.input.CursorDown()
	}
	m.input.SetCursorColumn(col)
}

// mentionView is the menu drawn under the prompt.
func (m *model) mentionView() string {
	if mt, ok := m.mention(); ok && m.mentions.loading && !files.Walks(mt.Query) {
		return styleIndicator.Render("  listing files…")
	}
	items := m.mentionItems()
	if len(items) == 0 {
		return ""
	}

	rows := make([]menuRow, len(items))
	for i, item := range items {
		rows[i] = menuRow{name: item}
	}

	return menuView(rows, m.mentions.sel, m.width)
}

// menuRow is one choice in a completion menu: what it inserts, a short tag
// that sets it apart from its neighbours, and what it does.
type menuRow struct {
	name, tag, description string
}

// menuView draws a completion menu: at most maxMentionRows rows around the
// highlighted one, with the tags and descriptions of the rows shown lined up
// in columns.
func menuView(rows []menuRow, sel, width int) string {
	sel = clamp(sel, 0, len(rows)-1)
	start := max(0, sel-maxMentionRows+1)
	end := min(len(rows), start+maxMentionRows)

	nameWidth, tagWidth := 0, 0
	for _, r := range rows[start:end] {
		nameWidth = max(nameWidth, ansi.StringWidth(r.name))
		tagWidth = max(tagWidth, ansi.StringWidth(r.tag))
	}

	lines := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		r := rows[i]
		line := strings.Repeat(" ", len(markSelect)) + styleIndicator.Render(r.name)
		if i == sel {
			line = styleQuestionMark.Render(markSelect) + styleQuestion.Render(r.name)
		}
		if tagWidth > 0 || r.description != "" {
			line += strings.Repeat(" ", nameWidth-ansi.StringWidth(r.name)+2)
		}
		if tagWidth > 0 {
			line += styleMenuTag.Render(r.tag) + strings.Repeat(" ", tagWidth-ansi.StringWidth(r.tag)+2)
		}
		line += styleCallArgs.Render(r.description)
		lines = append(lines, strings.TrimRight(ansi.Truncate(line, max(1, width), "…"), " "))
	}
	if more := len(rows) - end; more > 0 {
		lines = append(lines, styleIndicator.Render("  ..."))
	}

	return strings.Join(lines, "\n")
}

func clamp(v, lo, hi int) int { //nolint:unparam // a general clamp
	return max(lo, min(v, hi))
}
