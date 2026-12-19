package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"
)

var errShareUnavailable = errors.New("共享目录暂时无法访问，请检查设备、网络或读取权限")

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

func shareIO[T any](parent context.Context, share *shareAccess, operation func() (T, error)) (T, error) {
	var zero T
	if share == nil {
		return zero, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(parent, share.timeout)
	defer cancel()
	select {
	case share.files <- struct{}{}:
	case <-ctx.Done():
		return zero, errShareUnavailable
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		// Hold the slot until the OS returns, even if the caller has left.
		defer func() { <-share.files }()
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
		return zero, errShareUnavailable
	}
}

func (s *server) lookup(ctx context.Context, name string) (source, error) {
	return shareIO(ctx, s.shareFor(name), func() (source, error) {
		path, st, err := resolveFile(s.cfg.Shares, name)
		if err != nil {
			return source{}, err
		}
		return fingerprint(path, st), nil
	})
}

// An input may disappear while FFmpeg is already reading it. Stop only that
// input's job instead of leaving a worker stuck until the long encode timeout.
func (share *shareAccess) watch(ctx context.Context, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(share.timeout)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			st, err := shareIO(ctx, share, func() (os.FileInfo, error) { return os.Stat(share.root) })
			if err != nil || !st.IsDir() {
				stop(errShareUnavailable)
				return
			}
		}
	}
}

func shareError(w http.ResponseWriter, err error, status int, msg string) {
	if errors.Is(err, errShareUnavailable) {
		w.Header().Set("Retry-After", "2")
		http.Error(w, errShareUnavailable.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, msg, status)
}
