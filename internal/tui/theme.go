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

// Every style carries the base background, so a row is a continuous band instead
// of coloured glyphs over the terminal's own background.
var (
	styleBase = lipgloss.NewStyle().Background(colBase)

	styleBody = lipgloss.NewStyle().Foreground(colText).Background(colBase)

	styleUserText = lipgloss.NewStyle().Foreground(colText).Background(colSurface)

	styleCallMark     = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
	styleCallFailMark = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
	styleCallName     = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleCallArgs     = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)

	// The hint under a failed call is muted: it points at the result rather than
	// restating it.
	styleCallHint = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)

	styleNoticeMark = lipgloss.NewStyle().Foreground(colLove).Background(colBase)
	styleNoticeText = lipgloss.NewStyle().Foreground(colRose).Background(colBase)

	// The Markdown rule is the one piece glamour cannot draw to the full
	// transcript width, so renderMarkdown fills it in.
	styleMdRule = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)

	styleCompletionMark = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleCompletionName = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleCompletionDesc = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
)

// Chrome styles: rules, status line and the busy indicator.
var (
	styleRule           = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleStatusBar      = lipgloss.NewStyle().Background(colBase)
	styleStatusName     = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleStatusModel    = lipgloss.NewStyle().Foreground(colFoam).Background(colBase)
	styleStatusThinking = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
	styleStatusStat     = lipgloss.NewStyle().Foreground(colGold).Background(colBase)
	styleStatusPeak     = lipgloss.NewStyle().Foreground(colLove).Background(colBase)
	styleSpinner        = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleIndicator      = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)
	styleIndicatorTool  = lipgloss.NewStyle().Foreground(colPine).Background(colBase)

	// The question form takes over the prompt's rows and keeps the base background,
	// so it sits on the same band as everything else.
	styleAskLabel = lipgloss.NewStyle().Foreground(colIris).Background(colBase).Bold(true)
)

// askTheme paints a huh form in tau's colours.
var askTheme = huh.ThemeFunc(func(bool) *huh.Styles {
	plain := lipgloss.NewStyle().Background(colBase)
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

// inputStyles themes the textarea over the base background.
func inputStyles() textarea.Styles {
	plain := lipgloss.NewStyle().Foreground(colText).Background(colBase)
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
