package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTasksReadOnly(t *testing.T) {
	c := testConfig(t)
	app := newShareTestServer(t, c)
	check := func(method, path, site string, ui bool, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = "192.0.2.55:12345"
		if ui {
			r.Header.Set("X-StreamServer-UI", "1")
		}
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s got %d %+v", method, path, w.Code, w.Header())
		}
		return w.Body.String()
	}
	for _, path := range []string{"/tasks", "/_ui/tasks.js", "/_ui/tasks.css"} {
		check("GET", path, "", false, 200)
	}
	check("GET", "/_ui/tasks", "", false, 403)
	check("GET", "/_ui/tasks", "cross-site", true, 403)
	for _, verb := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		check(verb, "/_ui/tasks", "", true, 405)
	}
	seg := seedShareVideo(t, app, "影片")
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	shareRequest(t, app, seg, 200)
	raw := check("GET", "/_ui/tasks", "same-origin", true, 200)
	var d taskReport
	if e := json.Unmarshal([]byte(raw), &d); e != nil {
		t.Fatal(e)
	}
	if d.Hits != 1 || d.Starts != 0 || len(d.Live) != 0 || len(d.Recent) != 1 || d.Recent[0].File != "test.mkv" || d.Recent[0].State != "cached" || d.Recent[0].Bytes != 188 || d.Recent[0].TSBitrate != 752 {
		t.Fatalf("bad cache report %s", raw)
	}
	for _, unsafe := range []string{filepath.Base(filepath.Dir(c.Shares["影片"])), "192.0.2.55", "_ts/", "m3u8", "http:"} {
		if strings.Contains(raw, unsafe) {
			t.Fatalf("unexpected %q in %s", unsafe, raw)
		}
	}
	if strings.Contains(shareRequest(t, app, "/health", 200), "test.mkv") {
		t.Fatal("public health leaked a filename")
	}
	s := app.jobs
	s.mu.Lock()
	for i := 0; i < recentLimit+5; i++ {
		s.recordLocked(taskView{Position: float64(i)})
	}
	s.mu.Unlock()
	if rec := s.report().Recent; len(rec) != recentLimit || rec[0].Position != recentLimit+4 || rec[recentLimit-1].Position != 5 {
		t.Fatal("history size or order")
	}
	for i := range s.recent {
		s.recent[i].when = time.Now().Add(-recentWindow - time.Second)
	}
	if len(s.report().Recent) != 0 {
		t.Fatal("expired data visible")
	}
}

func TestTaskLifecycle(t *testing.T) {
	c := testConfig(t)
	app := newShareTestServer(t, c)
	s := app.jobs
	p, _ := c.parse(nil)
	m, err := newMovie(source{path: filepath.Join(c.Shares["影片"], "测试.mkv")}, probeInfo{preferred: 3, audio: []int{1, 3}, duration: 15, fps: rate{24, 1}, hdr: detectHDR("smpte2084", "", "", "")}, p, "amf")
	if err != nil {
		t.Fatal(err)
	}
	// The occupied worker keeps both clients in the same queued request.
	s.acquire(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.get(ctx, m, 2); done <- err }()
	}
	for deadline := time.Now().Add(2 * time.Second); s.snapshot().Joined < 1; {
		if time.Now().After(deadline) {
			t.Fatal("did not join")
		}
		time.Sleep(time.Millisecond)
	}
	d := s.report()
	if d.Queued != 1 || len(d.Live) != 1 || d.Live[0].Waiters != 2 || d.Live[0].State != "queued" {
		t.Fatalf("bad queued state %+v", d)
	}
	cancel()
	<-done
	<-done
	s.wg.Wait()
	s.release()
	if d = s.report(); len(d.Live) != 0 || len(d.Recent) != 0 {
		t.Fatal("cancelled job lingered")
	}

	// Simulate the segment boundaries of a sequential software fallback.
	s.encoder = "amf"
	j := &task{movie: m, index: 2, started: time.Now().Add(-time.Second), encoder: "software"}
	current := &segment{job: j, done: make(chan struct{}), waiters: 1}
	s.pending[m.key(2)] = current
	d = s.report()
	if len(d.Live) != 1 || d.Live[0].Encoder != "software" || d.Live[0].State != "encoding" || d.Live[0].AudioTrack != 2 || d.Live[0].HDR != "PQ" || d.Live[0].Position != 4 {
		t.Fatalf("bad live state %+v", d)
	}
	tmp := filepath.Join(s.cache.dir, "sample.part")
	buf := make([]byte, 188)
	buf[0] = 0x47
	if e := os.WriteFile(tmp, buf, 0600); e != nil {
		t.Fatal(e)
	}
	next := s.publish(m, 2, 5, current, tmp, buf)
	d = s.report()
	if next == nil || len(d.Live) != 1 || d.Live[0].Position != 6 || len(d.Recent) != 1 || d.Recent[0].Position != 4 || d.Recent[0].Speed <= 0 || d.Recent[0].State != "produced" {
		t.Fatalf("bad next segment %+v", d)
	}
	s.fail(m, 3, next, os.ErrInvalid)
	d = s.report()
	if len(d.Live) != 0 || len(d.Recent) != 2 || d.Recent[0].State != "failed" || d.Failures != 1 {
		t.Fatalf("bad failure %+v", d)
	}
}
