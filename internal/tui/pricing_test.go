package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/pricing"
)

func pricingTime(t *testing.T, value string) time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return now
}

func TestPricingStatusLine(t *testing.T) {
	for _, tt := range []struct {
		name, model, now, label string
	}{
		{"first window", "deepseek-flash", "2026-03-02T01:00:00Z", "peak · off-peak at 05:00"},
		{"second window", "deepseek-flash", "2026-03-02T06:00:00Z", "peak · off-peak at 11:00"},
		{"summer time", "deepseek-flash", "2026-07-06T06:00:00Z", "peak · off-peak at 12:00"},
		{"qualified model", "deepseek/deepseek-flash", "2026-03-02T02:00:00Z", "peak · off-peak at 05:00"},
		{"mixed case", "DeepSeek-Flash", "2026-03-02T02:00:00Z", "peak · off-peak at 05:00"},
		{"first end", "deepseek-flash", "2026-03-02T04:00:00Z", ""},
		{"second end", "deepseek-flash", "2026-03-02T10:00:00Z", ""},
		{"holiday", "deepseek-flash", "2026-10-01T02:00:00Z", ""},
		{"weekend", "deepseek-flash", "2026-03-07T02:00:00Z", ""},
		{"unknown year", "deepseek-flash", "2027-03-01T02:00:00Z", ""},
		{"other provider", "gpt-test", "2026-03-02T02:00:00Z", ""},
		{"not a DeepSeek model", "not-deepseek-flash", "2026-03-02T02:00:00Z", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newModel(context.Background(), tt.model)
			m.width = 120
			m.thinking = "high"
			now := pricingTime(t, tt.now)
			if got := m.pricingLabel(now); got != tt.label {
				t.Fatalf("label = %q, want %q", got, tt.label)
			}
			got := ansi.Strip(m.statusLineAt(now))
			if tt.label == "" && strings.Contains(got, "off-peak") {
				t.Fatalf("unexpected indicator in %q", got)
			}
			if tt.label != "" && !strings.Contains(got, tt.label+"  "+tt.model+"  high") {
				t.Fatalf("indicator missing or misplaced in %q", got)
			}
			for _, width := range []int{20, 60, 80} {
				m.width = width
				if got := ansi.StringWidth(m.statusLineAt(now)); got != width {
					t.Errorf("status width = %d, want %d", got, width)
				}
			}
		})
	}
	if styleStatusPeak.GetForeground() != colLove || styleStatusPeak.GetBackground() != colBase {
		t.Fatal("peak indicator must use Rose Pine Love on the base background")
	}
}

func TestPricingClockAndRefresh(t *testing.T) {
	m := newModel(context.Background(), "deepseek-flash")
	if m.Init() == nil {
		t.Fatal("DeepSeek must start the idle pricing clock and background refresh")
	}
	now := pricingTime(t, "2026-03-02T02:00:00Z")
	m.pricingRefreshDay = ""
	if m.refreshPricing(now) == nil {
		t.Fatal("initial refresh missing")
	}
	if m.refreshPricing(now.Add(time.Hour)) != nil {
		t.Fatal("calendar refreshed more than once on the same UTC date")
	}
	if m.refreshPricing(now.Add(24*time.Hour)) == nil {
		t.Fatal("calendar not refreshed on the next UTC date")
	}
	// A clock tick rearms itself even when the agent is idle.
	if _, cmd := m.Update(pricingTickMsg{}); cmd == nil {
		t.Fatal("idle pricing clock stopped")
	}
	m.quitting = true
	if _, cmd := m.Update(pricingTickMsg{}); cmd != nil {
		t.Fatal("pricing clock continued after quit")
	}
	other := newModel(context.Background(), "other")
	if other.Init() != nil || other.refreshPricing(now) != nil {
		t.Fatal("non-DeepSeek models must not start pricing network requests or clocks")
	}
}

func TestPricingCalendarRefreshResults(t *testing.T) {
	m := newModel(context.Background(), "deepseek-flash")
	m.pricingRefreshDay = "2026-03-02"
	now := pricingTime(t, "2026-03-02T02:00:00Z")
	// Network failure must retain the embedded offline calendar.
	m.Update(pricingCalendarMsg{day: m.pricingRefreshDay, err: errors.New("offline")})
	if m.pricingLabel(now) == "" {
		t.Fatal("failed refresh discarded offline calendar")
	}
	// A response from an earlier day must not overwrite a newer refresh.
	m.Update(pricingCalendarMsg{day: "2026-03-01"})
	if m.pricingLabel(now) == "" {
		t.Fatal("stale refresh replaced calendar")
	}
	m.pricingCalendar = pricing.Calendar{}
	m.Update(pricingCalendarMsg{day: m.pricingRefreshDay, calendar: pricing.BuiltinCalendar()})
	if m.pricingLabel(now) == "" {
		t.Fatal("successful refresh not applied")
	}
}
