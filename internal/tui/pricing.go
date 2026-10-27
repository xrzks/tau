package tui

import (
	"strings"
	"time"
	_ "time/tzdata"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/pricing"
)

// The indicator shows Swiss wall-clock time. tzdata is embedded in the binary
// so the zone resolves even in a minimal container without /usr/share/zoneinfo.
var swissTime = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		return time.UTC
	}
	return loc
}()

type pricingTickMsg struct{}

type pricingCalendarMsg struct {
	day      string
	calendar pricing.Calendar
	err      error
}

// Model IDs may be provider-qualified, e.g. deepseek/deepseek-flash.
func isDeepSeekModel(name string) bool {
	name = strings.ToLower(name)
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	return name == "deepseek" || strings.HasPrefix(name, "deepseek-")
}

func (m *model) pricingLabel(now time.Time) string {
	if !isDeepSeekModel(m.name) {
		return ""
	}
	end, peak := m.pricingCalendar.PeakEnd(now)
	if !peak {
		return ""
	}
	return "peak · off-peak at " + end.In(swissTime).Format("15:04")
}

// Every aligns with wall-clock minutes, including the exact pricing boundaries.
// This clock is independent of the busy-only spinner.
func pricingTick() tea.Cmd {
	return tea.Every(time.Minute, func(time.Time) tea.Msg { return pricingTickMsg{} })
}

// Refresh in the background at startup and once per UTC date, before its first
// peak window. A failed refresh leaves the last known calendar intact.
func (m *model) refreshPricing(now time.Time) tea.Cmd {
	day := now.UTC().Format(time.DateOnly)
	if m.quitting || !isDeepSeekModel(m.name) || day == m.pricingRefreshDay {
		return nil
	}
	m.pricingRefreshDay = day
	year := now.UTC().Year()
	ctx := m.ctx
	return func() tea.Msg {
		calendar, err := pricing.LoadCalendar(ctx, year)
		return pricingCalendarMsg{day: day, calendar: calendar, err: err}
	}
}
