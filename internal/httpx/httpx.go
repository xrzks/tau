// Package httpx builds the outbound HTTP client shared by the provider and the
// web tools.
package httpx

import (
	"fmt"
	"net"
	"net/http"
	"time"
)

const (
	// dialTimeout bounds the TCP connect, including name resolution.
	dialTimeout = 10 * time.Second
	// tlsHandshakeTimeout bounds the handshake after the connect.
	tlsHandshakeTimeout = 10 * time.Second
	// keepAlive is the interval between probes on an idle connection.
	keepAlive = 30 * time.Second
)

// StatusError is a non-2xx response. Body is the response body as read by the
// caller, or an extracted message.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	msg := e.Body
	if msg == "" {
		msg = http.StatusText(e.Status)
	}

	return fmt.Sprintf("%d: %s", e.Status, msg)
}

// NewClient returns a client whose transport bounds the dial, the TLS
// handshake and the wait for response headers. The pool and HTTP/2 settings it
// does not name are http.DefaultTransport's.
func NewClient(headerTimeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: keepAlive,
			}).DialContext,
			TLSHandshakeTimeout:   tlsHandshakeTimeout,
			ResponseHeaderTimeout: headerTimeout,
		},
	}
}
