package openai

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// idleReader fails a read when the body stays silent for longer than timeout.
type idleReader struct {
	body    io.ReadCloser
	timeout time.Duration

	chunks chan chunk
	done   chan struct{}
	once   sync.Once

	buf []byte // bytes received but not yet returned
	err error  // terminal error reported by the pump
}

type chunk struct {
	data []byte
	err  error
}

func newIdleReader(body io.ReadCloser, timeout time.Duration) *idleReader {
	r := &idleReader{
		body:    body,
		timeout: timeout,
		chunks:  make(chan chunk, 8),
		done:    make(chan struct{}),
	}
	go r.pump()

	return r
}

// pump copies the body into chunks until the body ends or the reader closes.
func (r *idleReader) pump() {
	defer close(r.chunks)

	for {
		buf := make([]byte, 16<<10)
		n, err := r.body.Read(buf)
		c := chunk{data: buf[:n], err: err}
		select {
		case r.chunks <- c:
		case <-r.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// Read implements io.Reader.
func (r *idleReader) Read(p []byte) (int, error) {
	for {
		if len(r.buf) > 0 {
			n := copy(p, r.buf)
			r.buf = r.buf[n:]

			return n, nil
		}
		if r.err != nil {
			return 0, r.err
		}

		c, err := r.recv()
		if err != nil {
			return 0, err
		}
		r.buf = c.data
		if c.err != nil {
			r.err = c.err
		}
	}
}

// recv returns the next chunk or fails once the timeout elapses.
func (r *idleReader) recv() (chunk, error) {
	timer := time.NewTimer(r.timeout)
	defer timer.Stop()

	select {
	case c, ok := <-r.chunks:
		if !ok {
			return chunk{}, io.EOF
		}

		return c, nil
	case <-timer.C:
		// Stop the pump; the body close is what unblocks a read in flight.
		_ = r.Close()

		return chunk{}, fmt.Errorf("stream idle for %s: %w", r.timeout, context.DeadlineExceeded)
	}
}

// Close implements io.Closer. It is safe to call more than once.
func (r *idleReader) Close() error {
	var err error
	r.once.Do(func() {
		close(r.done)
		err = r.body.Close()
	})

	return err
}
