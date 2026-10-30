package tui

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	cmd "github.com/xrzks/tau/internal/command"
)

// composer is the prompt and the menu above it: the text, the highlighted
// completion row, and the file snapshot the @picker shows. It knows nothing
// about the run, so a run's lifecycle cannot change the prompt behind its
// back.
type composer struct {
	input textarea.Model
	// comp is the highlighted row of the completion menu.
	comp int

	// files is an asynchronously loaded snapshot for the current @mention.
	files        []string
	filesPhase   filePhase
	filesRequest uint64
	filesCancel  context.CancelFunc
}

func newComposer() composer {
	in := textarea.New()
	in.Prompt = ""
	in.ShowLineNumbers = false
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = 6
	in.MaxContentHeight = 10000
	in.SetVirtualCursor(false)
	in.SetStyles(inputStyles())
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
	in.Focus()

	return composer{input: in}
}

func (c *composer) value() string { return c.input.Value() }

// reset clears the prompt and its completion highlight.
func (c *composer) reset() {
	c.input.Reset()
	c.comp = 0
}

// resetHighlight reopens the menu from the top after an edit.
func (c *composer) resetHighlight() { c.comp = 0 }

func (c *composer) insert(text string) {
	c.input.InsertString(text)
	c.comp = 0
}

// update forwards a message to the textarea.
func (c *composer) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)

	return cmd
}

func (c *composer) setWidth(width int) { c.input.SetWidth(width) }

func (c *composer) focus() { c.input.Focus() }

func (c *composer) blur() { c.input.Blur() }

// lines is the prompt as it will be drawn, which is what layout spends rows
// on. The textarea's own Height() is not the same thing.
func (c *composer) lines() []string { return strings.Split(c.input.View(), "\n") }

func (c *composer) cursor() *tea.Cursor { return c.input.Cursor() }

// completionKind distinguishes the two things the menu can offer: a command
// name or a path from the working directory.
type completionKind int

const (
	completionCommand completionKind = iota
	completionSkill
	completionFile
)

// completion is one row of the menu.
type completion struct {
	name string
	desc string
	kind completionKind
}

// completions is the menu's contents: files while the cursor sits in an
// @mention, skills after /skill:, the mode /ro would switch, and commands while
// the prompt is being typed as a command name.
func (c *composer) completions(skills []agent.Skill, ro completion) []completion {
	if mt, ok := c.mention(); ok {
		return c.fileCompletions(mt.Query)
	}
	if prefix, ok := c.skillPrefix(); ok {
		return c.skillCompletions(prefix, skills)
	}
	if query, ok := cmd.RoPrefix(c.input.Value()); ok {
		if ro.name == "" || !strings.HasPrefix(ro.name, "ro:"+query) {
			return nil
		}

		return []completion{ro}
	}
	prefix, ok := cmd.Prefix(c.input.Value())
	if !ok {
		return nil
	}

	specs := cmd.Match(prefix, cmd.List)
	out := make([]completion, len(specs))
	for i, spec := range specs {
		out[i] = completion{name: spec.Name, desc: spec.Desc, kind: completionCommand}
	}

	return out
}

// selectedCompletion is the highlighted match, or false when the menu is
// closed. The index is clamped so a shorter match list never drops the
// highlight.
func (c *composer) selectedCompletion(matches []completion) (completion, bool) {
	if len(matches) == 0 {
		return completion{}, false
	}

	return matches[clamp(c.comp, 0, len(matches)-1)], true
}

// acceptCompletion replaces what the menu completed with the selected item: a
// partial command or skill name becomes the exact name, and an @mention
// becomes the file's path. It reports whether a completion was accepted.
func (c *composer) acceptCompletion(matches []completion) bool {
	item, ok := c.selectedCompletion(matches)
	if !ok {
		return false
	}

	switch item.kind {
	case completionCommand:
		c.input.SetValue("/" + item.name)
	case completionSkill:
		c.input.SetValue("/skill:" + item.name)
	case completionFile:
		mt, ok := c.mention()
		if !ok {
			return false
		}
		c.replaceMention(mt, "@"+item.name)
	}
	c.comp = 0

	return true
}

// moveCompletion moves the highlight across n matches, wrapping at both ends.
func (c *composer) moveCompletion(delta, n int) bool {
	if n == 0 {
		return false
	}
	c.comp = ((c.comp+delta)%n + n) % n

	return true
}

// maxCompletionRows bounds the menu so a broad @ query cannot push the prompt
// off the screen. The window follows the highlight.
const maxCompletionRows = 8

// menuLines renders the menu directly under the rule that opens the input
// area, above the prompt. The highlighted row
// takes a marker, which keeps the selection readable without colour; the name
// and description carry the rest.
func (c *composer) menuLines(width int, matches []completion) []string {
	if c.filesLoading() {
		return []string{padWith(styleCompletionDesc.Render("  Loading files..."), width, styleBase)}
	}
	if len(matches) == 0 {
		return nil
	}
	sel := clamp(c.comp, 0, len(matches)-1)

	start := 0
	if sel >= maxCompletionRows {
		start = sel - maxCompletionRows + 1
	}
	end := min(len(matches), start+maxCompletionRows)

	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		item := matches[i]
		mark := "  "
		if i == sel {
			mark = styleCompletionMark.Render("› ")
		}
		name := item.name
		if item.kind == completionCommand {
			name = "/" + name
		}
		line := mark + styleCompletionName.Render(name)
		if item.desc != "" {
			line += "  " + styleCompletionDesc.Render(item.desc)
		}
		lines = append(lines, padWith(line, width, styleBase))
	}

	return lines
}

// skillPrefix is the skill name being typed after "/skill:".
func (c *composer) skillPrefix() (string, bool) {
	return cmd.SkillPrefix(c.input.Value())
}

// skillCompletions filters skill names by prefix.
func (c *composer) skillCompletions(prefix string, skills []agent.Skill) []completion {
	var out []completion
	for _, s := range skills {
		if strings.HasPrefix(s.Name, prefix) {
			out = append(out, completion{name: s.Name, desc: s.Description, kind: completionSkill})
		}
	}

	return out
}
