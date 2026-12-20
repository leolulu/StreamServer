package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/transcode"
)

type entry struct {
	film    *transcode.Movie
	path    string
	touched time.Time
}

type server struct {
	cfg    config.Config
	access map[string]*shareAccess
	probes *probeCache
	jobs   *transcode.Scheduler
	plan   *transcode.Plan
	*playlistIndex
}

type playlistIndex struct {
	mu     sync.Mutex
	movies map[string]entry
}

func newServer(c config.Config, jobs *transcode.Scheduler, probes *probeCache) *server {
	access := make(map[string]*shareAccess, len(c.Shares))
	for alias, root := range c.Shares {
		access[alias] = newShareAccess(root, c.Workers)
	}
	return &server{cfg: c, access: access, jobs: jobs, plan: jobs.Plan(),
		playlistIndex: &playlistIndex{movies: make(map[string]entry)},
		probes:        probes}
}

func (s *server) remember(path string, m *transcode.Movie) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.movies[m.ID]; !ok && len(s.movies) >= 2048 {
		var oldest string
		for k, e := range s.movies {
			if oldest == "" || e.touched.Before(s.movies[oldest].touched) {
				oldest = k
			}
		}
		delete(s.movies, oldest)
	}
	s.movies[m.ID] = entry{m, path, time.Now()}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.web(w, r) {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Range, If-Range, Content-Type")
	w.Header().Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(w, "只支持读取", 405)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	switch name {
	case "health":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Encoder string `json:"encoder"`
			transcode.Metrics
		}{s.plan.Encoder, s.jobs.Snapshot()})
		return
	}
	if i := strings.LastIndex(name, "/_ts/"); i > 0 && strings.HasSuffix(name, ".ts") {
		s.segment(w, r, name[i+5:])
		return
	}
	s.playlist(w, r, name)
}

func (s *server) playlist(w http.ResponseWriter, r *http.Request, name string) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "查询参数解析失败", 400)
		return
	}
	p, subtitle, err := s.cfg.ParseLink(q)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	relative := strings.TrimSuffix(name, ".m3u8")
	src, err := s.lookup(r.Context(), relative)
	if err != nil {
		shareError(w, err, 404, "视频不存在或已移动")
		return
	}
	if relative == name {
		u := url.URL{Path: "/" + name + ".m3u8", RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
		return
	}
	share := s.shareFor(relative)
	info, err := s.probes.get(r.Context(), src, share.probes)
	if err != nil {
		log.Printf("媒体探测失败: %v", err)
		http.Error(w, "无法获取视频信息或完整时长", 422)
		return
	}
	m, err := transcode.NewMovie(src, info, p, s.plan.Encoder)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if subtitle != "" {
		file, err := share.sidecar(r.Context(), src, subtitle)
		if err != nil {
			shareError(w, err, 404, "同目录下找不到选中的外挂字幕")
			return
		}
		m.UseSidecar(file, info)
	}
	m.Watch = share.watch
	m.Plan = s.plan
	s.remember(relative, m)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", `"`+m.ID+`"`)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	http.ServeContent(w, r, "index.m3u8", time.Time{}, bytes.NewReader(m.Playlist()))
}

func (s *server) segment(w http.ResponseWriter, r *http.Request, resource string) {
	id, file, ok := strings.Cut(resource, "/")
	n, err := strconv.Atoi(strings.TrimSuffix(file, ".ts"))
	if !ok || err != nil || n < 0 {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	item, found := s.movies[id]
	if found {
		item.touched = time.Now()
		s.movies[id] = item
	}
	s.mu.Unlock()
	if !found || n >= item.film.Count {
		http.NotFound(w, r)
		return
	}
	m := item.film
	src, err := s.lookup(r.Context(), item.path)
	if err != nil || src != m.File {
		shareError(w, err, http.StatusGone, "源文件已变化，请重新打开播放链接")
		return
	}
	if m.External.Path != "" {
		file, err := s.shareFor(item.path).sidecar(r.Context(), src, filepath.Base(m.External.Path))
		if err != nil || file != m.External {
			shareError(w, err, http.StatusGone, "外挂字幕已变化，请重新打开播放链接")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 65*time.Second)
	defer cancel()
	data, err := s.jobs.Get(ctx, m, n)
	if err != nil {
		if ctx.Err() != nil {
			http.Error(w, "转码超时或已取消", http.StatusGatewayTimeout)
		} else {
			shareError(w, err, 502, "转码失败，详见服务端窗口")
		}
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(&mediaWriter{ResponseWriter: w, jobs: s.jobs}, r, "segment.ts", time.Time{}, bytes.NewReader(data))
}

// Do not scan directories before starting the HTTP server.
func (s *server) printShares() {
	var aliases []string
	for alias := range s.cfg.Shares {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, a := range aliases {
		fmt.Printf("共享 %s\n", s.cfg.ShareLabel(a))
	}
}

type mediaWriter struct {
	http.ResponseWriter
	jobs   *transcode.Scheduler
	status int
}

func (w *mediaWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *mediaWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if n > 0 && (w.status == 0 || w.status == http.StatusOK || w.status == http.StatusPartialContent) {
		w.jobs.RecordTransfer(n)
	}
	return n, err
}
