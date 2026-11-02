package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
		{"between windows", "deepseek-flash", "2026-03-02T05:00:00Z", ""},
		{"before spring forward", "deepseek-flash", "2026-03-23T06:00:00Z", "peak · off-peak at 11:00"},
		{"after spring forward", "deepseek-flash", "2026-03-30T06:00:00Z", "peak · off-peak at 12:00"},
		{"before fall back", "deepseek-flash", "2026-10-19T06:00:00Z", "peak · off-peak at 12:00"},
		{"after fall back", "deepseek-flash", "2026-10-26T06:00:00Z", "peak · off-peak at 11:00"},
		{"weekend", "deepseek-flash", "2026-03-07T02:00:00Z", ""},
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
	bg := styleStatusPeak.GetBackground()
	if styleStatusPeak.GetForeground() != colLove || bg != (lipgloss.NoColor{}) {
		t.Fatal("peak indicator must use Rose Pine Love with no background of its own")
	}
}

func TestSwissOffset(t *testing.T) {
	for _, tt := range []struct {
		now  string
		want int
	}{
		// 2026 transitions: 29 March and 25 October, both at 01:00 UTC.
		{"2026-01-15T12:00:00Z", 1},
		{"2026-03-29T00:59:59Z", 1},
		{"2026-03-29T01:00:00Z", 2},
		{"2026-06-15T12:00:00Z", 2},
		{"2026-10-25T00:59:59Z", 2},
		{"2026-10-25T01:00:00Z", 1},
		{"2026-12-15T12:00:00Z", 1},
		// A leap year, whose last Sunday of March falls on the 26th.
		{"2028-03-25T12:00:00Z", 1},
		{"2028-03-26T01:00:00Z", 2},
		{"2028-10-28T12:00:00Z", 2},
		{"2028-10-29T01:00:00Z", 1},
	} {
		if got := swissOffset(pricingTime(t, tt.now)); got != tt.want {
			t.Errorf("%s: offset = %d, want %d", tt.now, got, tt.want)
		}
	}
}
