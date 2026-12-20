package transcode

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/process"
)

var errRetryDecode = errors.New("retry with software decoding")
var errSubtitle = errors.New("字幕提取失败")
var errInvalidSegment = errors.New("分段校验失败")

// Metrics contains aggregate counters suitable for the public health endpoint.
type Metrics struct {
	Workers      int   `json:"active_workers"`
	Pending      int   `json:"pending_segments"`
	Hits         int64 `json:"cache_hits"`
	Joined       int64 `json:"shared_requests"`
	Starts       int64 `json:"ffmpeg_starts"`
	Completed    int64 `json:"segments_created"`
	Failures     int64 `json:"failures"`
	CacheBytes   int64 `json:"cache_bytes"`
	CacheEntries int   `json:"cache_entries"`
}

type segment struct {
	job     *task
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	data    []byte
	err     error
}

// Scheduler shares work across requests and owns access to the segment cache.
type Scheduler struct {
	ctx             context.Context
	stop            context.CancelFunc
	mu              sync.Mutex
	wg              sync.WaitGroup
	cache           *Cache
	binary, encoder string
	fallback        bool
	limit           int
	waiting         []chan struct{}
	pending         map[string]*segment
	stats           Metrics
	recent          [recentLimit]recentSegment
	nextRecent      int
	configError     bool
	transfer        transferStats
	lastFailure     string
}

func NewScheduler(parent context.Context, cache *Cache, binary, encoder string, fallback bool, workers int) *Scheduler {
	ctx, stop := context.WithCancel(parent)
	return &Scheduler{ctx: ctx, stop: stop, cache: cache, binary: binary, encoder: encoder, fallback: fallback, limit: workers, pending: make(map[string]*segment)}
}

// Plan preserves the encoder and fallback policy selected when a playlist opened.
type Plan struct {
	Encoder  string
	fallback bool
}

func (s *Scheduler) Plan() *Plan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &Plan{s.encoder, s.fallback}
}

// Let existing jobs drain when the limit shrinks. Newly available slots go
// to queued work in arrival order, including slots added by a config reload.
func (s *Scheduler) grantLocked() {
	for len(s.waiting) > 0 && s.stats.Workers < s.limit {
		s.stats.Workers++
		close(s.waiting[0])
		s.waiting = s.waiting[1:]
	}
}

func (s *Scheduler) acquire(ctx context.Context) bool {
	ready := make(chan struct{})
	s.mu.Lock()
	s.waiting = append(s.waiting, ready)
	s.grantLocked()
	s.mu.Unlock()
	select {
	case <-ready:
		return true
	case <-ctx.Done():
		s.mu.Lock()
		if i := slices.Index(s.waiting, ready); i >= 0 {
			s.waiting = slices.Delete(s.waiting, i, i+1)
		} else {
			s.stats.Workers--
			s.grantLocked()
		}
		s.mu.Unlock()
		return false
	}
}

func (s *Scheduler) release() {
	s.mu.Lock()
	s.stats.Workers--
	s.grantLocked()
	s.mu.Unlock()
}

// Configure applies new limits to the shared scheduler without cancelling active work.
func (s *Scheduler) Configure(c config.Config, selected string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.encoder, s.fallback = selected, c.Encoder == "auto"
	s.cache.limit = c.CacheMiB << 20
	s.cache.evict()
	s.limit = c.Workers
	s.grantLocked()
}

func (s *Scheduler) DetectEncoder(ctx context.Context, pref string) (string, error) {
	return DetectEncoder(ctx, s.binary, pref)
}

func (s *Scheduler) SetConfigError(failed bool) {
	s.mu.Lock()
	s.configError = failed
	s.mu.Unlock()
}

func (s *Scheduler) Close() {
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Scheduler) Snapshot() Metrics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.metricsLocked()
}

func (s *Scheduler) metricsLocked() Metrics {
	m := s.stats
	m.Pending = len(s.pending)
	m.CacheBytes = s.cache.used
	m.CacheEntries = len(s.cache.files)
	return m
}

func (m *Movie) Key(n int) string { return "v1-" + m.ID + "-" + strconv.Itoa(n) + ".chunk" }

