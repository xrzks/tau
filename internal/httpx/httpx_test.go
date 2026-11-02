package httpx

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStatusErrorUsesTheBody(t *testing.T) {
	err := &StatusError{Status: http.StatusTooManyRequests, Body: "slow down"}
	if got, want := err.Error(), "429: slow down"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestStatusErrorFallsBackToTheStatusText(t *testing.T) {
	err := &StatusError{Status: http.StatusServiceUnavailable}
	if got, want := err.Error(), "503: Service Unavailable"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestNewClientSetsEveryTimeout(t *testing.T) {
	client := NewClient(7 * time.Second)
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport = %T, want *http.Transport", client.Transport)
	}
	if tr.ResponseHeaderTimeout != 7*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 7s", tr.ResponseHeaderTimeout)
	}
	if tr.TLSHandshakeTimeout != tlsHandshakeTimeout {
		t.Fatalf("TLSHandshakeTimeout = %v, want %v", tr.TLSHandshakeTimeout, tlsHandshakeTimeout)
	}
	if tr.DialContext == nil {
		t.Fatal("DialContext is nil, want a dialer with a timeout")
	}
	if tr.Proxy == nil {
		t.Fatal("Proxy is nil, want ProxyFromEnvironment")
	}
}

func TestNewClientBoundsTheWaitForHeaders(t *testing.T) {
	unblock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-unblock
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(unblock) })

	start := time.Now()
	resp, err := NewClient(50 * time.Millisecond).Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("request succeeded, want a header timeout")
	}
	var nerr net.Error
	if !errors.As(err, &nerr) || !nerr.Timeout() {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("request took %v, want the header timeout to fire", elapsed)
	}
}
