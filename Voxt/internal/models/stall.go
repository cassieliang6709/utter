package models

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// downloadStallTimeout is how long a Hub model download may receive no
// header or body bytes before the stalled connection is aborted so hfhub
// can retry with Range resume instead of hanging indefinitely.
var downloadStallTimeout = 30 * time.Second

// withStallTimeout returns a shallow copy of c whose transport aborts any
// request that stalls without header or body progress for longer than stall.
func withStallTimeout(c *http.Client, stall time.Duration) *http.Client {
	if stall <= 0 {
		return c
	}
	var out http.Client
	if c != nil {
		out = *c
	}
	base := out.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	out.Transport = &stallTransport{base: base, stall: stall}
	return &out
}

type stallTransport struct {
	base  http.RoundTripper
	stall time.Duration
}

func (t *stallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	var stalled atomic.Bool
	timer := time.AfterFunc(t.stall, func() {
		stalled.Store(true)
		cancel()
	})
	resp, err := t.base.RoundTrip(req.Clone(ctx))
	timer.Stop()
	if err != nil {
		cancel()
		if stalled.Load() && req.Context().Err() == nil {
			return nil, fmt.Errorf("download stalled: no response headers for %s: %w", t.stall, err)
		}
		return nil, err
	}
	if resp.Body == nil {
		cancel()
		return resp, nil
	}
	resp.Body = &stallBody{
		rc:      resp.Body,
		parent:  req.Context(),
		cancel:  cancel,
		stall:   t.stall,
		stalled: &stalled,
	}
	return resp, nil
}

type stallBody struct {
	rc      io.ReadCloser
	parent  context.Context
	cancel  context.CancelFunc
	stall   time.Duration
	stalled *atomic.Bool
}

func (b *stallBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(b.stall, func() {
		b.stalled.Store(true)
		b.cancel()
		_ = b.rc.Close()
	})
	n, err := b.rc.Read(p)
	timer.Stop()
	if err != nil && b.stalled.Load() && b.parent.Err() == nil {
		return n, fmt.Errorf("download stalled: no data for %s: %w", b.stall, err)
	}
	return n, err
}

func (b *stallBody) Close() error {
	b.cancel()
	return b.rc.Close()
}