// Get returns one segment. Cancelling a request leaves the encoder running
// when another client is still waiting for the same segment.
func (s *Scheduler) Get(ctx context.Context, m *Movie, n int) ([]byte, error) {
	key := m.Key(n)
	for {
		s.mu.Lock()
		if s.ctx.Err() != nil || ctx.Err() != nil {
			s.mu.Unlock()
			return nil, context.Canceled
		}
		if data := s.cache.get(key); data != nil {
			s.stats.Hits++
			s.recordLocked((&task{movie: m, index: n}).view("cached", len(data)))
			s.mu.Unlock()
			return data, nil
		}
		p := s.pending[key]
		if p == nil {
			job, cancel := context.WithCancel(s.ctx)
			p = &segment{done: make(chan struct{}), cancel: cancel, job: &task{movie: m, index: n, queued: time.Now()}}
			s.pending[key] = p
			s.wg.Add(1)
			go s.run(job, m, n, p)
		} else {
			s.stats.Joined++
		}
		p.waiters++
		s.mu.Unlock()
		select {
		case <-p.done:
			// The last client may have cancelled just before this one joined.
			if errors.Is(p.err, context.Canceled) && ctx.Err() == nil && s.ctx.Err() == nil {
				continue
			}
			return p.data, p.err
		case <-ctx.Done():
			s.mu.Lock()
			p.waiters--
			if p.waiters == 0 && s.pending[key] == p {
				p.cancel()
			}
			s.mu.Unlock()
			return nil, ctx.Err()
		}
	}
}

func (s *Scheduler) run(ctx context.Context, m *Movie, n int, p *segment) {
	defer s.wg.Done()
	defer p.cancel()
	if !s.acquire(ctx) {
		s.fail(m, n, p, ctx.Err())
		return
	}
	defer s.release()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if m.Watch != nil {
		go m.Watch(ctx, stop)
	}
	plan := m.Plan
	if plan == nil {
		plan = s.Plan()
	}
	n, p, err := s.encode(ctx, m, n, p, plan.Encoder, m.decoder)
	if err == errRetryDecode && ctx.Err() == nil {
		// Resume at the first unpublished segment, keeping the selected encoder.
		n, p, err = s.encode(ctx, m, n, p, plan.Encoder, nil)
	}
	if err != nil && !errors.Is(err, errSubtitle) && ctx.Err() == nil && plan.fallback && plan.Encoder != "software" {
		log.Printf("硬件编码失败，重试软件编码: %v", err)
		n, p, err = s.encode(ctx, m, n, p, "software", nil)
	}
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		s.fail(m, n, p, err)
	}
}

func (s *Scheduler) fail(m *Movie, n int, p *segment, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !errors.Is(err, context.Canceled) {
		s.stats.Failures++
		v := p.job.view("failed", 0)
		v.Problem = failureReason(err)
		s.lastFailure = v.Problem
		s.recordLocked(v)
		log.Printf("转码失败 %s #%d: %v", m.ID[:8], n, err)
	}
	p.err = err
	delete(s.pending, m.Key(n))
	close(p.done)
}

// Run sequential requests in the same encoder. Reserve at most one adjacent
// segment. If nobody requests it before it closes, stop instead of encoding
// the remainder. Never force a different seek to follow this run.
func (s *Scheduler) publish(m *Movie, n, end int, p *segment, tmp string, data []byte) *segment {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := m.Key(n)
	if err := s.cache.Put(key, tmp, int64(len(data))); err != nil {
		log.Printf("缓存写入失败: %v", err)
	}
	s.stats.Completed++
	j := p.job
	if j.first == 0 && !j.queued.IsZero() {
		j.first = max(1, time.Since(j.queued).Milliseconds())
	}
	j.seconds += m.length(n)
	if elapsed := time.Since(j.started).Seconds(); elapsed > 0 {
		j.speed = j.seconds / elapsed
	}
	s.recordLocked(j.view("produced", len(data)))
	p.data = data
	delete(s.pending, key)
	close(p.done)
	if n+1 >= end || n+1 >= m.Count-1 || p.waiters == 0 || s.ctx.Err() != nil {
		return nil
	}
	next := m.Key(n + 1)
	if s.cache.files[next] != nil || s.pending[next] != nil {
		return nil
	}
	j.index = n + 1
	q := &segment{done: make(chan struct{}), cancel: p.cancel, job: j}
	s.pending[next] = q
	return q
}

