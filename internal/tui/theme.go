package tui

import (
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Rose Pine Moon. The TUI owns every colour it draws — the terminal's own
// background and foreground are set to base and text in View, the rest is
// painted per style — so the app looks the same whatever scheme the terminal
// itself runs. Bubble Tea downsamples the truecolor values for a narrower
// colour profile and drops them for a terminal without colour, where the
// layout and the spinner glyphs still read (D11).
var (
	colBase          = lipgloss.Color("#232136")
	colSurface       = lipgloss.Color("#2a273f")
	colOverlay       = lipgloss.Color("#393552")
	colMuted         = lipgloss.Color("#6e6a86")
	colSubtle        = lipgloss.Color("#908caa")
	colText          = lipgloss.Color("#e0def4")
	colLove          = lipgloss.Color("#eb6f92")
	colGold          = lipgloss.Color("#f6c177")
	colRose          = lipgloss.Color("#ea9a97")
	colPine          = lipgloss.Color("#3e8fb0")
	colFoam          = lipgloss.Color("#9ccfd8")
	colIris          = lipgloss.Color("#c4a7e7")
	colHighlightHigh = lipgloss.Color("#56526e")
)

// Every style carries the base background, so a row is a continuous band
// instead of coloured glyphs over the terminal's own background. styleBase
// paints the cells that no other style reaches.
var (
	styleBase = lipgloss.NewStyle().Background(colBase)

	styleBody = lipgloss.NewStyle().Foreground(colText).Background(colBase)

	styleUserMark = lipgloss.NewStyle().Foreground(colIris).Background(colSurface)
	styleUserText = lipgloss.NewStyle().Foreground(colText).Background(colSurface)

	styleCallMark     = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
	styleCallFailMark = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
	styleCallName     = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleCallArgs     = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)

	styleNoticeMark = lipgloss.NewStyle().Foreground(colLove).Background(colBase)
	styleNoticeText = lipgloss.NewStyle().Foreground(colRose).Background(colBase)

	// Markdown styles for assistant text. Like every other style they carry
	// the base background, because each span paints its own cells.
	styleMdH1          = lipgloss.NewStyle().Foreground(colIris).Background(colBase).Bold(true)
	styleMdH2          = lipgloss.NewStyle().Foreground(colPine).Background(colBase).Bold(true)
	styleMdH3          = lipgloss.NewStyle().Foreground(colFoam).Background(colBase).Bold(true)
	styleMdH4          = lipgloss.NewStyle().Foreground(colText).Background(colBase).Bold(true)
	styleMdCode        = lipgloss.NewStyle().Foreground(colRose).Background(colOverlay)
	styleMdCodeBlock   = lipgloss.NewStyle().Foreground(colFoam).Background(colBase)
	styleMdCodeGutter  = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)
	styleMdQuoteGutter = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)
	styleMdQuoteText   = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)
	styleMdListMark    = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleMdLinkURL     = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
	styleMdRule        = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)
	styleMdTableBorder = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)
	styleMdTableHead   = lipgloss.NewStyle().Foreground(colIris).Background(colBase).Bold(true)

	styleCompletionMark = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleCompletionName = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
	styleCompletionDesc = lipgloss.NewStyle().Foreground(colMuted).Background(colBase)
)

// Chrome styles: rules, status line and the busy indicator. All of them sit on
// the base surface, so the indicator reads through its colours alone.
var (
	styleRule           = lipgloss.NewStyle().Foreground(colOverlay).Background(colBase)
	styleStatusBar      = lipgloss.NewStyle().Background(colBase)
	styleStatusName     = lipgloss.NewStyle().Foreground(colIris).Background(colBase)
	styleStatusModel    = lipgloss.NewStyle().Foreground(colFoam).Background(colBase)
	styleStatusThinking = lipgloss.NewStyle().Foreground(colRose).Background(colBase)
	styleStatusStat     = lipgloss.NewStyle().Foreground(colGold).Background(colBase)
	styleStatusPeak     = lipgloss.NewStyle().Foreground(colLove).Background(colBase)
	styleSpinner        = lipgloss.NewStyle().Foreground(colLove).Background(colBase)
	styleIndicator      = lipgloss.NewStyle().Foreground(colSubtle).Background(colBase)
	styleIndicatorTool  = lipgloss.NewStyle().Foreground(colPine).Background(colBase)
)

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
