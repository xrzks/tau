// Package pricing identifies peak pricing windows using Chinese public holidays.
package pricing

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	calendarURL      = "https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json"
	maxCalendarBytes = 1 << 20
)

var beijing = time.FixedZone("Beijing", 8*60*60)

// Calendar is an immutable holiday calendar for one year. Its zero value never
// reports peak pricing. Copying a Calendar is safe, including across goroutines.
type Calendar struct {
	year     int
	offDates map[string]struct{}
}

//go:embed 2026.json
var builtinJSON []byte

var builtin = func() Calendar {
	c, err := parseCalendar(builtinJSON, 2026)
	if err != nil {
		panic(err)
	}
	return c
}()

// BuiltinCalendar returns the embedded 2026 calendar without network access.
func BuiltinCalendar() Calendar { return builtin }

// PeakEnd reports whether now is in a peak window, and if so returns the exact
// UTC window end. Only Monday-Friday UTC, 01:00-04:00 and 06:00-10:00, can
// qualify. Public holidays use their fixed Beijing (UTC+8) date; makeup working
// weekends remain excluded. Dates outside the calendar year are never peak.
func (c Calendar) PeakEnd(now time.Time) (time.Time, bool) {
	u := now.UTC()
	if c.year == 0 || u.Year() != c.year || u.Weekday() == time.Saturday || u.Weekday() == time.Sunday {
		return time.Time{}, false
	}
	if _, off := c.offDates[u.In(beijing).Format(time.DateOnly)]; off {
		return time.Time{}, false
	}
	end := 0
	switch {
	case u.Hour() >= 1 && u.Hour() < 4:
		end = 4
	case u.Hour() >= 6 && u.Hour() < 10:
		end = 10
	default:
		return time.Time{}, false
	}
	return time.Date(u.Year(), u.Month(), u.Day(), end, 0, 0, 0, time.UTC), true
}

// LoadCalendar downloads a published calendar and, when available, holidays in
// its December announced by the following year's notice. The entire operation
// has a five-second deadline. Failure to load the optional notice is ignored.
// An unavailable or unpublished requested year returns an error, not a calendar
// that could incorrectly claim peak pricing.
func LoadCalendar(ctx context.Context, year int) (Calendar, error) {
	return loadCalendar(ctx, year, calendarURL, &http.Client{Timeout: 5 * time.Second})
}

func loadCalendar(ctx context.Context, year int, urlPattern string, client *http.Client) (Calendar, error) {
	if year < 1 || year > 9999 {
		return Calendar{}, fmt.Errorf("invalid calendar year %d", year)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := fetchCalendar(ctx, year, urlPattern, client)
	if err != nil {
		return Calendar{}, err
	}
	if year < 9999 {
		if next, err := fetchCalendar(ctx, year+1, urlPattern, client); err == nil {
			for date := range next.offDates {
				if date[:7] == fmt.Sprintf("%04d-12", year) {
					c.offDates[date] = struct{}{}
				}
			}
		}
	}
	return c, nil
}

func fetchCalendar(ctx context.Context, year int, urlPattern string, client *http.Client) (Calendar, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(urlPattern, year), nil)
	if err != nil {
		return Calendar{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Calendar{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Calendar{}, fmt.Errorf("calendar %d: HTTP %d", year, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCalendarBytes+1))
	if err != nil {
		return Calendar{}, err
	}
	if len(data) > maxCalendarBytes {
		return Calendar{}, fmt.Errorf("calendar %d exceeds 1 MiB", year)
	}
	return parseCalendar(data, year)
}

func parseCalendar(data []byte, year int) (Calendar, error) {
	var notice struct {
		Year   int      `json:"year"`
		Papers []string `json:"papers"`
		Days   []struct {
			Date     string `json:"date"`
			IsOffDay *bool  `json:"isOffDay"`
		} `json:"days"`
	}
	if err := json.Unmarshal(data, &notice); err != nil {
		return Calendar{}, fmt.Errorf("calendar %d: %w", year, err)
	}
	if notice.Year != year {
		return Calendar{}, fmt.Errorf("calendar year %d does not match %d", notice.Year, year)
	}
	if len(notice.Papers) == 0 || len(notice.Days) == 0 {
		return Calendar{}, fmt.Errorf("calendar %d is unpublished", year)
	}
	c := Calendar{year: year, offDates: make(map[string]struct{})}
	for _, day := range notice.Days {
		date, err := time.Parse(time.DateOnly, day.Date)
		if err != nil || (date.Year() != year && !(date.Year() == year-1 && date.Month() == time.December)) || day.IsOffDay == nil {
			return Calendar{}, fmt.Errorf("calendar %d: invalid day %q", year, day.Date)
		}
		if *day.IsOffDay {
			c.offDates[day.Date] = struct{}{}
		}
	}
	return c, nil
}