func (s *Scheduler) encode(parent context.Context, m *Movie, first int, p *segment, encoder string, decoder *d3d11Decoder) (int, *segment, error) {
	s.mu.Lock()
	if p.job.started.IsZero() && !p.job.queued.IsZero() {
		p.job.queueMS = time.Since(p.job.queued).Milliseconds()
	}
	p.job.started, p.job.encoder = time.Now(), encoder
	if decoder != nil && p.job.started.Before(decoder.retryAfter) {
		decoder = nil
	}
	p.job.decoder = "software"
	p.job.fallback = (decoder == nil && m.decoder != nil) || (m.Plan != nil && m.Plan.Encoder != encoder)
	p.job.previous = nil
	if decoder != nil {
		p.job.decoder = "d3d11va"
	}
	p.job.seconds, p.job.speed = 0, 0
	s.mu.Unlock()
	dir, err := os.MkdirTemp(s.cache.dir, ".streamserver-run-")
	if err != nil {
		return first, p, err
	}
	defer cleanParts(dir)
	// Bound individual processes even if an input is corrupt or stops responding.
	end := min(m.Count, first+30)
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if m.sub.Render == "text" {
		// The attachment set is local to this run, including any fallback.
		window := *m
		m = &window
		if err := m.prepareText(ctx, s.binary, dir, first, end); err != nil {
			return first, p, fmt.Errorf("%w: %w", errSubtitle, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "window.ass")); os.IsNotExist(err) {
			m.sub = Track{}
		}
	}
	cmd := exec.CommandContext(ctx, s.binary, m.command(encoder, decoder, first, end, "%d.part")...)
	process.HideConsole(cmd)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return first, p, err
	}
	launched := time.Now()
	if err = cmd.Start(); err != nil {
		return first, p, err
	}
	s.mu.Lock()
	s.stats.Starts++
	job := p.job
	job.process = process.Track(cmd.Process.Pid, launched)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		job.previous = job.process.Sample()
		job.process.Close()
		s.mu.Unlock()
	}()
	scan := bufio.NewScanner(stdout)
	n := first
	for scan.Scan() {
		cols := strings.Split(scan.Text(), ",")
		base := strconv.Itoa(n) + ".part"
		if len(cols) != 3 || cols[0] != base {
			err = fmt.Errorf("%w: unexpected FFmpeg segment: %q", errInvalidSegment, scan.Text())
			break
		}
		from, e1 := strconv.ParseFloat(cols[1], 64)
		to, e2 := strconv.ParseFloat(cols[2], 64)
		if e1 != nil || e2 != nil || math.Abs(to-from-m.length(n)) > math.Max(0.1, 1.5/m.FPS.Value()) {
			err = fmt.Errorf("%w: 片段时长异常 %q, expected %.6f", errInvalidSegment, scan.Text(), m.length(n))
			break
		}
		tmp := filepath.Join(dir, base)
		data, readErr := os.ReadFile(tmp)
		if readErr != nil {
			err = readErr
			break
		}
		if !ValidTS(data) {
			err = fmt.Errorf("%w: 无效的 MPEG-TS 片段", errInvalidSegment)
			break
		}
		p = s.publish(m, n, end, p, tmp, data)
		n++
		if p == nil {
			break
		}
	}
	if p == nil || err != nil {
		cancel()
	}
	if scan.Err() != nil && err == nil {
		err = scan.Err()
	}
	waitErr := cmd.Wait()
	if p == nil {
		return n, nil, nil
	}
	if decoder != nil && parent.Err() == nil {
		// Only penalize an actual failed FFmpeg attempt. A cancelled seek,
		// disconnected share or subtitle preparation failure says nothing
		// about decoder support. The probe cache bounds the lifetime of this state.
		s.mu.Lock()
		decoder.retryAfter = time.Now().Add(5 * time.Minute)
		s.mu.Unlock()
		return n, p, errRetryDecode
	}
	if err == nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if waitErr != nil {
			err = waitErr
		} else {
			err = errors.New("转码器未产生目标片段")
		}
	}
	tail := strings.TrimSpace(stderr.String())
	if len(tail) > 1200 {
		tail = tail[len(tail)-1200:]
	}
	return n, p, fmt.Errorf("%w %s", err, tail)
}
