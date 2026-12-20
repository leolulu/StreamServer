package transcode

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

func TestRecentTasks(t *testing.T) {
	s := NewScheduler(t.Context(), makeCache(t, 1<<20), "", "software", false, 1)
	defer s.Close()
	s.mu.Lock()
	for i := 0; i < recentLimit+5; i++ {
		s.recordLocked(TaskView{Position: float64(i)})
	}
	s.mu.Unlock()
	if rec := s.Report().Recent; len(rec) != recentLimit || rec[0].Position != recentLimit+4 || rec[recentLimit-1].Position != 5 {
		t.Fatal("history size or order")
	}
	for i := range s.recent {
		s.recent[i].when = time.Now().Add(-recentWindow - time.Second)
	}
	if len(s.Report().Recent) != 0 {
		t.Fatal("expired data visible")
	}
}

func TestTaskLifecycle(t *testing.T) {
	s := NewScheduler(t.Context(), makeCache(t, 1<<20), "", "software", false, 1)
	defer s.Close()
	p := testParams()
	m, err := NewMovie(share.File{Path: filepath.Join(t.TempDir(), "测试.mkv")}, Info{preferred: 3, audio: []int{1, 3}, Duration: 15, FPS: config.Rate{Num: 24, Den: 1}, hdr: detectHDR("smpte2084", "", "", "")}, p, "amf")
	if err != nil {
		t.Fatal(err)
	}
	// The occupied worker keeps both clients in the same queued request.
	s.acquire(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.Get(ctx, m, 2); done <- err }()
	}
	for deadline := time.Now().Add(2 * time.Second); s.Snapshot().Joined < 1; {
		if time.Now().After(deadline) {
			t.Fatal("did not join")
		}
		time.Sleep(time.Millisecond)
	}
	d := s.Report()
	if d.Queued != 1 || len(d.Live) != 1 || d.Live[0].Waiters != 2 || d.Live[0].State != "queued" {
		t.Fatalf("bad queued state %+v", d)
	}
	cancel()
	<-done
	<-done
	s.wg.Wait()
	s.release()
	if d = s.Report(); len(d.Live) != 0 || len(d.Recent) != 0 {
		t.Fatal("cancelled job lingered")
	}

	// Simulate the segment boundaries of a sequential software fallback.
	s.encoder = "amf"
	j := &task{movie: m, index: 2, started: time.Now().Add(-time.Second), encoder: "software"}
	current := &segment{job: j, done: make(chan struct{}), waiters: 1}
	s.pending[m.Key(2)] = current
	d = s.Report()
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
	d = s.Report()
	if next == nil || len(d.Live) != 1 || d.Live[0].Position != 6 || len(d.Recent) != 1 || d.Recent[0].Position != 4 || d.Recent[0].Speed <= 0 || d.Recent[0].State != "produced" {
		t.Fatalf("bad next segment %+v", d)
	}
	s.fail(m, 3, next, os.ErrInvalid)
	d = s.Report()
	if len(d.Live) != 0 || len(d.Recent) != 2 || d.Recent[0].State != "failed" || d.Failures != 1 {
		t.Fatalf("bad failure %+v", d)
	}
}
