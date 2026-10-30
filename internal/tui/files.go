package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/files"
)

// filePhase is the discovery snapshot's lifecycle, independent of request identity.
type filePhase uint8

const (
	filesUnloaded filePhase = iota
	filesLoading
	filesLoaded
)

// mention is the @token the cursor sits in, parsed by the files package.
type mention = files.Mention

// mention finds the @token around the cursor.
func (c *composer) mention() (mention, bool) {
	return files.At(c.input.Value(), c.input.Line(), c.input.Column())
}

// fileCompletions is the menu's contents inside an @mention.
func (c *composer) fileCompletions(query string) []completion {
	if c.filesPhase != filesLoaded {
		return nil
	}
	matches := files.Match(query, c.files)
	out := make([]completion, len(matches))
	for i, path := range matches {
		out[i] = completion{name: path, kind: completionFile}
	}

	return out
}

// filesListedMsg is applied only if it belongs to the current picker request.
// A closed or reopened picker must not receive an older scan's results.
type filesListedMsg struct {
	request uint64
	files   []string
}

// acceptFiles applies a scan result that belongs to the picker request that is
// still current.
func (c *composer) acceptFiles(msg filesListedMsg) {
	if c.filesPhase != filesLoading || msg.request != c.filesRequest {
		return
	}
	c.files = msg.files
	c.filesPhase = filesLoaded
	c.filesCancel = nil
	c.comp = 0
}

// refreshFiles schedules discovery when entering a mention or editing it
// back to a bare @. Query edits reuse the in-flight request or loaded snapshot.
// No filesystem work happens here or while rendering the menu.
func (c *composer) refreshFiles(parent context.Context, previousValue string, wasMention bool) tea.Cmd {
	mt, ok := c.mention()
	if !ok {
		c.cancelFiles()
		return nil
	}
	refresh := !wasMention || (c.input.Value() != previousValue && mt.Query == "")
	if !refresh && c.filesPhase != filesUnloaded {
		return nil
	}

	c.cancelFiles()
	c.filesRequest++
	c.filesPhase = filesLoading
	c.files = nil
	ctx, cancel := context.WithCancel(parent)
	c.filesCancel = cancel
	request := c.filesRequest

	return func() tea.Msg {
		defer cancel()
		return filesListedMsg{request: request, files: files.List(ctx, ".")}
	}
}

func (c *composer) cancelFiles() {
	if c.filesCancel != nil {
		c.filesCancel()
		c.filesCancel = nil
	}
	if c.filesPhase == filesLoading {
		c.filesRequest++
		c.filesPhase = filesUnloaded
	}
}

// filesLoading reports whether the picker is waiting on a scan.
func (c *composer) filesLoading() bool {
	_, ok := c.mention()

	return ok && c.filesPhase == filesLoading
}

// replaceMention puts text in place of an @token and leaves the cursor after
// it.
func (c *composer) replaceMention(mt mention, text string) {
	value, line, col := files.Replace(c.input.Value(), mt, text)
	if value == c.input.Value() {
		return
	}
	c.setValue(value, line, col)
}

// setValue replaces the prompt's value and puts the cursor at line and column.
// SetValue leaves the cursor at the end, and the textarea only moves it by
// line, so the position is restored from the top.
func (c *composer) setValue(value string, line, col int) {
	c.input.SetValue(value)
	for c.input.Line() > 0 {
		c.input.CursorUp()
	}
	c.input.CursorStart()
	for c.input.Line() < line {
		c.input.CursorDown()
	}
	c.input.SetCursorColumn(col)
}
