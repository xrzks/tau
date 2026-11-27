package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// Rose Pine Moon.
const (
	hexBase          = "#232136"
	hexOverlay       = "#393552"
	hexMuted         = "#6e6a86"
	hexSubtle        = "#908caa"
	hexText          = "#e0def4"
	hexLove          = "#eb6f92"
	hexRose          = "#ea9a97"
	hexPine          = "#3e8fb0"
	hexFoam          = "#9ccfd8"
	hexIris          = "#c4a7e7"
	hexHighlightHigh = "#56526e"
)

var (
	colBase          = lipgloss.Color(hexBase)
	colOverlay       = lipgloss.Color(hexOverlay)
	colMuted         = lipgloss.Color(hexMuted)
	colSubtle        = lipgloss.Color(hexSubtle)
	colText          = lipgloss.Color(hexText)
	colLove          = lipgloss.Color(hexLove)
	colRose          = lipgloss.Color(hexRose)
	colFoam          = lipgloss.Color(hexFoam)
	colIris          = lipgloss.Color(hexIris)
	colHighlightHigh = lipgloss.Color(hexHighlightHigh)
)

// Styles set a foreground but no background, so the terminal's own background
// shows through instead of the theme's base.
var (
	// A question is echoed into the transcript brighter than the answer's
	// chrome, so the eye finds where each exchange starts.
	styleQuestionMark = lipgloss.NewStyle().Foreground(colText).Bold(true)
	styleQuestion     = lipgloss.NewStyle().Foreground(colText).Bold(true)

	styleNoticeMark = lipgloss.NewStyle().Foreground(colLove)
	styleNoticeText = lipgloss.NewStyle().Foreground(colRose)

	// A note says what the session is doing, not that something failed, so it
	// stays quiet next to the notice above.
	styleNoteMark = lipgloss.NewStyle().Foreground(colMuted)
	styleNoteText = lipgloss.NewStyle().Foreground(colSubtle)

	// A tool call is chrome around the answer: its name stands out from what
	// it was called with, and both stay quieter than the answer itself.
	styleCallMark = lipgloss.NewStyle().Foreground(colSubtle)
	styleCallName = lipgloss.NewStyle().Foreground(colSubtle).Bold(true)
	styleCallArgs = lipgloss.NewStyle().Foreground(colMuted)

	// A menu tag, such as skill, sorts the rows without competing with them.
	styleMenuTag = lipgloss.NewStyle().Foreground(colMuted).Italic(true)

	// The Markdown rule is the one piece glamour cannot draw to the full
	// width, so renderMarkdown fills it in.
	styleMdRule = lipgloss.NewStyle().Foreground(colOverlay)

	// A formula set on lines of its own is laid out by renderMarkdown too, in
	// the answer's own colour.
	styleMath = lipgloss.NewStyle().Foreground(colText)
)

// Chrome styles: the status line and the form.
var (
	styleIndicator = lipgloss.NewStyle().Foreground(colSubtle)
	// styleStalled dims the frozen spinner, so a stalled run cannot be read as
	// one that is still working.
	styleStalled = lipgloss.NewStyle().Foreground(colMuted).Faint(true)
	// styleMeterWarn marks a context close to full at the end of the prompt.
	styleMeterWarn = lipgloss.NewStyle().Foreground(colRose)
	styleAskLabel  = lipgloss.NewStyle().Foreground(colText).Bold(true).Underline(true)
)

// Review styles: a file's diff and what became of it.
var (
	styleDiffHunk    = lipgloss.NewStyle().Foreground(colIris)
	styleDiffAdd     = lipgloss.NewStyle().Foreground(colFoam)
	styleDiffDel     = lipgloss.NewStyle().Foreground(colLove)
	styleDiffContext = lipgloss.NewStyle().Foreground(colSubtle)
	styleApplied     = lipgloss.NewStyle().Foreground(colFoam)
)

// askTheme paints a huh form in tau's colours.
var askTheme = huh.ThemeFunc(func(bool) *huh.Styles {
	plain := lipgloss.NewStyle()
	button := plain.Padding(0, 2).MarginRight(1)
	field := huh.FieldStyles{
		Base:                plain,
		Title:               plain.Foreground(colIris).Bold(true),
		Description:         plain.Foreground(colSubtle),
		ErrorIndicator:      plain.Foreground(colRose).SetString(" *"),
		ErrorMessage:        plain.Foreground(colRose),
		SelectSelector:      plain.Foreground(colText).Bold(true).SetString(markSelect),
		Option:              plain.Foreground(colText),
		NextIndicator:       plain.Foreground(colMuted),
		PrevIndicator:       plain.Foreground(colMuted),
		Directory:           plain.Foreground(colIris),
		File:                plain.Foreground(colText),
		FocusedButton:       button.Foreground(colBase).Background(colText),
		BlurredButton:       button.Foreground(colSubtle).Background(colOverlay),
		NoteTitle:           plain.Foreground(colIris).Bold(true),
		Next:                button.Foreground(colBase).Background(colText),
		Card:                plain,
		MultiSelectSelector: plain.Foreground(colText).Bold(true).SetString(markSelect),
		SelectedOption:      plain.Foreground(colText),
		SelectedPrefix:      plain.Foreground(colText).SetString("[#] "),
		UnselectedOption:    plain.Foreground(colText),
		UnselectedPrefix:    plain.Foreground(colMuted).SetString("[.] "),
		TextInput: huh.TextInputStyles{
			// huh colours a text field's cursor from this style's foreground and
			// a text area's from its background, so both are iris: a cursor set
			// on the foreground alone leaves the text area's block invisible.
			Cursor:      plain.Foreground(colIris).Background(colIris),
			CursorText:  plain.Foreground(colBase),
			Placeholder: plain.Foreground(colMuted),
			Prompt:      plain.Foreground(colIris),
			Text:        plain.Foreground(colText),
		},
	}

	blurred := field
	blurred.Title = plain.Foreground(colMuted).Bold(true)
	blurred.Option = plain.Foreground(colMuted)
	blurred.TextInput.Text = plain.Foreground(colMuted)

	helpStyle := plain.Foreground(colMuted)

	return &huh.Styles{
		Form:           huh.FormStyles{Base: plain},
		Group:          huh.GroupStyles{Base: plain, Title: field.Title, Description: field.Description},
		FieldSeparator: lipgloss.NewStyle().SetString("\n"),
		Focused:        field,
		Blurred:        blurred,
		Help: help.Styles{
			ShortKey:       helpStyle,
			ShortDesc:      helpStyle,
			ShortSeparator: helpStyle,
			Ellipsis:       helpStyle,
			FullKey:        helpStyle,
			FullDesc:       helpStyle,
			FullSeparator:  helpStyle,
		},
	}
})

// inputStyles themes the textarea.
func inputStyles() textarea.Styles {
	plain := lipgloss.NewStyle().Foreground(colText)
	focused := textarea.StyleState{
		Base:             plain,
		Text:             plain,
		LineNumber:       plain.Foreground(colMuted),
		CursorLineNumber: plain,
		CursorLine:       plain,
		EndOfBuffer:      plain,
		Placeholder:      plain.Foreground(colMuted),
		Prompt:           plain.Foreground(colIris),
		Selection:        plain.Foreground(colText).Background(colHighlightHigh),
	}

	blurred := focused
	blurred.Text = plain.Foreground(colMuted)
	blurred.CursorLine = plain.Foreground(colMuted)

	return textarea.Styles{
		Focused: focused,
		Blurred: blurred,
		Cursor: textarea.CursorStyle{
			Color: colIris,
			Shape: tea.CursorBlock,
		},
	}
}
