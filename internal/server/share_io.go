package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"streamserver/internal/share"
)

// Filesystem calls such as Stat and ReadDir on Windows can outlive an HTTP
// request. Each root has its own small budget, separate from encoder slots.
type shareAccess struct {
	root    string
	files   chan struct{}
	probes  chan struct{}
	timeout time.Duration
}

func newShareAccess(root string, workers int) *shareAccess {
	return &shareAccess{root: root, files: make(chan struct{}, 4), probes: make(chan struct{}, workers), timeout: 5 * time.Second}
}

func (s *server) shareFor(name string) *shareAccess {
	alias, _, _ := strings.Cut(name, "/")
	return s.access[alias]
}

func shareIO[T any](parent context.Context, a *shareAccess, operation func() (T, error)) (T, error) {
	var zero T
	if a == nil {
		return zero, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(parent, a.timeout)
	defer cancel()
	select {
	case a.files <- struct{}{}:
	case <-ctx.Done():
		return zero, share.ErrUnavailable
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		// Hold the slot until the OS returns, even if the caller has left.
		defer func() { <-a.files }()
		if ctx.Err() != nil {
			return
		}
		value, err := operation()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, share.ErrUnavailable
	}
}

func (s *server) lookup(ctx context.Context, name string) (share.File, error) {
	return shareIO(ctx, s.shareFor(name), func() (share.File, error) {
		return share.Lookup(s.cfg.Shares, name)
	})
}

func (a *shareAccess) sidecar(ctx context.Context, video share.File, name string) (share.File, error) {
	return shareIO(ctx, a, func() (share.File, error) {
		return share.Sidecar(video, name)
	})
}

// An input may disappear while FFmpeg is already reading it. Stop only that
// input's job instead of leaving a worker stuck until the long encode timeout.
func (a *shareAccess) watch(ctx context.Context, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(a.timeout)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st, err := shareIO(ctx, a, func() (os.FileInfo, error) { return os.Stat(a.root) })
			if err != nil || !st.IsDir() {
				stop(share.ErrUnavailable)
				return
			}
		}
	}
}

func shareError(w http.ResponseWriter, err error, status int, msg string) {
	if errors.Is(err, share.ErrUnavailable) {
		w.Header().Set("Retry-After", "2")
		http.Error(w, share.ErrUnavailable.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, msg, status)
}
