package tui

import (
	"strings"
	"time"
)

// lastSunday is the last Sunday of a month, at midnight UTC.
func lastSunday(year int, month time.Month) time.Time {
	last := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, -1)
	return last.AddDate(0, 0, -int(last.Weekday()))
}

// swissOffset is Switzerland's UTC offset in hours: CEST (UTC+2) from 01:00 UTC
// on the last Sunday of March to 01:00 UTC on the last Sunday of October, CET
// (UTC+1) otherwise. Computed rather than looked up, so the indicator does not
// depend on the image shipping a zoneinfo database.
func swissOffset(t time.Time) int {
	u := t.UTC()
	start := lastSunday(u.Year(), time.March).Add(time.Hour)
	end := lastSunday(u.Year(), time.October).Add(time.Hour)
	if !u.Before(start) && u.Before(end) {
		return 2
	}
	return 1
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
	u := now.UTC()
	if u.Weekday() == time.Saturday || u.Weekday() == time.Sunday {
		return ""
	}
	end := 0
	switch h := u.Hour(); {
	case h >= 1 && h < 4:
		end = 4
	case h >= 6 && h < 10:
		end = 10
	default:
		return ""
	}
	endTime := time.Date(u.Year(), u.Month(), u.Day(), end, 0, 0, 0, time.UTC)
	swiss := endTime.Add(time.Duration(swissOffset(endTime)) * time.Hour)
	return "peak · off-peak at " + swiss.Format("15:04")
}
