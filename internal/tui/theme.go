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
	hexSurface       = "#2a273f"
	hexOverlay       = "#393552"
	hexMuted         = "#6e6a86"
	hexSubtle        = "#908caa"
	hexText          = "#e0def4"
	hexLove          = "#eb6f92"
	hexGold          = "#f6c177"
	hexRose          = "#ea9a97"
	hexPine          = "#3e8fb0"
	hexFoam          = "#9ccfd8"
	hexIris          = "#c4a7e7"
	hexHighlightHigh = "#56526e"
)

var (
	colBase          = lipgloss.Color(hexBase)
	colSurface       = lipgloss.Color(hexSurface)
	colOverlay       = lipgloss.Color(hexOverlay)
	colMuted         = lipgloss.Color(hexMuted)
	colSubtle        = lipgloss.Color(hexSubtle)
	colText          = lipgloss.Color(hexText)
	colLove          = lipgloss.Color(hexLove)
	colGold          = lipgloss.Color(hexGold)
	colRose          = lipgloss.Color(hexRose)
	colPine          = lipgloss.Color(hexPine)
	colFoam          = lipgloss.Color(hexFoam)
	colIris          = lipgloss.Color(hexIris)
	colHighlightHigh = lipgloss.Color(hexHighlightHigh)
)

// Styles set a foreground but no background, so the terminal's own background
// shows through instead of the theme's base. The user band, buttons, cursor and
// selection keep a tint: they mark a region, not the screen.
var (
	styleBody = lipgloss.NewStyle().Foreground(colText)

	styleUserText = lipgloss.NewStyle().Foreground(colText).Background(colSurface)

	styleCallMark     = lipgloss.NewStyle().Foreground(colMuted)
	styleCallFailMark = lipgloss.NewStyle().Foreground(colRose)
	styleCallName     = lipgloss.NewStyle().Foreground(colPine)
	styleCallArgs     = lipgloss.NewStyle().Foreground(colSubtle)

	// The hint under a failed call is muted: it points at the result rather than
	// restating it.
	styleCallHint = lipgloss.NewStyle().Foreground(colMuted)

	styleNoticeMark = lipgloss.NewStyle().Foreground(colLove)
	styleNoticeText = lipgloss.NewStyle().Foreground(colRose)

	// A note says what the session is doing, not that something failed, so it
	// stays quiet next to the notice above.
	styleNoteMark = lipgloss.NewStyle().Foreground(colIris)
	styleNoteText = lipgloss.NewStyle().Foreground(colSubtle)

	// The Markdown rule is the one piece glamour cannot draw to the full
	// transcript width, so renderMarkdown fills it in.
	styleMdRule = lipgloss.NewStyle().Foreground(colOverlay)

	styleCompletionMark = lipgloss.NewStyle().Foreground(colIris)
	styleCompletionName = lipgloss.NewStyle().Foreground(colPine)
	styleCompletionDesc = lipgloss.NewStyle().Foreground(colMuted)
)

// Chrome styles: rules, status line and the busy indicator.
var (
	styleRule           = lipgloss.NewStyle().Foreground(colIris)
	styleStatusName     = lipgloss.NewStyle().Foreground(colIris)
	styleStatusModel    = lipgloss.NewStyle().Foreground(colFoam)
	styleStatusThinking = lipgloss.NewStyle().Foreground(colRose)
	styleStatusStat     = lipgloss.NewStyle().Foreground(colGold)
	styleStatusPeak     = lipgloss.NewStyle().Foreground(colLove)
	styleSpinner        = lipgloss.NewStyle().Foreground(colIris)
	styleIndicator      = lipgloss.NewStyle().Foreground(colSubtle)
	styleIndicatorTool  = lipgloss.NewStyle().Foreground(colPine)

	// The question form takes over the prompt's rows and sits on the same
	// background as everything else.
	styleAskLabel = lipgloss.NewStyle().Foreground(colIris).Bold(true)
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
		SelectSelector:      plain.Foreground(colFoam).SetString("> "),
		Option:              plain.Foreground(colText),
		NextIndicator:       plain.Foreground(colMuted),
		PrevIndicator:       plain.Foreground(colMuted),
		Directory:           plain.Foreground(colIris),
		File:                plain.Foreground(colText),
		FocusedButton:       button.Foreground(colBase).Background(colIris),
		BlurredButton:       button.Foreground(colSubtle).Background(colOverlay),
		NoteTitle:           plain.Foreground(colIris).Bold(true),
		Next:                button.Foreground(colBase).Background(colIris),
		Card:                plain,
		MultiSelectSelector: plain.Foreground(colFoam).SetString("> "),
		SelectedOption:      plain.Foreground(colFoam),
		SelectedPrefix:      plain.Foreground(colFoam).SetString("✓ "),
		UnselectedOption:    plain.Foreground(colText),
		UnselectedPrefix:    plain.Foreground(colMuted).SetString("• "),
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
