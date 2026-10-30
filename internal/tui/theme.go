package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// Rose Pine Moon. The TUI owns every colour it draws — the terminal's own
// background and foreground are set to base and text in View, the rest is
// painted per style — so the app looks the same whatever scheme the terminal
// itself runs. Bubble Tea downsamples the truecolor values for a narrower
// colour profile and drops them for a terminal without colour, where the
// layout and the spinner glyphs still read.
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

// Every style carries the base background, so a row is a continuous band
// instead of coloured glyphs over the terminal's own background. styleBase
// paints the cells that no other style reaches.
var (
	styleBase = lipgloss.NewStyle().Background(colBase)

	styleBody = lipgloss.NewStyle().Foreground(colText).Background(colBase)

	styleUserText = lipgloss.NewStyle().Foreground(colText).Background(colSurface)

	styleCallMark     = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
	styleCallFailMark = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
	styleCallName     = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleCallArgs     = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)

	// The result rows sit under their call: a quiet status for what worked, the
	// alert colour for what did not, and a muted hint for the rest.
	styleCallOk   = lipgloss.NewStyle().Foreground(colFoam).Background(colBase)
	styleCallErr  = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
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

// Chrome styles: rules, status line and the busy indicator. All of them sit on
// the base surface, so the indicator reads through its colours alone.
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

	// The question form takes over the prompt's rows and keeps the base
	// background, so it sits on the same band as everything else. Its label
	// names the mode in the rule above.
	styleAskLabel = lipgloss.NewStyle().Foreground(colIris).Background(colBase).Bold(true)
)

// askTheme paints a huh form in tau's colours. huh's own themes draw a bordered
// card in Charm purple; the form sits where the prompt sits, edge to edge, so
// the base styles carry no padding or border and every colour comes from the
// Rose Pine set. The background is the base: the form reads as part of the band
// it fills, without a border that would eat the rows a long option list needs.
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

// inputStyles themes the textarea over the base background. A blurred input
// (the state while a run is live) recedes to muted.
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
