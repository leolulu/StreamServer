package transcode

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"streamserver/internal/config"
)

func TestOneListenerCancels(t *testing.T) {
	s := NewScheduler(t.Context(), makeCache(t, 1000), "", "software", false, 1)
	defer s.Close()
	m := &Movie{ID: strings.Repeat("b", 32), Count: 1}
	job, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &segment{done: make(chan struct{}), cancel: cancel, waiters: 1}
	s.pending[m.Key(0)] = p
	ctx, leave := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := s.Get(ctx, m, 0); done <- err }()
	for until := time.Now().Add(2 * time.Second); s.Snapshot().Joined == 0; {
		if time.Now().After(until) {
			leave()
			t.Fatal("did not join")
		}
		time.Sleep(time.Millisecond)
	}
	leave()
	if !errors.Is(<-done, context.Canceled) || job.Err() != nil {
		t.Fatal("cancel disrupted active client")
	}
}

func TestWorkerResize(t *testing.T) {
	s := NewScheduler(t.Context(), makeCache(t, 1<<20), "", "software", false, 2)
	defer s.Close()
	if !s.acquire(t.Context()) || !s.acquire(t.Context()) {
		t.Fatal("initial slots")
	}
	c := config.Config{CacheMiB: 8}
	c.Workers = 1
	s.Configure(c, "software")
	s.release()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got := make(chan bool, 1)
	go func() { got <- s.acquire(ctx) }()
	for {
		s.mu.Lock()
		wait := len(s.waiting)
		s.mu.Unlock()
		select {
		case <-got:
			t.Fatal("started above reduced limit")
		case <-ctx.Done():
			t.Fatal("missing waiter")
		default:
		}
		if wait == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	c.Workers = 2
	s.Configure(c, "software")
	if !<-got || s.Snapshot().Workers != 2 {
		t.Fatal("increase did not unblock task")
	}
	s.release()
	s.release()
	if s.Snapshot().Workers != 0 {
		t.Fatal("worker leaked")
	}
}
