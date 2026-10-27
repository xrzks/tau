package pricing

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPeakBoundaries(t *testing.T) {
	c := BuiltinCalendar()
	for _, tt := range []struct{ clock, end string }{
		{"00:59:59.999999999", ""},
		{"01:00:00", "04:00:00"},
		{"01:00:01", "04:00:00"},
		{"03:59:59.999999999", "04:00:00"},
		{"04:00:00", ""},
		{"04:00:01", ""},
		{"05:59:59.999999999", ""},
		{"06:00:00", "10:00:00"},
		{"06:00:01", "10:00:00"},
		{"09:59:59.999999999", "10:00:00"},
		{"10:00:00", ""},
		{"10:00:01", ""},
		{"23:59:59", ""},
	} {
		t.Run(tt.clock, func(t *testing.T) {
			now := instant(t, "2026-03-02T"+tt.clock+"Z")
			for _, loc := range []*time.Location{time.UTC, beijing, time.FixedZone("west", -12*3600), time.FixedZone("east", 14*3600)} {
				end, peak := c.PeakEnd(now.In(loc))
				if tt.end == "" {
					if peak || !end.IsZero() {
						t.Fatalf("%s: got %v, %v", loc, end, peak)
					}
				} else if want := instant(t, "2026-03-02T"+tt.end+"Z"); !peak || !end.Equal(want) || end.Location() != time.UTC {
					t.Fatalf("%s: got %v, %v; want %v", loc, end, peak, want)
				}
			}
		})
	}
}

func TestCalendarDays(t *testing.T) {
	c := BuiltinCalendar()
	for _, tt := range []struct {
		date string
		peak bool
	}{
		{"2026-03-02", true}, {"2026-03-03", true}, {"2026-03-04", true},
		{"2026-03-05", true}, {"2026-03-06", true},
		{"2026-03-07", false}, {"2026-03-08", false},
		// Makeup working Saturdays and Sundays must still be off-peak.
		{"2026-01-04", false}, {"2026-02-14", false}, {"2026-02-28", false},
		{"2026-05-09", false}, {"2026-09-20", false}, {"2026-10-10", false},
		{"2026-01-01", false}, {"2026-01-02", false},
		{"2026-02-16", false}, {"2026-02-23", false},
		{"2026-04-06", false}, {"2026-05-01", false}, {"2026-05-05", false},
		{"2026-06-19", false}, {"2026-09-25", false},
		{"2026-10-01", false}, {"2026-10-07", false},
		{"2026-02-24", true}, {"2026-10-08", true},
		{"2025-03-03", false}, {"2027-03-01", false},
	} {
		for _, clock := range []string{"01:30:15", "06:30:15"} {
			now := instant(t, tt.date+"T"+clock+"Z")
			if _, got := c.PeakEnd(now); got != tt.peak {
				t.Errorf("%s: peak=%v, want %v", now, got, tt.peak)
			}
		}
	}
	if _, peak := (Calendar{}).PeakEnd(instant(t, "2026-03-02T01:00:00Z")); peak {
		t.Fatal("zero calendar claims peak")
	}
	// The input's local date is Jan 1, while Beijing and UTC are Jan 2.
	if _, peak := c.PeakEnd(instant(t, "2026-01-01T17:00:01-08:00")); peak {
		t.Fatal("Beijing holiday ignored")
	}
	if got := instant(t, "2026-12-31T16:00:00Z").In(beijing).Format(time.DateOnly); got != "2027-01-01" {
		t.Fatal(got)
	}
}

func notice(year int, days string) string {
	return fmt.Sprintf(`{"year":%d,"papers":["notice"],"days":[%s]}`, year, days)
}

func TestLoadCalendarSpillover(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2026.json":
			fmt.Fprint(w, notice(2026, `{"date":"2026-03-02","isOffDay":false}`))
		case "/2027.json":
			fmt.Fprint(w, notice(2027, `{"date":"2026-12-31","isOffDay":true},{"date":"2026-12-30","isOffDay":false},{"date":"2027-01-01","isOffDay":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := loadCalendar(context.Background(), 2026, server.URL+"/%d.json", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		date string
		peak bool
	}{{"2026-03-02", true}, {"2026-12-30", true}, {"2026-12-31", false}, {"2027-01-04", false}} {
		if _, got := c.PeakEnd(instant(t, tt.date+"T01:00:01Z")); got != tt.peak {
			t.Errorf("%s: peak=%v", tt.date, got)
		}
	}
	if _, exists := c.offDates["2027-01-01"]; exists {
		t.Fatal("imported following year's dates")
	}
}

func TestLoadCalendarErrors(t *testing.T) {
	valid := notice(2026, `{"date":"2026-01-01","isOffDay":true}`)
	for _, tt := range []struct {
		name, body string
		status     int
	}{
		{"missing", "", 404},
		{"server error", "", 500},
		{"malformed", "{", 200},
		{"trailing JSON", valid + "{}", 200},
		{"wrong year", notice(2025, `{"date":"2025-01-01","isOffDay":true}`), 200},
		{"unpublished", `{"year":2026,"papers":[],"days":[]}`, 200},
		{"no papers", `{"year":2026,"days":[{"date":"2026-01-01","isOffDay":true}]}`, 200},
		{"no days", `{"year":2026,"papers":["notice"],"days":[]}`, 200},
		{"invalid date", notice(2026, `{"date":"2026-02-30","isOffDay":true}`), 200},
		{"wrong date year", notice(2026, `{"date":"2027-01-01","isOffDay":true}`), 200},
		{"previous non December", notice(2026, `{"date":"2025-11-30","isOffDay":true}`), 200},
		{"missing off flag", notice(2026, `{"date":"2026-01-01"}`), 200},
		{"bad off flag", notice(2026, `{"date":"2026-01-01","isOffDay":"true"}`), 200},
		{"oversize", strings.Repeat(" ", maxCalendarBytes+1), 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tt.status); fmt.Fprint(w, tt.body) }))
			defer server.Close()
			c, err := loadCalendar(context.Background(), 2026, server.URL+"/%d.json", server.Client())
			if err == nil {
				t.Fatal("expected error")
			}
			if _, peak := c.PeakEnd(instant(t, "2026-03-02T01:00:00Z")); peak {
				t.Fatal("failed load claims peak")
			}
		})
	}
}

func TestOptionalNoticeFailure(t *testing.T) {
	for _, body := range []string{"", `{"year":2027,"papers":[],"days":[]}`, "invalid"} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/2026.json" {
					fmt.Fprint(w, notice(2026, `{"date":"2026-01-01","isOffDay":true}`))
					return
				}
				if body == "" {
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			c, err := loadCalendar(context.Background(), 2026, server.URL+"/%d.json", server.Client())
			if err != nil || c.year != 2026 {
				t.Fatalf("got %v, %v", c, err)
			}
		})
	}
}

func TestLoadCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := loadCalendar(ctx, 2026, server.URL+"/%d.json", server.Client()); err == nil {
		t.Fatal("ignored cancellation")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := loadCalendar(ctx, 2026, server.URL+"/%d.json", server.Client()); err == nil {
		t.Fatal("ignored deadline")
	}
	if _, err := loadCalendar(context.Background(), 0, server.URL+"/%d.json", server.Client()); err == nil {
		t.Fatal("accepted invalid year")
	}
}
