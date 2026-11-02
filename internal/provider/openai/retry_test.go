package openai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/core"
)

func TestRateLimitIsTransient(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	})

	_, err := c.Stream(context.Background(), core.Request{Model: "m"})
	var transient *core.TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("Stream = %v, want a transient error", err)
	}
	if transient.RetryAfter != 7*time.Second {
		t.Fatalf("RetryAfter = %s, want 7s", transient.RetryAfter)
	}
	var perr *ProviderError
	if !errors.As(err, &perr) || perr.Status != http.StatusTooManyRequests {
		t.Fatalf("error = %v, want the 429 ProviderError inside", err)
	}
}

func TestServerErrorIsTransient(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})

	_, err := c.Stream(context.Background(), core.Request{Model: "m"})
	var transient *core.TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("Stream = %v, want a transient error", err)
	}
	if transient.RetryAfter != 0 {
		t.Fatalf("RetryAfter = %s, want no hint", transient.RetryAfter)
	}
}

func TestClientErrorIsNotTransient(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		})

		_, err := c.Stream(context.Background(), core.Request{Model: "m"})
		var transient *core.TransientError
		if errors.As(err, &transient) {
			t.Fatalf("%d: Stream = %v, want no retry", status, err)
		}
	}
}

func TestConnectionFailureIsTransient(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()

	c := New(Config{APIKey: "test", BaseURL: base})
	_, err := c.Stream(context.Background(), core.Request{Model: "m"})
	var transient *core.TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("Stream = %v, want a transient error", err)
	}
}

func TestBadBaseURLIsNotTransient(t *testing.T) {
	for _, base := range []string{"x", "localhost:1234", "://bad"} {
		c := New(Config{APIKey: "test", BaseURL: base})
		_, err := c.Stream(context.Background(), core.Request{Model: "m"})
		var transient *core.TransientError
		if err == nil || errors.As(err, &transient) {
			t.Fatalf("%q: Stream = %v, want a permanent error", base, err)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	tests := []struct {
		header string
		want   time.Duration
	}{
		{header: "", want: 0},
		{header: "12", want: 12 * time.Second},
		{header: " 3 ", want: 3 * time.Second},
		{header: "0", want: 0},
		{header: "-4", want: 0},
		{header: "soon", want: 0},
		{header: time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat), want: 2 * time.Minute},
		{header: time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), want: 0},
	}
	for _, tt := range tests {
		got := retryAfter(tt.header)
		if tt.want == 0 && got != 0 {
			t.Errorf("retryAfter(%q) = %s, want 0", tt.header, got)
			continue
		}
		// A parsed HTTP date is measured from now, so allow for the clock.
		if tt.want > 0 && (got < tt.want-time.Second || got > tt.want) {
			t.Errorf("retryAfter(%q) = %s, want about %s", tt.header, got, tt.want)
		}
	}
}

func TestTruncatedStreamIsTransient(t *testing.T) {
	stream := newSSEStream(io.NopCloser(strings.NewReader("data: "+textFrame(t, "par")+"\n\n")), false)
	_, _, _, err := collectResult(t, stream)
	var transient *core.TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("Recv = %v, want a transient error", err)
	}
	if !strings.Contains(err.Error(), "completion signal") {
		t.Fatalf("error = %v, want the truncation message", err)
	}
}
