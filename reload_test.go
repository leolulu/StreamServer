package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReloadSnapshots(t *testing.T) {
	c := testConfig(t)
	path := filepath.Join(c.Shares["影片"], "config.toml")
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file := localConfig{path: path, applied: initial}
	app := newShareTestServer(t, c)
	var l liveServer
	l.current.Store(app)
	seg := seedShareVideo(t, app, "影片")
	original := shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	apply := func(data []byte, wantErr bool) {
		t.Helper()
		old := l.current.Load()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if ln, err := file.poll(t.Context(), &l); ln != nil || err != nil || l.current.Load() != old {
			t.Fatal("partial write applied")
		}
		ln, err := file.poll(t.Context(), &l)
		if ln != nil {
			ln.Close()
			t.Fatal("unexpected listener")
		}
		if (err != nil) != wantErr || (wantErr && l.current.Load() != old) {
			t.Fatalf("reload: %v %v", err, wantErr)
		}
	}
	apply([]byte("[invalid"), true)
	shareRequest(t, l.current.Load(), seg, 200)
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	apply(bytes.ReplaceAll(initial, []byte("127.0.0.1:0"), []byte(occupied.Addr().String())), true)
	next := strings.NewReplacer("3M", "640k", "workers = 2", "workers = 4", "cache_mib = 8", "cache_mib = 12").Replace(string(initial))
	apply([]byte(next), false)
	now := l.current.Load()
	if now.cfg.Defaults.Bitrate != "640k" || app.cfg.Defaults.Bitrate != "3M" || now.jobs.report().Limit != 4 || now.jobs.report().CacheLimit != 12<<20 {
		t.Fatal("settings were not atomically applied")
	}
	if shareRequest(t, now, "/影片/test.mkv.m3u8", 200) == original {
		t.Fatal("default params unchanged")
	}
	shareRequest(t, now, seg, 200)
	apply([]byte(strings.Replace(next, "'影片'", "'改名'", 1)), false)
	shareRequest(t, l.current.Load(), seg, 410)
	shareRequest(t, l.current.Load(), "/影片/test.mkv.m3u8", 404)
	shareRequest(t, l.current.Load(), "/改名/test.mkv.m3u8", 200)
	file.listen, file.encoder = "127.0.0.1:1234", "amf"
	overrides, err := file.decode(initial)
	if err != nil || overrides.Listen != file.listen || overrides.Encoder != "amf" {
		t.Fatal("CLI override lost")
	}
}

func TestWorkerResize(t *testing.T) {
	s := newScheduler(t.Context(), makeCache(t, 1<<20), "", "software", false, 2)
	defer s.close()
	if !s.acquire(t.Context()) || !s.acquire(t.Context()) {
		t.Fatal("initial slots")
	}
	c := testConfig(t)
	c.Workers = 1
	s.configure(c, "software")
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
	s.configure(c, "software")
	if !<-got || s.snapshot().Workers != 2 {
		t.Fatal("increase did not unblock task")
	}
	s.release()
	s.release()
	if s.snapshot().Workers != 0 {
		t.Fatal("worker leaked")
	}
}

func TestCountDeliveredBytes(t *testing.T) {
	app := newShareTestServer(t, testConfig(t))
	seg := seedShareVideo(t, app, "影片")
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	for _, step := range []struct {
		method, rng string
		code        int
		total       int64
	}{
		{"GET", "", 200, 188}, {"HEAD", "", 200, 188}, {"GET", "bytes=1-10", 206, 198}, {"GET", "bytes=1000-", 416, 198},
	} {
		req := httptest.NewRequest(step.method, seg, nil)
		if step.rng != "" {
			req.Header.Set("Range", step.rng)
		}
		record := httptest.NewRecorder()
		app.ServeHTTP(record, req)
		if record.Code != step.code || app.jobs.report().SentBytes != step.total {
			t.Fatalf("wrong bytes: %+v, %d", step, app.jobs.report().SentBytes)
		}
	}
	var tr transferStats
	now := time.Unix(1000, 0)
	tr.add(now, 5000)
	tr.add(now.Add(-5*time.Second), 800)
	if total, bps := tr.snapshot(now.Add(time.Second)); total != 5800 || bps != 8000 {
		t.Fatal(total, bps)
	}
	if _, bps := tr.snapshot(now.Add(6 * time.Second)); bps != 0 {
		t.Fatal("old traffic retained")
	}
	for _, err := range []error{errors.New("C:/sensitive/test.mkv"), context.DeadlineExceeded, errInvalidSegment, errSubtitle, os.ErrPermission} {
		if msg := failureReason(err); msg == "" || strings.Contains(msg, "sensitive") {
			t.Fatal(msg)
		}
	}
}
