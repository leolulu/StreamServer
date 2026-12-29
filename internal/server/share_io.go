package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"syscall"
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

func logShareError(action string, err error) {
	var code syscall.Errno
	if errors.As(err, &code) {
		log.Printf("%s失败 (系统错误 %d): %v", action, code, err)
		return
	}
	log.Printf("%s失败: %v", action, err)
}

func shareIO[T any](parent context.Context, a *shareAccess, action string, operation func() (T, error)) (T, error) {
	var zero T
	if a == nil {
		return zero, os.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(parent, a.timeout)
	defer cancel()
	timeout := func(stage string) error {
		if ctx.Err() == context.DeadlineExceeded {
			log.Printf("%s超时 (%s, %s): %s", action, stage, a.timeout, a.root)
		}
		return share.ErrUnavailable
	}
	select {
	case a.files <- struct{}{}:
	case <-ctx.Done():
		return zero, timeout("等待空闲名额")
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
		// Log the OS result even if the caller already hit the I/O deadline.
		// Invalid URLs and rejected file types return the bare sentinel.
		if err != nil && err != os.ErrNotExist {
			logShareError(action, err)
		}
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, timeout("文件系统访问")
	}
}

func (s *server) lookup(ctx context.Context, name string) (share.File, error) {
	return shareIO(ctx, s.shareFor(name), "查找视频", func() (share.File, error) {
		return share.Lookup(s.cfg.Shares, name)
	})
}

func (a *shareAccess) sidecar(ctx context.Context, video share.File, name string) (share.File, error) {
	return shareIO(ctx, a, "查找外挂字幕", func() (share.File, error) {
		return share.Sidecar(a.root, video, name)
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
			st, err := shareIO(ctx, a, "检查转码源目录", func() (os.FileInfo, error) { return os.Stat(a.root) })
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
