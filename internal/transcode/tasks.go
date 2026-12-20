package transcode

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"streamserver/internal/process"
	"streamserver/internal/share"
)

// Every in-flight segment belongs to a single run. A joined request does not
// create a new task, and sequential segments share the same start timestamp.
// All fields are accessed under Scheduler.mu.
type task struct {
	movie            *Movie
	index            int
	queued, started  time.Time
	encoder, decoder string
	seconds, speed   float64
	first, queueMS   int64
	process          process.Tracker
	previous         *process.Usage
	fallback         bool
}

type TaskView struct {
	File             string         `json:"file"`
	State            string         `json:"state"`
	Position         float64        `json:"position"`
	Duration         float64        `json:"duration"`
	Width            int            `json:"width"`
	Height           int            `json:"height"`
	FPS              float64        `json:"fps"`
	Bitrate          int            `json:"bitrate"`
	AudioTrack       int            `json:"audio_track"`
	AudioBitrate     int            `json:"audio_bitrate"`
	Subtitle         int            `json:"subtitle"`
	ExternalSubtitle string         `json:"external_subtitle,omitempty"`
	HDR              string         `json:"hdr,omitempty"`
	Encoder          string         `json:"encoder,omitempty"`
	Decoder          string         `json:"decoder,omitempty"`
	Speed            float64        `json:"speed,omitempty"`
	Bytes            int            `json:"bytes,omitempty"`
	TSBitrate        int            `json:"ts_bitrate,omitempty"`
	Waiters          int            `json:"waiters,omitempty"`
	Age              float64        `json:"age"`
	FirstMS          int64          `json:"first_ms,omitempty"`
	QueueMS          int64          `json:"queue_ms,omitempty"`
	Usage            *process.Usage `json:"usage,omitempty"`
	Problem          string         `json:"problem,omitempty"`
	Fallback         bool           `json:"fallback,omitempty"`
}

func (j *task) view(state string, size int) TaskView {
	m := j.movie
	v := TaskView{
		File: filepath.Base(m.Path), State: state, Position: m.at(j.index), Duration: m.duration,
		Width: m.Width, Height: m.Height, FPS: m.FPS.Value(), Bitrate: m.Bitrate,
		AudioTrack: m.audioTrack, AudioBitrate: m.AudioBitrate, Subtitle: m.Subtitle, HDR: m.hdr.name,
		Encoder: j.encoder, Decoder: j.decoder, Speed: j.speed, Bytes: size,
		FirstMS: j.first, QueueMS: j.queueMS, Usage: j.process.Sample(), Fallback: j.fallback,
	}
	if m.External.Path != "" {
		v.ExternalSubtitle = filepath.Base(m.External.Path)
	}
	if v.Usage == nil {
		v.Usage = j.previous
	}
	if size > 0 {
		v.TSBitrate = int(math.Round(float64(size) * 8 / m.length(j.index)))
	}
	return v
}

// Only return fixed descriptions. FFmpeg errors may contain full local paths.
func failureReason(err error) string {
	switch {
	case errors.Is(err, share.ErrUnavailable):
		return "共享目录离线或无法读取"
	case errors.Is(err, context.DeadlineExceeded):
		return "转码超时"
	case errors.Is(err, os.ErrPermission):
		return "文件或缓存目录权限不足"
	case errors.Is(err, os.ErrNotExist):
		return "源文件或转码组件不可用"
	case errors.Is(err, errSubtitle):
		return "字幕提取失败"
	case errors.Is(err, errInvalidSegment):
		return "分段格式或时长异常"
	default:
		return "转码失败，请查看服务端日志"
	}
}

// A transcode can finish between two polls. Keep a small, short-lived window
// of results. No paths, request URLs, client addresses or FFmpeg logs.
const recentLimit = 16
const recentWindow = 15 * time.Second

type recentSegment struct {
	when time.Time
	view TaskView
}

func (s *Scheduler) recordLocked(v TaskView) {
	s.recent[s.nextRecent] = recentSegment{time.Now(), v}
	s.nextRecent = (s.nextRecent + 1) % recentLimit
}

// Report adds recent per-file details for the same-origin task page.
type Report struct {
	Metrics
	Encoder     string     `json:"encoder"`
	Limit       int        `json:"worker_limit"`
	CacheLimit  int64      `json:"cache_limit"`
	Queued      int        `json:"queued"`
	SentBytes   int64      `json:"sent_bytes"`
	SendBPS     int64      `json:"send_bps"`
	ConfigError bool       `json:"config_error"`
	LastFailure string     `json:"last_failure,omitempty"`
	Live        []TaskView `json:"live"`
	Recent      []TaskView `json:"recent"`
}

func (s *Scheduler) Report() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := Report{Metrics: s.metricsLocked(), Encoder: s.encoder, Limit: s.limit, CacheLimit: s.cache.limit, Live: []TaskView{}, Recent: []TaskView{}}
	out.SentBytes, out.SendBPS = s.transfer.snapshot(now)
	out.ConfigError, out.LastFailure = s.configError, s.lastFailure
	for _, p := range s.pending {
		j := p.job
		if j == nil {
			continue
		}
		state, since := "encoding", j.started
		if since.IsZero() {
			state, since = "queued", j.queued
			out.Queued++
		}
		v := j.view(state, 0)
		v.Waiters = p.waiters
		v.Age = now.Sub(since).Seconds()
		out.Live = append(out.Live, v)
	}
	sort.Slice(out.Live, func(i, j int) bool {
		a, b := out.Live[i], out.Live[j]
		if a.State != b.State {
			return a.State == "encoding"
		}
		return a.Age > b.Age
	})
	for i := 1; i <= recentLimit; i++ {
		event := s.recent[(s.nextRecent+recentLimit-i)%recentLimit]
		age := now.Sub(event.when)
		if age > recentWindow {
			break
		}
		v := event.view
		v.Age = age.Seconds()
		out.Recent = append(out.Recent, v)
	}
	return out
}
