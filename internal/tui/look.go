package tui

import (
	"image/color"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// tau draws everything from one ramp of characters, empty to dense, in greys:
// the run's pulse, the marks in
// the transcript and the context meter.
const ramp = " .:-=+*#%@"

// inkRamp is the ramp without its blank, for marks that must always show.
const inkRamp = ".:-=+*#%@"

// The transcript's marks, each a few cells of the ramp.
const (
	// markAsk leads a question in the transcript and the prompt it is typed
	// in, kept apart from the @ that mentions a file.
	markAsk     = "> "
	markSelect  = "> "
	markCall    = "[#] "
	markNote    = ":: "
	markError   = "!! "
	markKept    = "++ "
	markPending = "** "
	markQueued  = ">> "
)

// spinnerFrames pulse a running call's mark up the ramp and back down.
var spinnerFrames = []string{"[.]", "[:]", "[-]", "[=]", "[+]", "[*]", "[%]", "[@]", "[%]", "[*]", "[+]", "[=]", "[-]", "[:]"}

// pulseWidth is the cells of the wave that leads the status row.
const pulseWidth = 12

// grey is the theme's grey for brightness v in [0, 1].
func grey(v float64) color.Color {
	switch {
	case v > 0.8:
		return colText
	case v > 0.55:
		return colSubtle
	case v > 0.3:
		return colMuted
	default:
		return colOverlay
	}
}

// inkAt is the ramp's character for brightness v, never blank.
func inkAt(v float64) byte {
	return inkRamp[int(math.Round(clampf(v, 0, 1)*float64(len(inkRamp)-1)))]
}

// shade draws cells of brightness vs as ramp characters, each in its grey,
// with runs of one grey set in one style.
func shade(vs []float64) string {
	var b, run strings.Builder
	var runColor color.Color
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(lipgloss.NewStyle().Foreground(runColor).Render(run.String()))
			run.Reset()
		}
	}
	for _, v := range vs {
		if c := grey(v); c != runColor {
			flush()
			runColor = c
		}
		run.WriteByte(inkAt(v))
	}
	flush()

	return b.String()
}

// pulseLevels is the wave at frame f: two sines running against each other
// under a lens that thins it at both ends, so it reads as something flowing
// through a window rather than a bar filling up.
func pulseLevels(f int) []float64 {
	t := float64(f) * spinnerInterval.Seconds()
	vs := make([]float64, pulseWidth)
	for i := range vs {
		x := float64(i)
		lens := math.Sin(math.Pi * (x + 0.5) / pulseWidth)
		v := 0.5 + 0.32*math.Sin(x*0.65-t*4.2) + 0.18*math.Sin(x*0.21+t*1.7)
		vs[i] = v * (0.35 + 0.65*lens)
	}

	return vs
}

// pulsePlain is the wave at frame f without its greys.
func pulsePlain(f int) string {
	var b strings.Builder
	for _, v := range pulseLevels(f) {
		b.WriteByte(inkAt(v))
	}

	return b.String()
}

// pulse is the wave leading the status row; a stalled run's is frozen and dim.
func (m *model) pulse() string {
	if m.stalled() {
		return styleStalled.Render(pulsePlain(m.frame))
	}

	return shade(pulseLevels(m.frame))
}

// askWidth is the cells markAsk takes.
var askWidth = ansi.StringWidth(markAsk)

// askMark is markAsk as the prompt and the transcript draw it.
func askMark() string {
	return styleQuestionMark.Foreground(colIris).Render(strings.TrimRight(markAsk, " ")) + " "
}

// dottedRule is the rule over the prompt: a faint dotted line.
func dottedRule(width int) string {
	return lipgloss.NewStyle().Foreground(colOverlay).Render(strings.Repeat(".", max(1, width)))
}

// meterBar draws how full the context is, pct of 100, in width cells: dense
// where it is used, the ramp for the cell it is part way through, and dots for
// the rest.
func meterBar(pct, width int) string { //nolint:unparam // width is part of the helper, not the one caller
	var b strings.Builder
	fill := float64(clamp(pct, 0, 100)) / 100 * float64(width)
	for i := range width {
		switch part := fill - float64(i); {
		case part >= 1:
			b.WriteByte('#')
		case part > 0:
			b.WriteByte(ramp[1+int(part*float64(len(ramp)-2))])
		default:
			b.WriteByte('.')
		}
	}

	return "[" + b.String() + "]"
}

func clampf(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}
